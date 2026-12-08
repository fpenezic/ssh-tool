package main

import (
	"strings"
	"testing"
)

func TestFingerprintChanges(t *testing.T) {
	old := "fp4|folders=3/100;connections=5/200;dynfcfg=f1:proxmox:300:{\"url\":\"https://pve.example.com\"}|;dynprefs=a;fwdcfg=h1;vault=1"
	cur := "fp4|folders=3/100;connections=6/260;dynfcfg=f1:proxmox:300:{\"url\":\"https://pve2.example.com\"}|;dynprefs=a;fwdcfg=h1;vault=2"
	got := fingerprintChanges(old, cur)
	for _, want := range []string{"connections 5/200 -> 6/260", "dynfcfg", "vault"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q has no %q", got, want)
		}
	}
	if strings.Contains(got, "example.com") || strings.Contains(got, "folders") {
		t.Errorf("config content or an unchanged part in the log: %q", got)
	}
	if !strings.Contains(fingerprintChanges("repush:kept-terminal-sessions", cur), "push requested") {
		t.Error("repush marker not named")
	}
}

func TestFingerprintChangesNamesVaultKinds(t *testing.T) {
	old := "fp5|folders=1;vault=conn_pass:2:aaaa,cred:3:bbbb"
	cur := "fp5|folders=1;vault=cred:3:cccc,ssh:1:dddd"
	got := fingerprintChanges(old, cur)
	if !strings.Contains(got, "vault (conn_pass, cred, ssh)") {
		t.Errorf("vault kinds not named: %q", got)
	}
}

func TestFingerprintChangesFormatLabel(t *testing.T) {
	got := fingerprintChanges("folders=1;dynfcfg=f1:proxmox:300:{\"token\":\"secret\"}|;vault=1", "fp5|folders=1;vault=x")
	if strings.Contains(got, "secret") || !strings.Contains(got, "legacy -> fp5") {
		t.Errorf("legacy stamp label: %q", got)
	}
}
