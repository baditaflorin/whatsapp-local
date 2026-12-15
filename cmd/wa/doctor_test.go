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

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/paths"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
)

type doctorFix struct {
	t     *testing.T
	f     *fakeLaunchd
	snap  string // the snapshot directory
	state string // the state file
	now   time.Time
}

// healthy builds an environment in which every check passes: a snapshot ten
// minutes old that opens, a snapshot agent that is loaded and scheduled every
// 30 minutes, a private state file and private folders, and no always-on page.
func healthy(t *testing.T) *doctorFix {
	t.Helper()
	requestsStore(t) // a real, made-up snapshot, and WA_SNAPSHOT_DIR pointing at it
	d := &doctorFix{t: t, now: time.Now(), snap: os.Getenv("WA_SNAPSHOT_DIR")}
	d.f, _ = useFakeLaunchd(t)
	if err := os.Chmod(d.snap, 0o700); err != nil {
		t.Fatal(err)
	}
	writeManifest(t, d.snap, d.now.Add(-10*time.Minute), 8000)
	d.state = filepath.Join(t.TempDir(), "state", "state.json")
	t.Setenv("WA_STATE_FILE", d.state)
	if _, err := drafts.Update(d.state, func(*drafts.State) error { return nil }); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Dir(d.state), 0o700)
	os.Chmod(d.state, 0o600)
	text, err := withInterval(snapshotPlist(t), 1800)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentPlistPath(paths.AgentLabel), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	d.f.state[paths.AgentLabel] = "loaded"

	oldVer, oldProbe := snapshotVersion, adminProbe
	t.Cleanup(func() { snapshotVersion, adminProbe = oldVer, oldProbe })
	snapshotVersion = func(context.Context, string) (string, error) { return "abc1234", nil }
	adminProbe = func(context.Context, int, string) bool { return true }
	return d
}

func (d *doctorFix) report() doctorReport {
	d.t.Helper()
	return gatherDoctor(context.Background(), d.snap, d.now)
}

func (d *doctorFix) want(name, status string) check {
	d.t.Helper()
	for _, c := range d.report().Checks {
		if c.Name == name {
			if c.Status != status {
				d.t.Errorf("check %q is %s (%s), want %s", name, c.Status, c.Detail, status)
			}
			return c
		}
	}
	d.t.Fatalf("no check named %q", name)
	return check{}
}

func TestDoctorHealthy(t *testing.T) {
	d := healthy(t)
	rep := d.report()
	if !rep.OK || rep.Counts[checkWarn] != 0 || rep.Counts[checkFail] != 0 {
		t.Fatalf("a healthy setup: %+v", rep)
	}
	for _, name := range []string{"snapshot", "last copy", "snapshot opens", "schedule", "wa-snapshot", "state file", "drafts", "folders", "admin key", "page"} {
		d.want(name, checkOK)
	}
	if rep.Counts[checkOK] != len(rep.Checks) {
		t.Errorf("counts %v for %d checks", rep.Counts, len(rep.Checks))
	}
	out, err := runCmd(t, "doctor")
	if err != nil || !strings.Contains(out, "0 warn, 0 fail") || strings.Contains(out, "->") {
		t.Errorf("text: %q %v", out, err)
	}
	out, err = runCmd(t, "doctor", "--json")
	var got doctorReport
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || !got.OK || len(got.Checks) != len(rep.Checks) {
		t.Errorf("json: %q %v", out, err)
	}
	if _, err := runCmd(t, "doctor", "extra"); !errors.Is(err, errUsage) {
		t.Errorf("an argument: %v", err)
	}
	if !commands["doctor"].noStore {
		t.Error("doctor must work when the snapshot cannot be opened")
	}
}

func TestDoctorSnapshotAge(t *testing.T) {
	d := healthy(t)
	// Scheduled every 30 minutes: late after 90.
	writeManifest(t, d.snap, d.now.Add(-80*time.Minute), 8000)
	d.want("snapshot", checkOK)
	writeManifest(t, d.snap, d.now.Add(-100*time.Minute), 8000)
	if c := d.want("snapshot", checkWarn); c.Hint != "wa refresh" {
		t.Errorf("hint %q", c.Hint)
	}
	// Scheduled every 10 minutes: three intervals would be 30 minutes, but one
	// copy can take minutes, so nothing under 90 is late.
	short, _ := withInterval(snapshotPlist(t), 600)
	os.WriteFile(agentPlistPath(paths.AgentLabel), []byte(short), 0o644)
	writeManifest(t, d.snap, d.now.Add(-60*time.Minute), 8000)
	d.want("snapshot", checkOK)
	writeManifest(t, d.snap, d.now.Add(-100*time.Minute), 8000)
	d.want("snapshot", checkWarn)
	// Scheduled every 6 hours: late after three intervals, 18 hours.
	text, _ := withInterval(snapshotPlist(t), 6*3600)
	os.WriteFile(agentPlistPath(paths.AgentLabel), []byte(text), 0o644)
	writeManifest(t, d.snap, d.now.Add(-17*time.Hour), 8000)
	d.want("snapshot", checkOK)
	writeManifest(t, d.snap, d.now.Add(-19*time.Hour), 8000)
	d.want("snapshot", checkWarn)
	// Not scheduled: late after 12 hours, and the schedule says so too.
	os.WriteFile(agentPlistPath(paths.AgentLabel), []byte(snapshotPlist(t)), 0o644)
	writeManifest(t, d.snap, d.now.Add(-11*time.Hour), 8000)
	d.want("snapshot", checkOK)
	d.want("schedule", checkWarn)
	writeManifest(t, d.snap, d.now.Add(-13*time.Hour), 8000)
	d.want("snapshot", checkWarn)
	// No snapshot at all.
	os.Remove(filepath.Join(d.snap, snapshot.ManifestName))
	if c := d.want("snapshot", checkFail); c.Hint != "wa refresh" {
		t.Errorf("hint %q", c.Hint)
	}
	if rep := d.report(); rep.OK {
		t.Error("no snapshot is not ok")
	}
	if _, err := runCmd(t, "doctor"); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Errorf("text mode must exit non-zero on a failure: %v", err)
	}
	if _, err := runCmd(t, "doctor", "--json"); err != nil {
		t.Errorf("json mode reports, it does not fail: %v", err)
	}
}

func TestDoctorLastCopy(t *testing.T) {
	d := healthy(t)
	write := func(at time.Time, msg string) {
		b, _ := json.Marshal(snapshot.LastError{At: at, Error: msg})
		os.WriteFile(filepath.Join(d.snap, snapshot.ErrorName), b, 0o644)
	}
	// A failure from before the last good copy is history.
	write(d.now.Add(-2*time.Hour), "boom")
	d.want("last copy", checkOK)
	// A newer one is the news, and Full Disk Access has its own hint.
	write(d.now.Add(-time.Minute), "open ChatStorage.sqlite: operation not permitted")
	c := d.want("last copy", checkFail)
	if !strings.Contains(c.Hint, "Full Disk Access") || !strings.Contains(c.Detail, "not permitted") {
		t.Errorf("not permitted: %+v", c)
	}
	write(d.now.Add(-time.Minute), "disk full")
	if c := d.want("last copy", checkFail); strings.Contains(c.Hint, "Full Disk Access") || !strings.Contains(c.Hint, "snapshot.log") {
		t.Errorf("another failure: %+v", c)
	}
	// A failure with no good copy at all.
	os.Remove(filepath.Join(d.snap, snapshot.ManifestName))
	d.want("last copy", checkFail)
}

func TestDoctorSnapshotOpens(t *testing.T) {
	d := healthy(t)
	// A manifest over nothing: the files are not there.
	empty := t.TempDir()
	os.Chmod(empty, 0o700)
	writeManifest(t, empty, d.now, 1000)
	rep := gatherDoctor(context.Background(), empty, d.now)
	for _, c := range rep.Checks {
		if c.Name == "snapshot opens" && c.Status != checkFail {
			t.Errorf("an empty snapshot opens: %+v", c)
		}
	}
	if rep.OK {
		t.Error("an unreadable snapshot is ok")
	}
}

func TestDoctorSchedule(t *testing.T) {
	d := healthy(t)
	plist := agentPlistPath(paths.AgentLabel)
	delete(d.f.state, paths.AgentLabel)
	if c := d.want("schedule", checkFail); c.Hint != "wa schedule on" {
		t.Errorf("not loaded: %+v", c)
	}
	d.f.state[paths.AgentLabel] = "loaded"
	os.Remove(plist)
	if c := d.want("schedule", checkFail); !strings.Contains(c.Detail, "not installed") {
		t.Errorf("not installed: %+v", c)
	}
	// Without the agent there is no program to ask for its version.
	for _, c := range d.report().Checks {
		if c.Name == "wa-snapshot" {
			t.Errorf("wa-snapshot checked without an agent: %+v", c)
		}
	}
}

func TestDoctorSnapshotProgram(t *testing.T) {
	d := healthy(t)
	var asked string
	snapshotVersion = func(_ context.Context, p string) (string, error) { asked = p; return "9f8e7d6", nil }
	c := d.want("wa-snapshot", checkOK)
	if asked != "/home/u/.local/bin/wa-snapshot" || !strings.Contains(c.Detail, "9f8e7d6") {
		t.Errorf("asked %q: %+v", asked, c)
	}
	snapshotVersion = func(context.Context, string) (string, error) { return "", errors.New("no such file") }
	if c := d.want("wa-snapshot", checkFail); !strings.Contains(c.Detail, "does not run") {
		t.Errorf("a missing program: %+v", c)
	}
	os.WriteFile(agentPlistPath(paths.AgentLabel), []byte("<plist><dict><key>Label</key><string>x</string></dict></plist>"), 0o644)
	if c := d.want("wa-snapshot", checkFail); !strings.Contains(c.Detail, "no program") {
		t.Errorf("no program: %+v", c)
	}
}

func TestDoctorStateAndFolders(t *testing.T) {
	d := healthy(t)
	d.want("state file", checkOK)
	// Others can read your drafts.
	os.Chmod(d.state, 0o644)
	if c := d.want("state file", checkWarn); c.Hint != "chmod 600 "+d.state {
		t.Errorf("hint %q", c.Hint)
	}
	os.Chmod(d.state, 0o600)
	// A file that does not parse is a failure with advice, and is not touched.
	os.WriteFile(d.state, []byte("{ not json"), 0o600)
	c := d.want("state file", checkFail)
	if !strings.Contains(c.Hint, "never overwrites") {
		t.Errorf("hint %q", c.Hint)
	}
	if b, _ := os.ReadFile(d.state); string(b) != "{ not json" {
		t.Error("wa doctor rewrote the state file")
	}
	// No file yet is fine.
	os.Remove(d.state)
	d.want("state file", checkOK)
	// Folders: either of the two.
	os.Chmod(filepath.Dir(d.state), 0o755)
	if c := d.want("folders", checkWarn); !strings.Contains(c.Detail, filepath.Dir(d.state)) || !strings.Contains(c.Detail, "0755") {
		t.Errorf("state dir: %+v", c)
	}
	os.Chmod(filepath.Dir(d.state), 0o700)
	os.Chmod(d.snap, 0o750)
	if c := d.want("folders", checkWarn); !strings.Contains(c.Detail, d.snap) {
		t.Errorf("snapshot dir: %+v", c)
	}
}

func TestDoctorPage(t *testing.T) {
	d := healthy(t)
	stateDir := filepath.Dir(d.state)
	key := filepath.Join(stateDir, adminTokenFile)

	// A key file others can read.
	os.WriteFile(key, []byte(strings.Repeat("ab", 32)+"\n"), 0o644)
	if c := d.want("admin key", checkWarn); c.Hint != "chmod 600 "+key {
		t.Errorf("hint %q", c.Hint)
	}
	os.Chmod(key, 0o600)
	d.want("admin key", checkOK)

	// The always-on agent: installed, not loaded.
	os.MkdirAll(launchAgentsDir(), 0o755)
	os.WriteFile(agentPlistPath(adminLabel), []byte(adminPlist("/bin/wa", 8123, false)), 0o644)
	if c := d.want("page", checkWarn); c.Hint != "wa admin install" {
		t.Errorf("not loaded: %+v", c)
	}
	// Loaded, and it answers on the port the plist names, with the key's proof.
	d.f.state[adminLabel] = "loaded"
	var port int
	var token string
	adminProbe = func(_ context.Context, p int, tok string) bool { port, token = p, tok; return true }
	c := d.want("page", checkOK)
	if port != 8123 || token != strings.Repeat("ab", 32) || !strings.Contains(c.Detail, ":8123/") {
		t.Errorf("probed port %d: %+v", port, c)
	}
	// Loaded and silent.
	adminProbe = func(context.Context, int, string) bool { return false }
	if c := d.want("page", checkWarn); !strings.Contains(c.Detail, "8123") || !strings.Contains(c.Hint, "admin.log") {
		t.Errorf("silent: %+v", c)
	}
	// Loaded, but the key cannot be read: say so, do not claim it is fine.
	os.Remove(key)
	adminProbe = func(context.Context, int, string) bool { t.Error("probed without a key"); return true }
	d.want("page", checkWarn)
}

// A running agent keeps the wa file it started from, so a wa installed after it
// began is not the one that answers the page. doctor says so (found 2026-12-14:
// the page agent ran the older wa for a day).
func TestDoctorPageAgentOlderThanTheInstalledWa(t *testing.T) {
	d := healthy(t)
	stateDir := filepath.Dir(d.state)
	os.WriteFile(filepath.Join(stateDir, adminTokenFile), []byte(strings.Repeat("ab", 32)+"\n"), 0o600)
	prog := filepath.Join(t.TempDir(), "wa")
	os.WriteFile(prog, []byte("x"), 0o755)
	os.MkdirAll(launchAgentsDir(), 0o755)
	os.WriteFile(agentPlistPath(adminLabel), []byte(adminPlist(prog, 8123, false)), 0o644)
	d.f.state[adminLabel] = "running"
	d.f.pids = map[string]int{adminLabel: 4242}

	oldStart := processStart
	t.Cleanup(func() { processStart = oldStart })
	began := d.now.Add(-3 * time.Hour)
	processStart = func(_ context.Context, pid int) (time.Time, error) {
		if pid != 4242 {
			t.Errorf("asked about pid %d", pid)
		}
		return began, nil
	}
	has := func() (check, bool) {
		for _, c := range d.report().Checks {
			if c.Name == "page agent" {
				return c, true
			}
		}
		return check{}, false
	}

	// The program was replaced an hour after the agent began: stale.
	os.Chtimes(prog, began.Add(time.Hour), began.Add(time.Hour))
	c := d.want("page agent", checkWarn)
	if c.Hint != "wa admin install" || !strings.Contains(c.Detail, "older") {
		t.Errorf("stale: %+v", c)
	}
	// It was replaced before the agent began: the agent runs the wa on disk.
	os.Chtimes(prog, began.Add(-time.Hour), began.Add(-time.Hour))
	d.want("page agent", checkOK)
	// Replaced a second after it began (the install that started it): not stale.
	os.Chtimes(prog, began.Add(time.Second), began.Add(time.Second))
	d.want("page agent", checkOK)

	// Nothing to compare: no row, not a guess.
	processStart = func(context.Context, int) (time.Time, error) { return time.Time{}, errors.New("no ps") }
	if c, ok := has(); ok {
		t.Errorf("ps failed, and doctor says %+v", c)
	}
	processStart = func(context.Context, int) (time.Time, error) { t.Error("asked ps without a pid"); return began, nil }
	d.f.pids = nil
	if c, ok := has(); ok {
		t.Errorf("no pid, and doctor says %+v", c)
	}
	d.f.pids = map[string]int{adminLabel: 4242}
	os.Remove(prog)
	processStart = func(context.Context, int) (time.Time, error) { return began, nil }
	if c, ok := has(); ok {
		t.Errorf("the program is gone, and doctor says %+v", c)
	}
}

func TestAgentStatusReadsThePidOfARunningAgent(t *testing.T) {
	f, _ := useFakeLaunchd(t)
	f.state["x"], f.pids = "running", map[string]int{"x": 777}
	if got := agentStatus(context.Background(), "x"); !got.Running || got.Pid != 777 {
		t.Errorf("running: %+v", got)
	}
	f.state["y"] = "loaded"
	f.pids["y"] = 888 // launchd prints a pid only for a running job; a stopped one has none to trust
	if got := agentStatus(context.Background(), "y"); got.Running || got.Pid != 0 {
		t.Errorf("loaded: %+v", got)
	}
}

// wa doctor reads files and launchd's answers: it never writes either.
func TestDoctorChangesNothing(t *testing.T) {
	d := healthy(t)
	d.f.reset()
	before, _ := os.ReadFile(agentPlistPath(paths.AgentLabel))
	var b bytes.Buffer
	if err := runDoctor(context.Background(), &b, nil, d.snap, nil, opts{}, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	for _, v := range d.f.verbs() {
		if v != "print" {
			t.Errorf("wa doctor ran launchctl %s", v)
		}
	}
	if after, _ := os.ReadFile(agentPlistPath(paths.AgentLabel)); !bytes.Equal(before, after) {
		t.Error("wa doctor rewrote the plist")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(d.state), adminTokenFile)); err == nil {
		t.Error("wa doctor made the admin key")
	}
}

func TestAgeText(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10 * time.Second: "under a minute", 90 * time.Second: "1 min", 119 * time.Minute: "119 min",
		2 * time.Hour: "2 h", 47 * time.Hour: "47 h", 48 * time.Hour: "2 days", 100 * time.Hour: "4 days",
	} {
		if got := ageText(d); got != want {
			t.Errorf("ageText(%v) = %q, want %q", d, got, want)
		}
	}
}
