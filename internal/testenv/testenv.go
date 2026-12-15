// Package testenv keeps `go test` away from the data of whoever runs it.
//
// whatsapp-local reads WhatsApp's files, a snapshot of them and a state file
// full of drafts, all found from HOME or from the WA_* variables. A contributor
// who runs the tests has real ones, so every test package starts with
//
//	func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
//
// which points HOME at a fresh temporary folder, unsets the WA_* variables and
// removes the folder afterwards. A test that needs a particular place still
// sets it with t.Setenv, as before. internal/policy fails if a test package
// forgets.
package testenv

import (
	"fmt"
	"os"
	"testing"
)

// Pinned are the variables that name where chats and state live.
var pinned = []string{"WA_SNAPSHOT_DIR", "WA_STATE_FILE"}

// Run runs the package's tests with an empty temporary HOME and returns the
// exit code for os.Exit.
func Run(m *testing.M) int {
	home, err := os.MkdirTemp("", "wa-test-home-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "testenv:", err)
		return 1
	}
	defer os.RemoveAll(home)
	if err := os.Setenv("HOME", home); err != nil {
		fmt.Fprintln(os.Stderr, "testenv:", err)
		return 1
	}
	for _, k := range pinned {
		os.Unsetenv(k)
	}
	return m.Run()
}
