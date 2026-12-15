package testenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baditaflorin/whatsapp-local/internal/paths"
)

func TestMain(m *testing.M) { os.Exit(Run(m)) }

// Every default location is found from HOME, so an empty temporary HOME is
// enough to keep a test away from the developer's real chats.
func TestRunPointsEverythingAtATemporaryHome(t *testing.T) {
	home := os.Getenv("HOME")
	if !strings.HasPrefix(filepath.Base(home), "wa-test-home-") || !strings.HasPrefix(home, os.TempDir()) {
		t.Fatalf("HOME is %q: not a temporary test home", home)
	}
	for _, k := range pinned {
		if v := os.Getenv(k); v != "" {
			t.Errorf("%s is %q: it must be unset so defaults are used", k, v)
		}
	}
	for name, p := range map[string]string{"source": paths.DefaultSource(), "snapshot": paths.DefaultSnapshotDir()} {
		if !strings.HasPrefix(p, home) {
			t.Errorf("the default %s path %q is outside the test home", name, p)
		}
		if _, err := os.Stat(p); err == nil {
			t.Errorf("the default %s path exists in a fresh test home", name)
		}
	}
}
