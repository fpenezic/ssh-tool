package bitwarden

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Vaultwarden 1.38 refuses a login without the client version, and leaves
// SSH-key items out of a sync that does not name one.
func TestClientNamesItsVersion(t *testing.T) {
	seen := map[string]string{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Get("Bitwarden-Client-Version")
		if r.URL.Path == "/identity/connect/token" {
			_, _ = io.WriteString(w, `{"access_token":"t"}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer ts.Close()
	if _, err := NewClient(ts.URL).LoginAndSync(Credentials{ClientID: "id", ClientSecret: "s"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/identity/connect/token", "/api/sync"} {
		if seen[p] != clientVersion {
			t.Errorf("%s: client version %q", p, seen[p])
		}
	}
}

func TestClientRefused(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"message for people", `{"ErrorModel":{"Message":"No client version header found"},"error":"version_header_missing"}`, "No client version header found"},
		{"newer client wanted", `{"ErrorModel":{"Message":"Please update your app"},"error":"invalid_client_version"}`, "look for an update"},
		{"oauth only", `{"error":"invalid_client","error_description":"Incorrect client_secret"}`, "Incorrect client_secret"},
		{"not json", `<html>bad gateway`, "bad gateway"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, c.body)
			}))
			defer ts.Close()
			_, err := NewClient(ts.URL).LoginAndSync(Credentials{})
			var ref *RefusedError
			if !errors.As(err, &ref) || ref.Status != 400 || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v", err)
			}
		})
	}
}
