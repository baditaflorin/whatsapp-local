package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/paths"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
)

// scheduleEnv installs the made-up snapshot agent into a temporary
// LaunchAgents directory and points the snapshot directory at an empty one.
func scheduleEnv(t *testing.T) (*fakeLaunchd, string, string) {
	t.Helper()
	f, agents := useFakeLaunchd(t)
	snap := t.TempDir()
	t.Setenv("WA_SNAPSHOT_DIR", snap)
	return f, agents, snap
}

func installSnapshotAgent(t *testing.T) string {
	t.Helper()
	text := snapshotPlist(t)
	if err := os.WriteFile(agentPlistPath(paths.AgentLabel), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return text
}

func writeManifest(t *testing.T, dir string, at time.Time, copyMS int64) {
	t.Helper()
	m := snapshot.Manifest{Version: 1, CreatedAt: at, Files: []snapshot.File{{Name: "ChatStorage.sqlite", Bytes: 10, DurationMS: copyMS}}}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, snapshot.ManifestName), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func runCmd(t *testing.T, cmd string, args ...string) (string, error) {
	t.Helper()
	var b bytes.Buffer
	err := run(context.Background(), cmd, args, &b)
	return b.String(), err
}

func TestScheduleOnOff(t *testing.T) {
	f, _, snap := scheduleEnv(t)
	original := installSnapshotAgent(t)
	plist := agentPlistPath(paths.AgentLabel)

	out, err := runCmd(t, "schedule")
	if err != nil || !strings.Contains(out, "only when you run wa refresh") || !strings.Contains(out, "not loaded") {
		t.Fatalf("status before: %q %v", out, err)
	}
	if scheduledMinutes() != 0 {
		t.Error("an unscheduled agent reports a schedule")
	}

	// On: the plist gets the interval, the agent is reloaded, once.
	writeManifest(t, snap, time.Now().Add(-5*time.Minute), 12000)
	f.reset()
	out, err = runCmd(t, "schedule", "on")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "every 30 minutes") || !strings.Contains(out, "takes about 12 s") {
		t.Errorf("on said %q", out)
	}
	if strings.Contains(out, "large share") {
		t.Errorf("a 12 s copy every 30 minutes is not a large share: %q", out)
	}
	b, _ := os.ReadFile(plist)
	if plistInterval(string(b)) != 1800 || scheduledMinutes() != 30 {
		t.Errorf("plist interval %d, scheduledMinutes %d", plistInterval(string(b)), scheduledMinutes())
	}
	if got := strings.Join(f.verbs(), " "); !strings.Contains(got, "bootout") || !strings.Contains(got, "bootstrap") {
		t.Errorf("launchctl calls: %s", got)
	}
	if f.state[paths.AgentLabel] != "loaded" {
		t.Errorf("the agent is %q", f.state[paths.AgentLabel])
	}
	if _, err := os.Stat(plist + ".tmp"); err == nil {
		t.Error("the temporary plist is left behind")
	}
	if fi, _ := os.Stat(plist); fi.Mode().Perm() != 0o644 {
		t.Errorf("plist mode %v", fi.Mode().Perm())
	}

	// Again: nothing to do, and launchd is not touched.
	f.reset()
	out, err = runCmd(t, "schedule", "on")
	if err != nil || !strings.Contains(out, "already") {
		t.Fatalf("on again: %q %v", out, err)
	}
	for _, v := range f.verbs() {
		if v != "print" {
			t.Errorf("a repeated `on` called launchctl %s", v)
		}
	}

	// Another interval replaces the first one.
	if _, err := runCmd(t, "schedule", "on", "--every", "2h"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(plist)
	if plistInterval(string(b)) != 7200 || strings.Count(maskComments(string(b)), "StartInterval") != 1 {
		t.Errorf("after --every 2h:\n%s", b)
	}

	// Status, as text and as JSON.
	out, _ = runCmd(t, "schedule", "status")
	if !strings.Contains(out, "every 120 minutes") || !strings.Contains(out, "last snapshot") {
		t.Errorf("status: %q", out)
	}
	out, _ = runCmd(t, "schedule", "status", "--json")
	var info scheduleInfo
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !info.Installed || !info.Loaded || info.Running || info.EveryMinutes != 120 || info.SnapshotAge == nil || info.CopySeconds == nil || *info.CopySeconds != 12 {
		t.Errorf("status json: %+v", info)
	}

	// Off: the plist is what it was before, and the agent stays loaded.
	if _, err := runCmd(t, "schedule", "off"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(plist)
	if string(b) != original {
		t.Errorf("off did not restore the plist:\n%s", b)
	}
	if f.state[paths.AgentLabel] != "loaded" || scheduledMinutes() != 0 {
		t.Errorf("after off: agent %q, minutes %d", f.state[paths.AgentLabel], scheduledMinutes())
	}
	out, _ = runCmd(t, "schedule", "off")
	if !strings.Contains(out, "already") {
		t.Errorf("off twice: %q", out)
	}
}

func TestScheduleWarnsAboutAHeavyCopy(t *testing.T) {
	_, _, snap := scheduleEnv(t)
	installSnapshotAgent(t)
	writeManifest(t, snap, time.Now(), 166000) // the measured 166 s copy
	out, err := runCmd(t, "schedule", "on", "--every", "10m")
	if err != nil || !strings.Contains(out, "takes about 166 s") || !strings.Contains(out, "large share") {
		t.Errorf("a 166 s copy every 10 minutes: %q %v", out, err)
	}
	out, err = runCmd(t, "schedule", "on", "--every", "6h")
	if err != nil || strings.Contains(out, "large share") {
		t.Errorf("a 166 s copy every 6 hours: %q %v", out, err)
	}
}

func TestScheduleRefusals(t *testing.T) {
	f, _, _ := scheduleEnv(t)
	plist := agentPlistPath(paths.AgentLabel)

	// Not installed.
	if _, err := runCmd(t, "schedule", "on"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("on without the agent: %v", err)
	}
	out, err := runCmd(t, "schedule", "status")
	if err != nil || !strings.Contains(out, "not installed") {
		t.Errorf("status without the agent: %q %v", out, err)
	}

	original := installSnapshotAgent(t)
	for _, args := range [][]string{
		{"on", "--every", "9m"}, {"on", "--every", "10m30s"}, {"on", "--every", "25h"}, {"on", "--every", "-30m"},
		{"status", "--every", "30m"}, {"off", "--every", "30m"}, {"on", "off"}, {"bogus"}, {"on", "--every", "soon"},
	} {
		_, err := runCmd(t, "schedule", args...)
		if !errors.Is(err, errUsage) {
			t.Errorf("wa schedule %v: %v", args, err)
		}
	}
	// The edges are allowed.
	for _, every := range []string{"10m", "24h", "90m"} {
		if _, err := runCmd(t, "schedule", "on", "--every", every); err != nil {
			t.Errorf("--every %s: %v", every, err)
		}
	}
	if _, err := runCmd(t, "schedule", "off"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(plist); string(b) != original {
		t.Error("the plist changed through the refusals")
	}

	// A snapshot being taken is not cut off.
	f.state[paths.AgentLabel] = "running"
	f.reset()
	_, err = runCmd(t, "schedule", "on")
	if err == nil || !strings.Contains(err.Error(), "being taken") {
		t.Errorf("on during a copy: %v", err)
	}
	if b, _ := os.ReadFile(plist); string(b) != original {
		t.Error("the plist changed while a copy was running")
	}
	for _, v := range f.verbs() {
		if v == "bootout" || v == "bootstrap" {
			t.Errorf("a running copy was reloaded with %s", v)
		}
	}
	delete(f.state, paths.AgentLabel)

	// plutil refuses: nothing is written and nothing is loaded.
	plutilLint = func(context.Context, string) error { return errors.New("not a plist") }
	f.reset()
	if _, err := runCmd(t, "schedule", "on"); err == nil || !strings.Contains(err.Error(), "not a plist") {
		t.Errorf("plutil refusal: %v", err)
	}
	if b, _ := os.ReadFile(plist); string(b) != original {
		t.Error("an invalid plist replaced the good one")
	}
	if _, err := os.Stat(plist + ".tmp"); err == nil {
		t.Error("the invalid plist is left behind")
	}
	for _, v := range f.verbs() {
		if v == "bootstrap" {
			t.Error("bootstrap ran after plutil refused")
		}
	}

	// launchctl refuses to load it.
	plutilLint = func(context.Context, string) error { return nil }
	f.failBootstrap = errors.New("exit status 5")
	if _, err := runCmd(t, "schedule", "on"); err == nil || !strings.Contains(err.Error(), "bootstrap") {
		t.Errorf("bootstrap failure: %v", err)
	}
}

func TestScheduleIsNotAnMCPTool(t *testing.T) {
	for _, tl := range mcpTools {
		if tl.cmd == "schedule" {
			t.Errorf("tool %s changes what runs on this Mac", tl.name)
		}
	}
	if !mcpForbidden("schedule", []string{"on"}) {
		t.Error("the MCP server runs wa schedule")
	}
}

// Off on an agent that is not loaded yet still loads it: the plist is already
// right, but nothing would ever take a snapshot on request.
func TestScheduleOffLoadsAnUnloadedAgent(t *testing.T) {
	f, _, _ := scheduleEnv(t)
	original := installSnapshotAgent(t)
	out, err := runCmd(t, "schedule", "off")
	if err != nil || strings.Contains(out, "already") {
		t.Fatalf("off: %q %v", out, err)
	}
	if f.state[paths.AgentLabel] != "loaded" {
		t.Errorf("the agent is %q", f.state[paths.AgentLabel])
	}
	if b, _ := os.ReadFile(agentPlistPath(paths.AgentLabel)); string(b) != original {
		t.Error("the plist changed")
	}
}
