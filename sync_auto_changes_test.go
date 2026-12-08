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
