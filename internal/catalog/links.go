package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Config is GET /api/v1/config (PROTOCOL 4.3): operator settings a client
// may use. Admins can change them at run time (revision 14), so callers
// read it again on every sync instead of keeping it for the process.
type Config struct {
	// ExternalLinks maps an external_ref backend to an https URL template
	// whose {name} placeholders are the same-named external_ref fields.
	ExternalLinks map[string]string `json:"external_links"`
	// AccessHelp (revision 27): who to ask for access, one line of plain
	// text an admin wrote ("" = none; older servers leave it out). URLs in
	// it may be shown as links.
	AccessHelp string `json:"access_help"`
	// VaultServers (revision 30): per external-secret backend, the https
	// address of the team's server ("bitwarden": "https://vault.example.com").
	// A hint for setting the backend up; the app never contacts it on its
	// own. Empty when none is set; older servers leave it out.
	VaultServers map[string]string `json:"vault_servers"`
}

// VaultServerHints is VaultServers checked for display: lower-case backend
// keys, only https URLs with a host and nothing but an optional path (no
// user info, query or fragment), without a trailing slash.
func VaultServerHints(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		u, err := url.Parse(strings.TrimSpace(v))
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimRight(u.String(), "/")
	}
	return out
}

// Config reads the operator settings. A server without the endpoint
// answers 404; that counts as no settings.
func (c *Client) Config(ctx context.Context) (*Config, error) {
	var cfg Config
	if err := c.do(ctx, http.MethodGet, "/api/v1/config", nil, &cfg, true); err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return &Config{}, nil
		}
		return nil, err
	}
	return &cfg, nil
}

var linkField = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

// ExternalLink fills the template for backend from an external_ref (its
// JSON as stored). Each {name} takes the same-named field, URL-encoded.
// It returns "" when the backend has no template, a field is missing or
// not a string, or the result is not an https URL with a host: the link
// only ever opens the item in the backend's own web vault.
func ExternalLink(links map[string]string, backend, refJSON string) string {
	tmpl := links[strings.ToLower(backend)]
	if tmpl == "" || refJSON == "" {
		return ""
	}
	var ref map[string]any
	if json.Unmarshal([]byte(refJSON), &ref) != nil {
		return ""
	}
	ok := true
	out := linkField.ReplaceAllStringFunc(tmpl, func(m string) string {
		v, isStr := ref[m[1:len(m)-1]].(string)
		if !isStr || v == "" {
			ok = false
			return ""
		}
		// QueryEscape covers the query and fragment positions templates
		// use; a space as %20 reads the same in a path and a fragment.
		return strings.ReplaceAll(url.QueryEscape(v), "+", "%20")
	})
	if !ok {
		return ""
	}
	u, err := url.Parse(out)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return out
}

// Sessions lists the caller's live sessions, newest first (PROTOCOL 10.6).
func (c *Client) Sessions(ctx context.Context) ([]Session, error) {
	var out struct {
		Sessions []Session `json:"sessions"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/sessions", nil, &out, true); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

// CurrentSession is the session of this client's own token, nil when the
// list has none marked current.
func (c *Client) CurrentSession(ctx context.Context) (*Session, error) {
	ss, err := c.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ss {
		if ss[i].Current {
			return &ss[i], nil
		}
	}
	return nil, nil
}

// RenameSession sets a session's device name (revision 31). The server
// cleans it like the sign-in's device_name; an empty one is refused.
func (c *Client) RenameSession(ctx context.Context, id, name string) error {
	return c.send(ctx, http.MethodPatch, "/api/v1/sessions/"+url.PathEscape(id),
		map[string]string{"device_name": name}, nil, true,
		map[string]string{"Content-Type": "application/merge-patch+json"})
}
