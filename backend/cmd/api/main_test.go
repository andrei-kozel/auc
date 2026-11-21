package main

import (
	"bytes"
	"strings"
	"testing"
)

// Bad subcommands are reported before the configuration is read, so a typo does not print a
// wall of configuration errors (or need a database).
func TestRunValidatesCommandBeforeConfig(t *testing.T) {
	t.Setenv("ENV", "broken") // would fail config.Load
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"serv"}, "unknown command"},
		{[]string{"migrate", "down"}, "usage: api migrate"},
		{[]string{"migrate", "up", "extra"}, "usage: api migrate"},
		{[]string{"admin"}, "usage: api admin grant"},
		{[]string{"admin", "revoke", "@x"}, "usage: api admin grant"},
	} {
		var out, errOut bytes.Buffer
		err := run(tc.args, &out, &errOut)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "configuration") {
			t.Errorf("run(%v) = %v, want %q before any configuration error", tc.args, err, tc.want)
		}
	}
	var out bytes.Buffer
	if err := run([]string{"version"}, &out, &out); err != nil || strings.TrimSpace(out.String()) != version {
		t.Errorf("version: %q, %v", out.String(), err)
	}
	if err := run([]string{"migrate", "up"}, &out, &out); err == nil || !strings.Contains(err.Error(), "configuration") {
		t.Errorf("a valid command must still load the configuration: %v", err)
	}
}
