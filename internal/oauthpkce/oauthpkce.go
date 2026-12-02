// Package oauthpkce is the OAuth 2.0 authorization-code flow with PKCE
// (RFC 7636) and a loopback redirect (RFC 8252) for public clients - no
// client secret anywhere. The cloud-storage sync backends were the first
// users (Dropbox, OneDrive, Google Drive supply different Endpoints; their
// client ID is user-supplied and public by design, PKCE is what makes that
// safe); a connection catalog signs in the same way.
//
// Loopback is desktop-only: Authorize stands up an ephemeral HTTP listener on
// 127.0.0.1 to catch the redirect. Mobile would use a manual-code paste flow
// instead (not implemented here).
package oauthpkce

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Endpoints is the per-provider configuration the PKCE flow needs. Only
// these differ between providers; the flow is shared.
type Endpoints struct {
	AuthURL  string   // authorization endpoint (browser lands here)
	TokenURL string   // token endpoint (code -> token, refresh -> token)
	Scopes   []string // requested scopes; joined with spaces
	// ExtraAuthParams are provider quirks added to the authorization URL.
	// Dropbox needs token_access_type=offline to get a refresh token.
	ExtraAuthParams map[string]string
	// RedirectPort is the fixed loopback port the redirect lands on. 0 means
	// defaultRedirectPort. Fixed (not random) because Dropbox/Azure require the
	// redirect_uri to be pre-registered exactly.
	RedirectPort int
	// AnyPort listens on a free port the OS picks instead (RedirectPort is
	// ignored). For servers that accept any loopback port, as RFC 8252
	// 7.3 recommends: nothing to pre-register, and no clash with a
	// program that happens to hold the fixed port.
	AnyPort bool
	// Timeout bounds the interactive flow; 0 means defaultAuthTimeout.
	// A sign-in through an identity provider with MFA can take longer
	// than a storage provider's consent screen.
	Timeout time.Duration
	// HTTPClient sends the token requests; nil uses a plain client with a
	// 30 s timeout.
	HTTPClient *http.Client
	// ExtraTokenParams are added to the authorization-code exchange (the
	// catalog's device_name).
	ExtraTokenParams map[string]string
	// DisplayName heads the page the browser shows after the redirect (a
	// catalog's name); "" shows "ssh-tool".
	DisplayName string
}

// defaultRedirectPort is the loopback port used when a provider does not pin
// its own. Chosen in the high user range, unlikely to collide with a service.
const defaultRedirectPort = 53682

// RedirectURIForPort is the exact redirect URI the flow listens on for a given
// port. The provider console must have this registered verbatim. Exposed so the
// UI can show the user precisely what to paste.
func RedirectURIForPort(port int) string {
	if port == 0 {
		port = defaultRedirectPort
	}
	return fmt.Sprintf("http://127.0.0.1:%d/callback", port)
}

// DefaultRedirectURI is the redirect URI for the default port - what most
// providers should register.
func DefaultRedirectURI() string { return RedirectURIForPort(defaultRedirectPort) }

// Token is the result of an authorization or refresh. RefreshToken may be empty
// on a refresh (Dropbox does not re-issue one); callers carry the old one
// forward in that case.
type Token struct {
	AccessToken  string
	RefreshToken string
	Expiry       time.Time
}

// defaultAuthTimeout bounds the whole interactive flow - if the user never
// finishes in the browser, the loopback listener is torn down instead of
// hanging forever. Cancelling ctx ends it sooner.
const defaultAuthTimeout = 3 * time.Minute

// AuthError is the error a provider sent back to the redirect
// (RFC 6749 4.1.2.1), for example access_denied with a description saying
// why the sign-in was refused.
type AuthError struct {
	Code        string
	Description string
}

func (e *AuthError) Error() string {
	if e.Description != "" {
		return "authorization denied: " + e.Code + ": " + e.Description
	}
	return "authorization denied: " + e.Code
}

// TokenError is a refusal from the token endpoint (RFC 6749 5.2). Code is
// the OAuth error code when the body carried one ("invalid_grant": the
// refresh token is no longer valid and the user has to sign in again).
type TokenError struct {
	Status      int
	Code        string
	Description string
	// RetryAfter is the server's Retry-After on a 429 or 503, else 0.
	RetryAfter time.Duration
}

func (e *TokenError) Error() string {
	msg := e.Code
	if e.Description != "" {
		msg = e.Description
	}
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", e.Status)
	}
	return "token endpoint rejected the request: " + msg
}

// IsInvalidGrant reports whether err says the grant (code or refresh token)
// is no longer valid.
func IsInvalidGrant(err error) bool {
	var te *TokenError
	return errors.As(err, &te) && te.Code == "invalid_grant"
}

// Authorize runs the interactive PKCE flow: it opens the browser at the
// provider's authorization URL, catches the redirect on a loopback listener,
// and exchanges the code (with the PKCE verifier) for a token. openBrowser is
// injected so the caller wires it to the Wails BrowserOpenURL shim.
// clientSecret is optional and empty for a true public client (Dropbox, Azure):
// PKCE replaces the secret there. Google is the exception - it requires the
// client secret in the token exchange even for a "Desktop app" / installed
// client and even with PKCE. That secret is not confidential for an installed
// app (it ships in every copy, exactly like the client ID), so it is
// user-supplied alongside the client ID rather than a real secret.
func Authorize(ctx context.Context, ep Endpoints, clientID, clientSecret string, openBrowser func(string)) (Token, error) {
	if clientID == "" {
		return Token{}, fmt.Errorf("app key (client ID) is required")
	}

	verifier, challenge, err := pkcePair()
	if err != nil {
		return Token{}, err
	}
	state, err := randomToken(24)
	if err != nil {
		return Token{}, err
	}

	// Loopback listener on a FIXED port unless the provider takes any.
	// Dropbox and Azure require the redirect_uri to exactly match a
	// pre-registered value (port included), so a random port is unusable
	// there - the user registers this exact URI in the provider console.
	// Google tolerates any loopback port, but a fixed one is fine for it
	// too, so all three share one URI.
	port := ep.RedirectPort
	if port == 0 {
		port = defaultRedirectPort
	}
	if ep.AnyPort {
		port = 0
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return Token{}, fmt.Errorf("cannot open loopback listener on %s (port in use?): %w", addr, err)
	}
	defer ln.Close()
	port = ln.Addr().(*net.TCPAddr).Port
	redirectURI := RedirectURIForPort(port)

	authURL := buildAuthURL(ep, clientID, redirectURI, challenge, state)

	// One-shot server: the first valid /callback delivers the code (or an error)
	// on this channel, then the flow shuts the listener.
	type callback struct {
		code string
		err  error
	}
	result := make(chan callback, 1)
	// deliver hands over the first result; a later callback (a reloaded
	// tab) finds the slot taken and must not block its handler for good.
	deliver := func(cb callback) {
		select {
		case result <- cb:
		default:
		}
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			// State first, errors included: any page in the browser can
			// request this fixed port, and only our redirect carries state.
			// A mismatch delivers nothing; the real redirect may still come.
			if q.Get("state") != state {
				http.Error(w, "state mismatch", http.StatusBadRequest)
				return
			}
			if e := q.Get("error"); e != "" {
				writeClosePage(w, ep.DisplayName, false, "Sign-in failed", "The sign-in was not completed. You can close this tab; ssh-tool shows what happened.")
				deliver(callback{err: &AuthError{Code: e, Description: q.Get("error_description")}})
				return
			}
			code := q.Get("code")
			if code == "" {
				writeClosePage(w, ep.DisplayName, false, "Sign-in failed", "No authorization code came back. You can close this tab and try again in ssh-tool.")
				deliver(callback{err: fmt.Errorf("no authorization code in redirect")})
				return
			}
			writeClosePage(w, ep.DisplayName, true, "Signed in", "ssh-tool finishes connecting. This tab closes by itself in a moment; if it stays open, close it.")
			deliver(callback{code: code})
		}),
	}
	go srv.Serve(ln)
	defer srv.Close()

	openBrowser(authURL)

	timeout := ep.Timeout
	if timeout <= 0 {
		timeout = defaultAuthTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var code string
	select {
	case cb := <-result:
		if cb.err != nil {
			return Token{}, cb.err
		}
		code = cb.code
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.Canceled) {
			return Token{}, ctx.Err()
		}
		return Token{}, fmt.Errorf("timed out waiting for browser authorization")
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	for k, v := range ep.ExtraTokenParams {
		form.Set(k, v)
	}
	return exchange(ctx, ep, form)
}

// Grant posts a token request with any grant type (an extension grant such
// as the catalog's enrollment code) and parses the standard response.
func Grant(ctx context.Context, ep Endpoints, form url.Values) (Token, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return exchange(ctx, ep, form)
}

// Refresh trades a refresh token for a fresh access token. clientSecret is
// empty for a true public client (Dropbox/Azure) and set for Google, which
// requires it on refresh too (see Authorize). A provider that omits a new
// refresh_token leaves Token.RefreshToken empty; the caller keeps the old one.
func Refresh(ctx context.Context, ep Endpoints, clientID, clientSecret, refreshToken string) (Token, error) {
	if refreshToken == "" {
		return Token{}, fmt.Errorf("no refresh token - connect the account first")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	return exchange(ctx, ep, form)
}

// retryAfter reads a Retry-After in seconds or as an HTTP date; anything
// else is one minute.
func retryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
		return 0
	}
	return time.Minute
}

// exchange POSTs a token request and parses the standard OAuth response.
func exchange(ctx context.Context, ep Endpoints, form url.Values) (Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := ep.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Token{}, fmt.Errorf("token request: %w", err)
	}
	defer resp.Body.Close()

	var body struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Error        string `json:"error"`
		ErrorDesc    string `json:"error_description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return Token{}, fmt.Errorf("token response HTTP %d (unparseable)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || body.Error != "" {
		te := &TokenError{Status: resp.StatusCode, Code: body.Error, Description: body.ErrorDesc}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			te.RetryAfter = retryAfter(resp.Header.Get("Retry-After"))
		}
		return Token{}, te
	}

	tok := Token{AccessToken: body.AccessToken, RefreshToken: body.RefreshToken}
	if body.ExpiresIn > 0 {
		tok.Expiry = time.Now().Add(time.Duration(body.ExpiresIn) * time.Second)
	}
	return tok, nil
}

func buildAuthURL(ep Endpoints, clientID, redirectURI, challenge, state string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {state},
	}
	if len(ep.Scopes) > 0 {
		q.Set("scope", strings.Join(ep.Scopes, " "))
	}
	for k, v := range ep.ExtraAuthParams {
		q.Set(k, v)
	}
	sep := "?"
	if strings.Contains(ep.AuthURL, "?") {
		sep = "&"
	}
	return ep.AuthURL + sep + q.Encode()
}

// pkcePair returns a fresh code_verifier and its S256 code_challenge.
func pkcePair() (verifier, challenge string, err error) {
	verifier, err = randomToken(64) // 64 raw bytes -> 86 base64url chars (within 43-128)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// randomToken returns nBytes of CSPRNG randomness as a base64url string (no
// padding), suitable for a PKCE verifier or an anti-CSRF state value.
func randomToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// closePage is the page the browser shows after the redirect, in the
// catalog sign-in page's colours (Catppuccin Mocha, Latte when the system is
// light) and layout, so the hand-back from a catalog's login looks like its
// last step. No external resources; the texts are escaped. After a success
// the page tries to close itself: browsers allow that only for a tab a
// script opened, so the text still says to close it.
const closePage = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%[1]s - %[2]s</title>
<style>
:root{--bg:#11111b;--card:#1e1e2e;--line:#313244;--text:#cdd6f4;--muted:#a6adc8;--accent:%[3]s;--on:#1e1e2e;color-scheme:dark}
@media (prefers-color-scheme: light){:root{--bg:#e6e9ef;--card:#eff1f5;--line:#ccd0da;--text:#4c4f69;--muted:#6c6f85;--accent:%[4]s;--on:#fff;color-scheme:light}}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:32px 16px;background:var(--bg);color:var(--text);font:15px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
main{width:100%%;max-width:400px;background:var(--card);border:1px solid var(--line);border-radius:18px;padding:32px}
.brand{display:flex;align-items:center;gap:14px;margin-bottom:16px}
.mark{width:48px;height:48px;border-radius:12px;background:var(--accent);color:var(--on);display:flex;align-items:center;justify-content:center;flex:none}
h1{font-size:20px;margin:0;font-weight:800;overflow-wrap:anywhere}
.sub{margin:2px 0 0;color:var(--muted);font-size:14px}
p.msg{margin:0;color:var(--muted)}
</style></head><body><main>
<div class="brand"><span class="mark" aria-hidden="true">%[5]s</span><div><h1>%[2]s</h1><p class="sub">%[1]s</p></div></div>
<p class="msg">%[6]s</p>
</main>%[7]s</body></html>`

// Status marks for the page (inline SVG: no font or emoji dependency).
const (
	markOK  = `<svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>`
	markErr = `<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round"><path d="M6 6l12 12M18 6L6 18"/></svg>`
	// closeSoon tries to close the tab once the user has seen the result.
	closeSoon = `<script>setTimeout(function(){window.close()},2500)</script>`
)

func writeClosePage(w http.ResponseWriter, name string, ok bool, title, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if strings.TrimSpace(name) == "" {
		name = "ssh-tool"
	}
	// Catppuccin red / green, Mocha and Latte.
	dark, light, mark, script := "#f38ba8", "#d20f39", markErr, ""
	if ok {
		dark, light, mark, script = "#a6e3a1", "#40a02b", markOK, closeSoon
	}
	fmt.Fprintf(w, closePage, html.EscapeString(title), html.EscapeString(name), dark, light, mark, html.EscapeString(msg), script)
}
