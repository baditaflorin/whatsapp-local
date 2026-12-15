package main

// What wa schedule, wa doctor and wa admin install share about launchd: the
// agent files in ~/Library/LaunchAgents and the launchctl calls that load and
// look at them. Tests replace the three variables, so none of them touches
// the real launchd.

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	// launchctl runs launchctl and returns what it printed.
	launchctl = func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "launchctl", args...).CombinedOutput()
	}
	// plutilLint checks that a file is a well-formed plist.
	plutilLint = func(ctx context.Context, path string) error {
		if out, err := exec.CommandContext(ctx, "plutil", "-lint", path).CombinedOutput(); err != nil {
			return fmt.Errorf("plutil -lint %s: %v: %s", path, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	// launchAgentsDir is where the agents of this user live.
	launchAgentsDir = func() string {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		return filepath.Join(home, "Library", "LaunchAgents")
	}
)

// agentTarget is how launchctl names one loaded agent of this user.
func agentTarget(label string) string { return fmt.Sprintf("gui/%d/%s", os.Getuid(), label) }

func agentDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func agentPlistPath(label string) string {
	return filepath.Join(launchAgentsDir(), label+".plist")
}

// agentState is what launchd says about one agent.
type agentState struct {
	Loaded  bool
	Running bool
	Pid     int // the running process; 0 when launchd does not say
}

var agentPidRE = regexp.MustCompile(`(?m)^\s*pid = (\d+)\s*$`)

func agentStatus(ctx context.Context, label string) agentState {
	out, err := launchctl(ctx, "print", agentTarget(label))
	if err != nil {
		return agentState{}
	}
	st := agentState{Loaded: true, Running: strings.Contains(string(out), "state = running")}
	if m := agentPidRE.FindSubmatch(out); m != nil && st.Running {
		st.Pid, _ = strconv.Atoi(string(m[1]))
	}
	return st
}

// processStart is when a process began (ps's own answer); tests replace it.
var processStart = func(ctx context.Context, pid int) (time.Time, error) {
	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return time.Time{}, err
	}
	return time.ParseInLocation("Mon Jan _2 15:04:05 2006", strings.Join(strings.Fields(string(out)), " "), time.Local)
}

// reloadAgent loads the agent's plist, replacing the loaded one if there is
// one. It does not stop a running copy: callers check agentStatus first.
func reloadAgent(ctx context.Context, label, plist string) error {
	launchctl(ctx, "bootout", agentTarget(label)) // not loaded yet is fine
	if out, err := launchctl(ctx, "bootstrap", agentDomain(), plist); err != nil {
		return fmt.Errorf("launchctl bootstrap %s: %v: %s", plist, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// writePlist replaces a plist atomically, after plutil has accepted it.
func writePlist(ctx context.Context, path, text string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	if err := plutilLint(ctx, tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

var intervalRE = regexp.MustCompile(`\s*<key>StartInterval</key>\s*<integer>(\d+)</integer>`)

// maskComments blanks the XML comments of a plist, keeping every offset, so
// that the example in a comment is not taken for a setting.
func maskComments(text string) string {
	b := []byte(text)
	for i := 0; ; {
		start := bytes.Index(b[i:], []byte("<!--"))
		if start < 0 {
			break
		}
		start += i
		end := bytes.Index(b[start:], []byte("-->"))
		if end < 0 {
			end = len(b) - start - 3
		}
		for j := start; j < start+end+3 && j < len(b); j++ {
			if b[j] != '\n' {
				b[j] = ' '
			}
		}
		i = start + end + 3
		if i >= len(b) {
			break
		}
	}
	return string(b)
}

// plistInterval is the StartInterval of a plist in seconds; 0 when it has none.
func plistInterval(text string) int {
	m := intervalRE.FindStringSubmatch(maskComments(text))
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// withInterval is the plist with StartInterval set to seconds, or without
// one when seconds is 0.
func withInterval(text string, seconds int) (string, error) {
	masked := maskComments(text)
	loc := intervalRE.FindStringIndex(masked)
	if seconds <= 0 {
		if loc == nil {
			return text, nil
		}
		return text[:loc[0]] + text[loc[1]:], nil
	}
	entry := fmt.Sprintf("\n\t<key>StartInterval</key>\n\t<integer>%d</integer>", seconds)
	if loc != nil {
		return text[:loc[0]] + entry + text[loc[1]:], nil
	}
	i := strings.Index(masked, "<dict>")
	if i < 0 {
		return "", errors.New("the plist has no <dict>")
	}
	i += len("<dict>")
	return text[:i] + entry + text[i:], nil
}

var programRE = regexp.MustCompile(`(?s)<key>ProgramArguments</key>\s*<array>(.*?)</array>`)
var stringRE = regexp.MustCompile(`<string>(.*?)</string>`)

// plistProgram is the ProgramArguments of a plist: the program and its arguments.
func plistProgram(text string) []string {
	m := programRE.FindStringSubmatch(maskComments(text))
	if m == nil {
		return nil
	}
	var out []string
	for _, s := range stringRE.FindAllStringSubmatch(m[1], -1) {
		out = append(out, xmlUnescape(s[1]))
	}
	return out
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func xmlUnescape(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&").Replace(s)
}
