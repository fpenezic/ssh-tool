package ssh

import (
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
	if got := hopPasswordMethods(h, v, nil, nil); len(got) != 0 {
		t.Fatalf("no key: %d methods", len(got))
	}
	h.PasswordKey = "conn_pass:missing"
	if got := hopPasswordMethods(h, v, nil, nil); len(got) != 0 {
		t.Fatalf("missing key: %d methods", len(got))
	}
	h.PasswordKey = "conn_pass:b1"
	if got := hopPasswordMethods(h, v, nil, nil); len(got) != 1 {
		t.Fatalf("stored password: %d methods, want the password method", len(got))
	}
	if got := hopPasswordMethods(h, nil, nil, nil); len(got) != 0 {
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
		t.Fatalf("SSHTEST_PW_BASTION = user:pass@host:port, got %q", spec)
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
		JumpHost: &store.JumpHostSpec{Hostname: host, Port: &port, Username: &user, Name: "b1", PasswordKey: "conn_pass:b1"},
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
	settings.JumpHost.PasswordKey = ""
	if _, cleanup2, err := BuildJumpChain(nil, v, settings, xssh.InsecureIgnoreHostKey(), nil, 10*time.Second); err == nil {
		cleanup2()
		t.Fatal("hop without a password was let in")
	}
}
