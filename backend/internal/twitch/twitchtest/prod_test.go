package twitchtest_test

import (
	"os/exec"
	"strings"
	"testing"
)

// The fake must never be linked into the server binary (only cmd/devtwitch and tests use it).
func TestNotLinkedIntoTheServer(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "auc/backend/cmd/api").Output()
	if err != nil {
		t.Skipf("go list unavailable: %v", err)
	}
	for _, pkg := range strings.Fields(string(out)) {
		if strings.HasSuffix(pkg, "/twitchtest") || strings.HasSuffix(pkg, "/authtest") {
			t.Fatalf("cmd/api links %s", pkg)
		}
	}
}
