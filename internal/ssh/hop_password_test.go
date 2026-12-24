package ssh

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	xssh "golang.org/x/crypto/ssh"

	"ssh-tool/internal/creds"
	"ssh-tool/internal/store"
)

// A jump hop with its own stored password gains a password method; without
// one (or with the key missing from the vault) its methods are unchanged.
func TestHopPasswordMethods(t *testing.T) {
	v := creds.NewVault()
	v.SetPath(filepath.Join(t.TempDir(), "vault.enc"))
	if err := v.Init("pass", false); err != nil {
		t.Fatal(err)
	}
	if err := v.Put("conn_pass:b1", "s3cret"); err != nil {
		t.Fatal(err)
	}
	h := hop{Label: "jump b1", Hostname: "bastion.example.com", Port: 22, Username: "ops"}
	if got := hopPasswordMethods(h, v, nil, nil, false, nil); len(got) != 0 {
		t.Fatalf("no key: %d methods", len(got))
	}
	h.VaultAccount = "conn_pass:missing"
	if got := hopPasswordMethods(h, v, nil, nil, false, nil); len(got) != 0 {
		t.Fatalf("missing key: %d methods", len(got))
	}
	h.VaultAccount = "conn_pass:b1"
	// The password, and keyboard-interactive answered with it (no prompt)
	// for a server that asks for it that way.
	if got := hopPasswordMethods(h, v, nil, nil, false, nil); len(got) != 2 {
		t.Fatalf("stored password: %d methods, want password + keyboard-interactive", len(got))
	}
	if got := hopPasswordMethods(h, nil, nil, nil, false, nil); len(got) != 0 {
		t.Fatalf("no vault: %d methods", len(got))
	}
}

// Against a real sshd with password login (SSHTEST_PW_BASTION=user:pass@host:port,
// e.g. an alpine container: apk add openssh, chpasswd, PasswordAuthentication
// yes): a jump hop with no credential reaches it with its stored password
// alone.
func TestHopStoredPasswordReachesBastion(t *testing.T) {
	spec := os.Getenv("SSHTEST_PW_BASTION")
	if spec == "" {
		t.Skip("SSHTEST_PW_BASTION not set")
	}
	cred, hostport, ok := strings.Cut(spec, "@")
	user, pass, ok2 := strings.Cut(cred, ":")
	host, portS, ok3 := strings.Cut(hostport, ":")
	if !ok || !ok2 || !ok3 {
		t.Fatal("SSHTEST_PW_BASTION must be user:pass@host:port")
	}
	p, err := strconv.Atoi(portS)
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(p)
	v := creds.NewVault()
	v.SetPath(filepath.Join(t.TempDir(), "vault.enc"))
	if err := v.Init("pass", false); err != nil {
		t.Fatal(err)
	}
	if err := v.Put("conn_pass:b1", pass); err != nil {
		t.Fatal(err)
	}
	target := "10.255.0.1"
	settings := &store.ResolvedSettings{
		Hostname: target,
		Username: &user,
		JumpHost: &store.JumpHostSpec{Hostname: host, Port: &port, Username: &user, Name: "b1", VaultAccount: "conn_pass:b1"},
	}
	c, cleanup, err := BuildJumpChain(nil, v, settings, xssh.InsecureIgnoreHostKey(), nil, 10*time.Second)
	if err != nil {
		t.Fatalf("hop with its stored password: %v", err)
	}
	defer cleanup()
	if c == nil {
		t.Fatal("no jump client")
	}

	// Without the stored password the same hop has nothing to offer.
	settings.JumpHost.VaultAccount = ""
	if _, cleanup2, err := BuildJumpChain(nil, v, settings, xssh.InsecureIgnoreHostKey(), nil, 10*time.Second); err == nil {
		cleanup2()
		t.Fatal("hop without a password was let in")
	}
}

// A jump hop answers keyboard-interactive from its credential's TOTP, but a
// question it cannot answer is an error, not a prompt, with nobody to ask.
func TestHopKeyboardInteractiveNeverPrompts(t *testing.T) {
	prev := InteractiveAuthHook
	InteractiveAuthHook = func(context.Context, PromptHop, string, string, []InteractiveAuthPrompt) (PromptReply, error) {
		t.Fatal("a jump hop opened a prompt")
		return PromptReply{}, nil
	}
	defer func() { InteractiveAuthHook = prev }()
	h := hop{Label: "jump b1", Hostname: "bastion.example.com", Port: 22, Username: "ops"}
	methods := hopPasswordMethods(h, nil, &AuthMaterial{Password: "pw", TOTP: "JBSWY3DPEHPK3PXP"}, nil, false, nil)
	var ki xssh.KeyboardInteractiveChallenge
	for _, m := range methods {
		if c, ok := m.(xssh.KeyboardInteractiveChallenge); ok {
			ki = c
		}
	}
	if ki == nil {
		t.Fatal("no keyboard-interactive method from the credential's TOTP")
	}
	if _, err := ki("", "", []string{"Security token: "}, []bool{false}); err == nil {
		t.Fatal("an unanswerable question did not fail")
	}
}

// A hop with no credential of its own uses the target's: never its
// one-time codes (the target account's second factor).
func TestHopDoesNotSendTheTargetsTOTP(t *testing.T) {
	h := hop{Label: "jump b1", Hostname: "bastion.example.com", Port: 22, Username: "ops", TargetAuth: true}
	for _, m := range hopPasswordMethods(h, nil, &AuthMaterial{TOTP: "JBSWY3DPEHPK3PXP"}, nil, false, nil) {
		if _, ok := m.(xssh.KeyboardInteractiveChallenge); ok {
			t.Fatal("an inherited TOTP answers the bastion")
		}
	}
	h.TargetAuth = false // the hop's own credential: its codes are its own
	found := false
	for _, m := range hopPasswordMethods(h, nil, &AuthMaterial{TOTP: "JBSWY3DPEHPK3PXP"}, nil, false, nil) {
		if _, ok := m.(xssh.KeyboardInteractiveChallenge); ok {
			found = true
		}
	}
	if !found {
		t.Fatal("the hop's own TOTP is not offered")
	}
}

// A target checked without a login leaves the jump host the one it inherits.
func TestTargetNoLoginKeepsTheHops(t *testing.T) {
	user, cred := "ops", "cred"
	chain := buildHopChain(&store.ResolvedSettings{
		Hostname: "screen.example.com", Port: 5900, Username: &user, AuthRef: &cred, TargetNoLogin: true,
		JumpHost: &store.JumpHostSpec{Hostname: "edge.example.com"},
	})
	if len(chain) != 2 || chain[0].Username != user || chain[0].AuthRef == nil || *chain[0].AuthRef != cred {
		t.Fatalf("jump host: %+v", chain)
	}
	if chain[1].Username != "" || chain[1].AuthRef != nil {
		t.Errorf("target: %+v", chain[1])
	}
}
