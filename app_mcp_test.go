package main

import (
	"strings"
	"testing"

	sshlayer "ssh-tool/internal/ssh"
)

// TestCanRun covers the grant levels that authorise exec + type.
func TestCanRun(t *testing.T) {
	if canRun(mcpGrantNone) || canRun(mcpGrantReadOnly) {
		t.Fatal("none / read-only must not authorise run")
	}
	if !canRun(mcpGrantReadRun) || !canRun(mcpGrantReadRunYolo) {
		t.Fatal("read-run and yolo must authorise run")
	}
}

// TestYoloGateDecision documents the gate mcpRun picks per level, using the same
// two classifiers mcpRun consults (IsReadOnly, IsDangerous). It guards the
// invariant that YOLO auto-runs writes but a catastrophic command still routes
// to the approval prompt.
func TestYoloGateDecision(t *testing.T) {
	// gateFor mirrors the decision in mcpRun (without the live session), so the
	// branch is testable in isolation. Returns "auto" (read-only, any level),
	// "yolo" (auto-approved write under yolo), or "prompt" (needs the modal).
	gateFor := func(lvl mcpGrantLevel, cmd string) string {
		if sshlayer.IsReadOnly(cmd, nil) {
			return "auto"
		}
		if lvl == mcpGrantReadRunYolo && !sshlayer.IsDangerous(cmd) {
			return "yolo"
		}
		return "prompt"
	}

	cases := []struct {
		lvl  mcpGrantLevel
		cmd  string
		want string
	}{
		{mcpGrantReadRun, "cat /etc/hosts", "auto"},              // read-only, gated level
		{mcpGrantReadRunYolo, "cat /etc/hosts", "auto"},          // read-only, yolo
		{mcpGrantReadRun, "systemctl restart nginx", "prompt"},   // write, gated -> modal
		{mcpGrantReadRunYolo, "systemctl restart nginx", "yolo"}, // write, yolo -> auto
		{mcpGrantReadRunYolo, "echo hi > /tmp/x", "yolo"},        // benign write, yolo
		{mcpGrantReadRunYolo, "rm -rf /", "prompt"},              // catastrophic -> modal even in yolo
		{mcpGrantReadRunYolo, "mkfs.ext4 /dev/sda1", "prompt"},   // catastrophic -> modal
		{mcpGrantReadRun, "rm -rf /", "prompt"},                  // catastrophic, gated
	}
	for _, c := range cases {
		if got := gateFor(c.lvl, c.cmd); got != c.want {
			t.Errorf("gateFor(%s, %q) = %q, want %q", c.lvl, c.cmd, got, c.want)
		}
	}
}

func TestWindowsPathToWSL(t *testing.T) {
	cases := []struct{ in, want string }{
		{`C:\Users\Administrator\Desktop\ssh-tool.exe`, "/mnt/c/Users/Administrator/Desktop/ssh-tool.exe"},
		{`D:\tools\ssh-tool.exe`, "/mnt/d/tools/ssh-tool.exe"},
		{`C:/already/forward.exe`, "/mnt/c/already/forward.exe"},
		{`/usr/local/bin/ssh-tool`, ""}, // not a drive path
		{`relative\path.exe`, ""},
		{``, ""},
		{`C:`, ""}, // too short / no separator
	}
	for _, c := range cases {
		if got := windowsPathToWSL(c.in); got != c.want {
			t.Errorf("windowsPathToWSL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestMcpConnectGrantNeverYolo(t *testing.T) {
	for in, want := range map[string]mcpGrantLevel{
		"read": mcpGrantReadOnly, "read-run": mcpGrantReadRun,
		"read-run-yolo": mcpGrantReadRun, "": mcpGrantReadRun, "admin": mcpGrantReadRun,
	} {
		if got := mcpConnectGrant(in); got != want {
			t.Errorf("mcpConnectGrant(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestApprovalForMatchesKind(t *testing.T) {
	cases := []struct {
		kind string
		in   mcpDecision
		want mcpDecision
	}{
		{"run", mcpDecisionRun, mcpDecisionRun},
		{"run", mcpDecisionType, mcpDecisionDeny},
		{"type", mcpDecisionType, mcpDecisionType},
		{"type", mcpDecisionRun, mcpDecisionDeny},
		{"file", mcpDecisionRun, mcpDecisionRun},
		{"file", mcpDecisionType, mcpDecisionDeny},
		{"connect", mcpDecisionType, mcpDecisionDeny},
		{"connect", mcpDecisionDeny, mcpDecisionDeny},
	}
	for _, c := range cases {
		if got := approvalFor(c.kind, c.in); got != c.want {
			t.Errorf("approvalFor(%s, %s) = %s, want %s", c.kind, c.in, got, c.want)
		}
	}
}

func TestMcpNeedExplanation(t *testing.T) {
	if err := mcpNeedExplanation("  \n"); err == nil || !strings.Contains(err.Error(), "explanation") {
		t.Fatalf("blank explanation accepted: %v", err)
	}
	if err := mcpNeedExplanation("Restarts nginx so the new config loads."); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("ž", mcpExplanationMax+10)
	if got := clipExplanation(long); len([]rune(got)) != mcpExplanationMax+3 {
		t.Fatalf("clipped to %d runes", len([]rune(got)))
	}
}
