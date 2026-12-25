package ssh

import (
	"fmt"
	"strings"
	"testing"
)

func TestParsePs(t *testing.T) {
	out := "48211 nginx 72.0 4.1 php-fpm: pool www\n" +
		"99999 deploy 50.0 0.0 ps -eo pid=,user:32=,pcpu=,pmem=,args= --sort=-pcpu\n" +
		" 1022 app 18.3 31.0 java -Xmx4g -jar app.jar\n" +
		"877 nginx 3.0 0.4 nginx: worker process\n" +
		"612 root 1.0 0.2 rsyslogd -n\n" +
		"1 root 0.0 0.1 /usr/lib/systemd/systemd --switched-root\n" +
		"2 root 0.0 0.0 [kthreadd]\n"
	p := parsePs(out, topProcLimit)
	if len(p) != 6 {
		t.Fatalf("got %d rows, want 6 (7 lines minus the probe's own ps)", len(p))
	}
	if p[0].PID != 48211 || p[0].Command != "php-fpm: pool www" || p[0].CPU != 72 {
		t.Errorf("first = %+v", p[0])
	}
	for _, r := range p {
		if strings.HasPrefix(r.Command, "ps -eo") {
			t.Error("the probe's own ps must be dropped")
		}
	}
}

func TestParsePsCapsAtLimit(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 15; i++ {
		b.WriteString(fmt.Sprintf("%d root 1.0 0.1 worker-%d\n", 100+i, i))
	}
	if got := len(parsePs(b.String(), topProcLimit)); got != topProcLimit {
		t.Errorf("got %d rows, want the cap of %d", got, topProcLimit)
	}
}

func TestParseUnits(t *testing.T) {
	out := "php8.3-fpm.service loaded failed failed The PHP 8.3 FastCGI Process Manager\n" +
		"nginx.service loaded active running A high performance web server\n" +
		"\n"
	u := parseUnits(out)
	if len(u) != 2 || u[0].Unit != "php8.3-fpm.service" || u[0].Active != "failed" ||
		u[1].Description != "A high performance web server" {
		t.Fatalf("units = %+v", u)
	}
}

func TestUnitNameGuard(t *testing.T) {
	for _, bad := range []string{"a;rm -rf /", "x y", "$(id)", "a'b"} {
		if unitNameRe.MatchString(bad) {
			t.Errorf("%q passed the unit name check", bad)
		}
	}
	for _, good := range []string{"nginx.service", "getty@tty1.service", "sys-devices-x\\x2d1.device"} {
		if !unitNameRe.MatchString(good) {
			t.Errorf("%q rejected", good)
		}
	}
}

func TestParseServerStatsFailedUnits(t *testing.T) {
	base := strings.Repeat(statsSep+"\n", 9)
	s := parseServerStats(base + "__SSHTOOL_SYSTEMD__\napache2.service\nsnap.cups.cups-browsed.service\n")
	if s.FailedUnits != 2 || len(s.FailedUnitNames) != 2 || s.FailedUnitNames[0] != "apache2.service" {
		t.Errorf("failed = %d %v, want 2 names", s.FailedUnits, s.FailedUnitNames)
	}
	if s := parseServerStats(base + "__SSHTOOL_SYSTEMD__\n"); s.FailedUnits != 0 {
		t.Errorf("systemd with nothing failed must be 0, got %d", s.FailedUnits)
	}
	if s := parseServerStats(base); s.FailedUnits != -1 {
		t.Errorf("no systemctl must stay -1, got %d", s.FailedUnits)
	}
}

func TestTopProcessesOnBusyBox(t *testing.T) {
	const top = `Mem: 11483124K used, 4830928K free, 2080576K shrd, 169268K buff, 8273724K cached
CPU:   0% usr   0% sys   0% nic 100% idle   0% io   0% irq   0% sirq
Load average: 1.12 0.36 0.12 1/1049 8
  PID  PPID USER     STAT   RSS %RSS CPU %CPU COMMAND
    9     1 app      S     1.2g  31%   3   2% java -jar app.jar
   12     1 root     R <    920   0%   7  40% gzip big file
    7     1 root     R      920   0%   3   0% top -b -n 1
    3     2 root     SW       0   0%   1   0% [kthreadd]
`
	const older = "  PID  PPID USER     STAT   VSZ %VSZ %CPU COMMAND\n   20     1 www      S     4096   2%   5% nginx: worker\n"
	run := func(out string) RunFunc {
		return func(cmd string) (string, error) {
			if strings.HasPrefix(cmd, "ps ") {
				return "ps: unrecognized option: sort=-pcpu\nBusyBox v1.38.0 multi-call binary.\n", nil
			}
			return out, nil
		}
	}
	p, err := TopProcessesVia(run(top), "cpu", 10)
	if err != nil || len(p) != 3 || p[0].Command != "gzip big file" || p[0].CPU != 40 || p[0].User != "root" {
		t.Fatalf("%+v %v", p, err)
	}
	if p, _ = TopProcessesVia(run(top), "mem", 1); len(p) != 1 || p[0].PID != 9 || p[0].Mem != 31 {
		t.Errorf("%+v", p)
	}
	const wide = "  PID  PPID USER     STAT   VSZ %VSZ CPU %CPU COMMAND\n  9     1 app      S    1234m123.4   3  2.5 java\n"
	if p, _ = TopProcessesVia(run(wide), "mem", 10); len(p) != 1 || p[0].Mem != 123.4 || p[0].CPU != 2.5 {
		t.Errorf("%+v", p)
	}
	const noUsage = "  PID  PPID USER     STAT   VSZ %VSZ CPU COMMAND\n   20     1 root     t     4096   2%   3 nginx: master %CPU\n"
	if p, _ = TopProcessesVia(run(noUsage), "mem", 10); len(p) != 1 || p[0].Mem != 2 || p[0].CPU != 0 || p[0].Command != "nginx: master %CPU" {
		t.Errorf("%+v", p)
	}
	if p, err = TopProcessesVia(run(older), "cpu", 10); err != nil || len(p) != 1 || p[0].CPU != 5 || p[0].Mem != 2 || p[0].Command != "nginx: worker" {
		t.Errorf("%+v %v", p, err)
	}
}
