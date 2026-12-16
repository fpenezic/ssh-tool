package ssh

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A redirect from the configured Proxmox is not followed: it would carry
// the API token to wherever it points.
func TestProxmoxConsoleRequestsDoNotFollowRedirects(t *testing.T) {
	var hit atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit.Store(true)
	}))
	defer other.Close()
	pve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer pve.Close()
	if _, err := ProxmoxNodeForVMID(pve.URL, "root@pam!t", "secret", 100, false, nil); err == nil {
		t.Fatal("a redirected lookup should fail")
	}
	if hit.Load() {
		t.Fatal("the redirect was followed")
	}
}
