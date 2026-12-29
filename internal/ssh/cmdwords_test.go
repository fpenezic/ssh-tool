package ssh

import "testing"

// Each of these does something once a shell has read it, whatever its words
// look like in the text.
func TestShellSyntaxAsks(t *testing.T) {
	for _, c := range []string{
		"ls () (touch pwn)\nls",
		"find victim '-delete'",
		`find victim "-delete"`,
		`find victim -del\ete`,
		"find victim$IFS-delete",
		"find victim $X",
		"find victim -{print,delete}",
		"find victim '-exec' touch pwn {} +",
		"find victim -delete<in",
		"sort '-o' pwn in",
		"sort *",
		"sort -*",
		`sort ""*`,
		"git diff '--output=pwn'",
		"git config alias.zz '!touch pwn' # --get",
		"git config alias.zz hello\u00a0--get",
		"git config alias.zz hello\v--get",
		"git config set --comment -l alias.zz hello",
		"git config -- alias.zz -l",
		`cat "a`,
		"cat 'a",
		`cat "$(id)"`,
		"cat a # comment",
		"$LS",
		// What follows < is a file, never the command.
		"<test rm -rf project",
		"< echo touch marker",
		"git <status push",
		"cat <",
		"cat < < x",
		"uniq data*",
		"sort a\u00a0-o\u00a0b",
		"sort a \u2013o b",
		"uniq a\vb",
		"echo \"a\u201d ; rm x ; echo \u201cb\"",
		"echo 'a\u2019 ; rm x ; echo \u2018b'",
		`echo ^"a & echo b > c & rem ^"`,
		"test -v 'a[$(touch pwn)]'",
		"test -v 'a[$x]'",
		"echo '`id`'",
		"xxd dump?",
		// Other shells: cmd.exe has no single quotes, fish escapes in them.
		"echo 'a & del x'",
		"echo 'a | del x'",
		`echo '"' "x & del y"`,
		`echo 'a\' 'b; rm x'`,
		"echo x | uniq - pwn",
		"uniq -- -in pwn",
		"xxd - out",
	} {
		if IsReadOnly(c, nil) {
			t.Errorf("IsReadOnly(%q) = true, want a prompt", c)
		}
	}
}

// Options that write or start a program, abbreviated ones included.
func TestWritingOptionsAsk(t *testing.T) {
	for _, c := range []string{
		"sort --out=pwn in",
		"sort --compress-prog=./hook big",
		"ss -D pwn",
		"ss --diag=pwn",
		"ss --kil",
		"file --comp -m magic",
		"apt list -o Dir::Bin::dpkg=./hook",
		"apt-cache policy --opt=Dir::Bin::dpkg=./hook",
		"npm ls --cache=pwn",
		"pip list --log pwn",
		"pip --python x list",
		"rpm -q --pipe ./hook",
		"dpkg -l --pre-invoke=./hook",
		"kubectl get pods --kubeconfig=./evil",
		"kubectl get pods --profile=cpu",
		"tree -R -L 1",
		"systemctl status -H evil x",
		"date 010100002030",
		"date --se=2020-01-01",
		"date -- 010100002030",
		"hostname --fil=x",
		"dmesg --cle",
		"mount --all",
		"mount --target=/ -oremount,ro",
		"journalctl --rot",
		"journalctl --cursor-file=x",
		"ifconfig eth0 -promisc",
		"git log --outpu=x",
		"rg --hostname-bin=./evil x",
	} {
		if IsReadOnly(c, nil) {
			t.Errorf("IsReadOnly(%q) = true, want a prompt", c)
		}
	}
}

func TestQuotedReadsAutoRun(t *testing.T) {
	for _, c := range []string{
		`grep -E "error|fail" /var/log/syslog | tail -5`,
		`git log --format="%h > %s" -5`,
		`grep '\.log$' file`,
		`docker ps --format '{{.Names}} {{.Status}}'`,
		"grep 'a;b' file && wc -l < file",
		"cat /var/log/*.log",
		"<file wc -l",
		"sort <in -r",
		"ls *.txt",
		"echo $HOME",
		`grep "$USER" /etc/passwd`,
		"find /var -name '*.gz' -size +10M",
		"date -d yesterday +%F",
		"date -u",
		"apt list --installed",
		"npm ls -g --depth=0",
		"pip list --outdated",
		"rpm -qa",
		"rpm -q --changelog bash",
		"dpkg -l nginx",
		"ss -tlnp | grep 443",
		"mount -l",
		"test -f /etc/passwd",
		"ifconfig -a",
		"git config --global --list",
		"git config --get user.name",
		"kubectl get pods -A -o wide",
		"sort -t, -k2 file | uniq -c",
	} {
		if !IsReadOnly(c, nil) {
			t.Errorf("IsReadOnly(%q) = false, want auto-run", c)
		}
	}
}

func TestIsDangerousSeesPastGrouping(t *testing.T) {
	for _, c := range []string{
		"(reboot)", "true &reboot", "$(reboot)", "`reboot`",
		`sh -c "rm -rf /"`, `sudo sh -c "rm -rf /etc"`, "(cd / && rm -rf *)",
		`r\m -rf /`, `rm -rf "/usr"/*`, "rm --recurs /etc", "rm -rf ${HOME}",
		`echo x > "/dev/sda"`,
		"rm -rf '/tmp/a&b' /etc",
	} {
		if !IsDangerous(c) {
			t.Errorf("IsDangerous(%q) = false", c)
		}
	}
	for _, c := range []string{
		"make 2>&1", `sh -c "systemctl restart nginx"`, "find . \\( -name a -o -name b \\)", "rm -rf ./build && make",
	} {
		if IsDangerous(c) {
			t.Errorf("IsDangerous(%q) = true", c)
		}
	}
}

func TestShellRisksKeepsNamesWhole(t *testing.T) {
	if r := ShellRisks("git -C '/tmp/a&b' push"); len(r) == 0 {
		t.Error("the push is not mentioned")
	}
}
