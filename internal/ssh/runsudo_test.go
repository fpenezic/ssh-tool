package ssh

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestUsesSudo(t *testing.T) {
	for cmd, want := range map[string]bool{
		"sudo ls": true, "cd /x && sudo ls": true, "/usr/bin/sudo ls": true, "A=1 sudo ls": true, "D=/etc/ssh sudo ls": true,
		"echo $(sudo cat x)": true, "echo \"a $(sudo cat x)\"": true, "x=`sudo cat x`": true, "(sudo a)": true, "a |sudo tee b": true, "a\nsudo b": true,
		`\sudo ls`: true, "nohup sudo x": true, "env -u HOME sudo x": true, "nice -n 5 sudo x": true, "if sudo x; then y; fi": true,
		"cd /x; docker ps; sudo ls": true, "sudo tee /x <<'EOF'\na\nEOF": true, "cat <<EOF >/x\nb\nEOF\nsudo mv /x /y": true, "a \\\n && sudo b": true,
		"# don't stop it\nsudo x": true, "ls # it's\nsudo x": true, "echo a#'b' && sudo x": true, "grep x <<<foo\nsudo y": true, "echo $((1<<4))\nsudo y": true,
		"cat <<'END-1' >/x\nit's\nEND-1\nsudo mv /x /y": true, "cat <<A\nsudo b": true,
		"conf=\"$(sed \"s/ #.*//\" /etc/x)\"; sudo y": true, "x=${line% #*}; sudo y": true, "# one \\\nsudo y": true, "echo `ls # x`; sudo y": true, `echo a\ #b; sudo y`: true,
		"cat <<'EOF' | \\\n  sudo tee /x\nkey=1\nEOF": true, "echo \"a=1\n# managed\" | sudo tee -a /x": true, "x=\"$(a \"$(b)\")\" ; sudo y": true,
		"cat <<A; cat <<B\nx\nA\ny\nB\nsudo z": true, "a 2>&1 | sudo tee x": true, "echo \"$(date) $(sudo x)\"": true, "{ a; sudo b; }": true,
		"ssh h 'cd /x && sudo y' # it's the replica": false, "echo \"$(date)\" sudo": false, "echo `date` sudo": false,
		"x=\"${x#\"${x%%[![:space:]]*}\"}\"; sudo y": true, "cp f \"${D:-\"${HOME}\"}\"; sudo y": true, "n=$((cd /a && ls) | wc -l); sudo x": true,
		"echo \"${T:-$(sudo cat /x)}\"": true, "echo $(( $(sudo cat /x) + 1 ))": true, `printf $'it\'s\n' >/x; sudo y`: true, "echo \"costs $'5\"; sudo y": true,
		"cat <<'END OF FILE' >/x\na\nEND OF FILE\nsudo y": true, "echo \"`date`'\"; sudo y": true, "echo \"`'a' x; sudo y`\"": true,
		"y=${x//'\"'/}; sudo z": true, "y=\"${x#'\"'}\"; sudo z": true, "y=\"${x:-it's}\"; sudo z": true, `echo $$'a\'; sudo y`: true,
		"2>/dev/null sudo x": true, "2> /dev/null >>/x sudo x": true, "\"sudo\" x": true, "'/usr/bin/sudo' x": true, "s'ud'o x": true, "< /x sudo tee /y": true,
		"<<<a sudo x": true, "<<<sudo cat": false,
		"echo 'sudo' x": false, "'sudo x'": false, "> sudo ls": false,
		"ls # sudo x": false, "# sudo x; sudo y": false,
		// Not this login's sudo, or not called at all.
		"ls": false, "cat /etc/sudoers": false, "sudoedit x": false, "ls sudo.d": false, "echo sudo": false, "command -v sudo && echo yes": false,
		"dpkg -l sudo > /tmp/x": false, "apt-get install -y sudo": false, "usermod -aG sudo bob": false, "docker exec a sudo -u www x": false,
		"ssh h 'cd /x && sudo y'": false, "docker exec a sh -c \"cd /x; sudo y\"": false, "git commit -m 'x; sudo y'": false, "cat > /x <<EOF\nsudo b\nEOF": false,
		"echo 'open": false, "echo \"open": false, `ls \`: false,
		// Started by another program, where the opened login does not count.
		"timeout 30 sudo x": false, "ls | xargs -n1 sudo rm": false, "find /etc -exec sudo cat {} +": false, "sh -c 'a; sudo ls'": false,
	} {
		if got := UsesSudo(cmd); got != want {
			t.Errorf("%q = %v", cmd, got)
		}
	}
}

// Any login shell must hand the script to sh as it is.
func TestSudoScriptQuoting(t *testing.T) {
	s := sudoScript("n0")
	inner := strings.TrimSuffix(strings.TrimPrefix(s, "exec /bin/sh -c '"), "'")
	for _, bad := range []string{"'", "!", "\n", `\\`, `\'`} {
		if strings.Contains(inner, bad) {
			t.Errorf("%q in %s", bad, inner)
		}
	}
}

func TestSudoGate(t *testing.T) {
	gate := func() (*sudoGate, *[]string, *bool) {
		var sent []string
		ended := false
		g := &sudoGate{nonce: "n0", password: "pw", out: &headWriter{}, decided: make(chan struct{})}
		g.answer = func(l string) { sent = append(sent, l) }
		g.giveUp = func() { ended = true }
		return g, &sent, &ended
	}
	feed := func(g *sudoGate, parts ...string) {
		for _, p := range parts {
			if n, err := g.Write([]byte(p)); n != len(p) || err != nil {
				t.Fatal(n, err)
			}
		}
	}
	// In pieces, and what comes after the mark is the command's.
	g, sent, ended := gate()
	feed(g, "We trust you\nn0-", "ask", "", "n0-in", "\nout n0-ask", " n0-ask")
	if len(*sent) != 1 || (*sent)[0] != "pw\n" || *ended || g.out.text() != "out n0-ask n0-ask" {
		t.Errorf("sent %q, ended %v, out %q", *sent, *ended, g.out.text())
	}
	// Nobody asked before the command: it gets nothing by asking itself.
	g, sent, _ = gate()
	feed(g, "n0-in\n", "n0-ask")
	if len(*sent) != 0 {
		t.Errorf("the command got %q", *sent)
	}
	// It never comes to sudo.
	g, sent, _ = gate()
	feed(g, strings.Repeat("y\n", sudoTalkLimit), "n0-ask")
	if state, _, _ := g.result(); state != "flood" || len(*sent) != 0 || len(g.buf) > sudoTalkLimit {
		t.Errorf("%q, sent %q, %d kept", state, *sent, len(g.buf))
	}
	// Refused: once, then the input ends.
	g, sent, ended = gate()
	feed(g, "n0-ask", "Sorry, try again.\nn0-ask", "\nn0-no\n")
	if state, asked, said := g.result(); len(*sent) != 1 || !*ended || state != "no" || asked != 2 || said != "" && strings.Contains(said, "n0") {
		t.Errorf("%q %d %q, sent %q", state, asked, said, *sent)
	}
}

// It runs before the question, on whatever the LLM sends.
func TestUsesSudoIsQuick(t *testing.T) {
	var b strings.Builder
	for i := range 40000 {
		fmt.Fprintf(&b, "a <<E%d \"$(x ${y\n", i)
	}
	start := time.Now()
	UsesSudo(b.String())
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("%s for %d bytes", d, b.Len())
	}
}

func FuzzUsesSudo(f *testing.F) {
	for _, s := range []string{"a \"$(b 'c')\" `d", "cat <<A\nx\nA\n", "${a", "$((1<<4))", `\`, `"\`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { UsesSudo(s) })
}
