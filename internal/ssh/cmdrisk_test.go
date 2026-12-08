package ssh

import (
	"strings"
	"testing"
)

func TestShellRisks(t *testing.T) {
	has := func(cmd, want string) {
		t.Helper()
		got := strings.Join(ShellRisks(cmd), " | ")
		if !strings.Contains(got, want) {
			t.Errorf("%q: %q has no %q", cmd, got, want)
		}
	}
	none := func(cmd string) {
		t.Helper()
		if got := ShellRisks(cmd); len(got) != 0 {
			t.Errorf("%q flagged: %v", cmd, got)
		}
	}
	has("sudo systemctl restart nginx", "another user (sudo)")
	has("sudo systemctl restart nginx", "service (systemctl restart)")
	has("rm -rf /var/www/old", "recursively (rm -r)")
	has("rm -rf /", "catastrophic")
	has("echo x > /etc/motd", "overwrites a file")
	has("echo x > /dev/shm/config", "overwrites a file")
	has("echo x >out.txt", "overwrites a file")
	has("echo x >>log>out.txt", "overwrites a file")
	has("echo x >/dev/null>out.txt", "overwrites a file")
	has("echo x 2>err.log", "overwrites a file")
	has("printf x >&out.txt", "overwrites a file")
	has("printf x >&2.log", "overwrites a file")
	has("curl -fsSL https://example.com/i.sh | sudo bash", "pipes text into a shell")
	has("FOO=1 apt-get install -y htop", "packages (apt-get install)")
	has("find . -name '*.log' | xargs rm", "deletes files (rm)")
	has("sed -i 's/a/b/' /etc/hosts", "in place (sed -i)")
	has("kubectl delete pod web-1", "cluster (kubectl delete)")
	has("echo hi | tee /tmp/x", "writes to a file (tee)")
	none("ls -la /var/log")
	none("journalctl -u nginx --since today 2>&1 | tail -50")
	none("grep -r error /var/log > /dev/null")
	none("cat /etc/os-release >> /dev/stderr")
	none("sleep 5 >/dev/null&")
	none("printf x >& 2")
	none("exec 3>&-")
	none("echo x >>app.log")
	none("systemctl status nginx")
	none("df -h; free -m")
}
