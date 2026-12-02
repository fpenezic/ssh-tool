package main

import (
	"errors"
	"testing"
)

func TestNotificationKindSetting(t *testing.T) {
	for _, k := range []string{"prompt", "llm", "sharing", "updates", "terminal"} {
		if got := notificationKindSetting(k); got != "notify_"+k {
			t.Errorf("%s: got %q", k, got)
		}
	}
	for _, k := range []string{"", "notifications_enabled", "PROMPT", "x"} {
		if got := notificationKindSetting(k); got != "" {
			t.Errorf("%q: want empty, got %q", k, got)
		}
	}
}

func TestSettingOn(t *testing.T) {
	cases := []struct {
		v    string
		ok   bool
		err  error
		want bool
	}{
		{"", false, nil, true},
		{"", true, nil, true},
		{"1", true, nil, true},
		{"true", true, nil, true},
		{"0", true, nil, false},
		{"false", true, nil, false},
		{"0", true, errors.New("db"), true},
	}
	for _, c := range cases {
		if got := settingOn(c.v, c.ok, c.err); got != c.want {
			t.Errorf("settingOn(%q,%v,%v) = %v", c.v, c.ok, c.err, got)
		}
	}
}
