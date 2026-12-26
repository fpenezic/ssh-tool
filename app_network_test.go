package main

import (
	"encoding/json"
	"sync"
	"testing"

	"ssh-tool/internal/tunnelhelper"
	"ssh-tool/internal/wg"
)

// A NetBird / Tailscale profile must keep its kind (and provider
// fields) when the policy toggle patches mode/paused. The old code
// round-tripped through a typed wg.Profile that has no Kind field, so
// every always/auto or pause toggle silently turned the profile into a
// broken WireGuard one. editProfileConfig is the kind-agnostic fix.
func TestPatchPolicyJSONPreservesKind(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string // expected kind after patch
	}{
		{
			name: "netbird",
			in:   `{"kind":"netbird","management_url":"https://nb.example.com","device_name":"laptop","setup_key_credential_id":"cred1","mode":"always"}`,
			want: kindNetbird,
		},
		{
			name: "tailscale",
			in:   `{"kind":"tailscale","control_url":"https://hs.example.com","hostname":"laptop","auth_key_credential_id":"cred2"}`,
			want: kindTailscale,
		},
		{
			name: "wireguard (no kind field)",
			in:   `{"id":"p1","name":"wg","addresses":["10.0.0.2/32"],"peers":[{"public_key":"abc"}]}`,
			want: kindWireguard,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := patchPolicy(t, tc.in, "auto", true)
			if err != nil {
				t.Fatalf("policy: %v", err)
			}
			pol := parsePolicy(out)
			if pol.Kind != tc.want {
				t.Errorf("kind after patch = %q, want %q\nout: %s", pol.Kind, tc.want, out)
			}
			if pol.Mode != "auto" {
				t.Errorf("mode = %q, want auto", pol.Mode)
			}
			if !pol.Paused {
				t.Errorf("paused = false, want true")
			}
		})
	}
}

// Provider-specific fields (management URL, device name, credential
// ids, hostname) must survive a policy patch untouched - losing them
// is what forced a full profile re-create after the bug.
func TestPatchPolicyJSONKeepsProviderFields(t *testing.T) {
	in := `{"kind":"netbird","management_url":"https://nb.example.com","device_name":"laptop","setup_key_credential_id":"cred1"}`
	out, err := patchPolicy(t, in, "always", false)
	if err != nil {
		t.Fatalf("policy: %v", err)
	}
	var cfg NetbirdConfig
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal patched config: %v", err)
	}
	if cfg.ManagementURL != "https://nb.example.com" {
		t.Errorf("management_url lost: %q", cfg.ManagementURL)
	}
	if cfg.DeviceName != "laptop" {
		t.Errorf("device_name lost: %q", cfg.DeviceName)
	}
	if cfg.SetupKeyCredentialID != "cred1" {
		t.Errorf("setup_key_credential_id lost: %q", cfg.SetupKeyCredentialID)
	}
}

// patchPolicy is the stored config after NetworkProfileSetPolicy.
func patchPolicy(t *testing.T, config, mode string, paused bool) (string, error) {
	t.Helper()
	a := newDbTestApp(t)
	a.wgman, a.nbman = wg.NewManager(), tunnelhelper.NewManager(nil)
	row, err := a.db.CreateNetworkProfile("p", config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.NetworkProfileSetPolicy(row.ID, mode, paused); err != nil {
		return "", err
	}
	now, err := a.db.GetNetworkProfile(row.ID)
	return now.ConfigJSON, err
}

// Settings changed at the same moment are all kept.
func TestProfileEditsKeepEachOther(t *testing.T) {
	a := newDbTestApp(t)
	a.wgman, a.nbman = wg.NewManager(), tunnelhelper.NewManager(nil)
	row, err := a.db.CreateNetworkProfile("p", `{"mode":"always"}`)
	if err != nil {
		t.Fatal(err)
	}
	five := 5
	var wait sync.WaitGroup
	for _, edit := range []func() (*NetworkProfileInfo, error){
		func() (*NetworkProfileInfo, error) { return a.NetworkProfileSetOnDemand(row.ID, onDemandManual) },
		func() (*NetworkProfileInfo, error) { return a.NetworkProfileSetPolicy(row.ID, wg.ModeAuto, false) },
		func() (*NetworkProfileInfo, error) { return a.NetworkProfileSetIdleStop(row.ID, &five) },
	} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := edit(); err != nil {
				t.Error(err)
			}
		}()
	}
	wait.Wait()
	now, err := a.db.GetNetworkProfile(row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p := parsePolicy(now.ConfigJSON); p.OnDemand != onDemandManual || p.Mode != wg.ModeAuto || p.IdleStopMinutes == nil || *p.IdleStopMinutes != 5 {
		t.Fatalf("%s", now.ConfigJSON)
	}
}

// Saving the form keeps a setting that was changed after it was opened.
func TestProfileFormKeepsSingleSettings(t *testing.T) {
	a := newDbTestApp(t)
	row, err := a.db.CreateNetworkProfile("p", `{"mode":"always","on_demand":"ask"}`)
	if err != nil {
		t.Fatal(err)
	}
	a.wgman, a.nbman = wg.NewManager(), tunnelhelper.NewManager(nil)
	if _, err := a.NetworkProfileSetOnDemand(row.ID, onDemandManual); err != nil {
		t.Fatal(err)
	}
	now, err := a.saveProfileForm(row.ID, "p2", `{"mode":"always"}`)
	if err != nil {
		t.Fatal(err)
	}
	if parsePolicy(now.ConfigJSON).OnDemand != onDemandManual || now.Name != "p2" {
		t.Fatalf("%s %s", now.Name, now.ConfigJSON)
	}
}
