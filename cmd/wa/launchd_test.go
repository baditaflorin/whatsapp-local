package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// fakeLaunchd stands in for launchctl, the plist directory and plutil.
type fakeLaunchd struct {
	calls         [][]string
	state         map[string]string // label: "loaded" or "running"; missing: not loaded
	pids          map[string]int    // label: the pid launchd prints for a running agent
	failBootstrap error
}

func (f *fakeLaunchd) verbs() []string {
	var v []string
	for _, c := range f.calls {
		v = append(v, c[0])
	}
	return v
}

func (f *fakeLaunchd) reset() { f.calls = nil }

// useFakeLaunchd replaces launchctl, the LaunchAgents directory and plutil
// for one test and returns the fake and the directory.
func useFakeLaunchd(t *testing.T) (*fakeLaunchd, string) {
	t.Helper()
	f := &fakeLaunchd{state: map[string]string{}}
	dir := t.TempDir()
	oldCtl, oldDir, oldLint := launchctl, launchAgentsDir, plutilLint
	t.Cleanup(func() { launchctl, launchAgentsDir, plutilLint = oldCtl, oldDir, oldLint })
	launchctl = func(_ context.Context, args ...string) ([]byte, error) {
		f.calls = append(f.calls, append([]string(nil), args...))
		switch args[0] {
		case "print":
			switch f.state[path.Base(args[1])] {
			case "":
				return []byte("Could not find service"), errors.New("exit status 113")
			case "running":
				if pid := f.pids[path.Base(args[1])]; pid > 0 {
					return []byte(fmt.Sprintf("state = running\n\tpid = %d\n", pid)), nil
				}
				return []byte("state = running\n"), nil
			}
			return []byte("state = not running\n"), nil
		case "bootout":
			label := path.Base(args[1])
			if f.state[label] == "" {
				return []byte("No such process"), errors.New("exit status 3")
			}
			delete(f.state, label)
		case "bootstrap":
			if f.failBootstrap != nil {
				return []byte("Bootstrap failed: 5"), f.failBootstrap
			}
			f.state[strings.TrimSuffix(filepath.Base(args[2]), ".plist")] = "loaded"
		}
		return nil, nil
	}
	launchAgentsDir = func() string { return dir }
	plutilLint = func(_ context.Context, p string) error {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		d := xml.NewDecoder(bytes.NewReader(b))
		for {
			if _, err := d.Token(); err == io.EOF {
				return nil
			} else if err != nil {
				return err
			}
		}
	}
	return f, dir
}

// snapshotPlist is the repository's template filled in, with the comment that
// shows how to add StartInterval by hand.
func snapshotPlist(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../launchd/com.baditaflorin.whatsapp-local.snapshot.plist")
	if err != nil {
		t.Fatal(err)
	}
	return strings.NewReplacer("__BIN__", "/home/u/.local/bin", "__LOGS__", "/home/u/Library/Logs/whatsapp-local").Replace(string(b))
}

func TestMaskComments(t *testing.T) {
	in := "a <!-- one\n two --> b <!-- three --> c"
	got := maskComments(in)
	if len(got) != len(in) {
		t.Fatalf("length %d, want %d: offsets must stay", len(got), len(in))
	}
	if strings.Contains(got, "one") || strings.Contains(got, "three") || !strings.Contains(got, "a ") || !strings.HasSuffix(got, " c") {
		t.Errorf("masked %q", got)
	}
	if strings.Count(got, "\n") != 1 {
		t.Errorf("lines moved: %q", got)
	}
	// An unterminated comment hides the rest, and nothing panics.
	if got := maskComments("x <!-- never closed <key>StartInterval</key>"); strings.Contains(got, "Start") {
		t.Errorf("unterminated comment: %q", got)
	}
	if maskComments("no comments") != "no comments" {
		t.Error("text without comments changed")
	}
}

func TestPlistInterval(t *testing.T) {
	base := snapshotPlist(t)
	if !strings.Contains(base, "<key>StartInterval</key>") {
		t.Fatal("the template must keep its example StartInterval in a comment: this test checks it is not taken for a setting")
	}
	if n := plistInterval(base); n != 0 {
		t.Errorf("the example in the comment counts as a setting: %d", n)
	}
	on, err := withInterval(base, 1800)
	if err != nil {
		t.Fatal(err)
	}
	if n := plistInterval(on); n != 1800 {
		t.Errorf("interval %d, want 1800", n)
	}
	if strings.Count(maskComments(on), "StartInterval") != 1 {
		t.Errorf("not exactly one setting:\n%s", on)
	}
	if !strings.Contains(on, "<key>Label</key>") || !strings.Contains(on, "<key>RunAtLoad</key>") {
		t.Error("the rest of the plist changed")
	}
	// Changing it keeps one setting; removing it leaves the plist as it was.
	again, _ := withInterval(on, 7200)
	if plistInterval(again) != 7200 || strings.Count(maskComments(again), "StartInterval") != 1 {
		t.Errorf("changed interval:\n%s", again)
	}
	off, _ := withInterval(again, 0)
	if off != base {
		t.Errorf("off is not the original plist:\n%s", off)
	}
	if same, _ := withInterval(base, 0); same != base {
		t.Error("removing what is not there changed the plist")
	}
	if _, err := withInterval("<plist></plist>", 600); err == nil {
		t.Error("a plist without a dict was accepted")
	}
}

func TestPlistProgram(t *testing.T) {
	got := plistProgram(snapshotPlist(t))
	if len(got) != 1 || got[0] != "/home/u/.local/bin/wa-snapshot" {
		t.Errorf("program %q", got)
	}
	text := adminPlist("/tmp/a&b/<wa>", 8800, true)
	got = plistProgram(text)
	want := []string{"/tmp/a&b/<wa>", "admin", "--service", "--port", "8800", "--quiet"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("program %q, want %q", got, want)
	}
	if plistProgram("<plist/>") != nil {
		t.Error("a plist without a program")
	}
}
