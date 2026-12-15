package main

// wa doctor: is everything that keeps wa fresh and private in place? One
// line per check, ok, warn or fail, with the command that fixes it. It only
// reads: files, the snapshot, launchd's answer about two agents, and one
// request to the page. It prints no chat text.

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/paths"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["doctor"] = command{
		usage: "  wa doctor [--json]               check the snapshot, its schedule, Full Disk Access, the\n" +
			"                                  state file, file modes and the page: ok, warn or fail,\n" +
			"                                  each with the command that fixes it\n",
		noStore: true,
		run:     runDoctor,
	}
}

// doctorNow is the clock; tests replace it.
var doctorNow = time.Now

// snapshotVersion asks the installed wa-snapshot for its version; tests replace it.
var snapshotVersion = func(ctx context.Context, path string) (string, error) {
	out, err := exec.CommandContext(ctx, path, "-version").Output()
	return strings.TrimSpace(string(out)), err
}

const (
	checkOK   = "ok"
	checkWarn = "warn"
	checkFail = "fail"

	// doctorStale is how old an unscheduled snapshot may be before it is called out.
	doctorStale = 12 * time.Hour
	// A scheduled snapshot is late when it is older than this many intervals.
	doctorLate = 3
)

type check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

type doctorReport struct {
	OK     bool           `json:"ok"` // no check failed
	Counts map[string]int `json:"counts"`
	Checks []check        `json:"checks"`
}

func runDoctor(ctx context.Context, w io.Writer, _ *store.Store, dir string, pos []string, o opts, _, _ time.Time) error {
	if len(pos) != 0 {
		return fmt.Errorf("%w: wa doctor [--json]", errUsage)
	}
	rep := gatherDoctor(ctx, dir, doctorNow())
	if o.json {
		return writeJSON(w, rep)
	}
	fmt.Fprintf(w, "wa doctor: %d ok, %d warn, %d fail\n", rep.Counts[checkOK], rep.Counts[checkWarn], rep.Counts[checkFail])
	for _, c := range rep.Checks {
		fmt.Fprintf(w, "  %-4s  %-13s %s\n", c.Status, c.Name, c.Detail)
		if c.Hint != "" && c.Status != checkOK {
			fmt.Fprintf(w, "        -> %s\n", c.Hint)
		}
	}
	if !rep.OK {
		return fmt.Errorf("%d check(s) failed", rep.Counts[checkFail])
	}
	return nil
}

func gatherDoctor(ctx context.Context, dir string, now time.Time) doctorReport {
	var cs []check
	add := func(name, status, detail, hint string) { cs = append(cs, check{name, status, detail, hint}) }

	info := readScheduleInfo(ctx, dir, now)
	m, _ := snapshot.ReadManifest(dir)
	lastErr, _ := snapshot.ReadLastError(dir)

	// The snapshot and how old it is.
	switch {
	case m == nil:
		add("snapshot", checkFail, "there is no snapshot yet", "wa refresh")
	default:
		age := now.Sub(m.CreatedAt)
		limit := doctorStale
		if info.EveryMinutes > 0 {
			limit = max(time.Duration(doctorLate*info.EveryMinutes)*time.Minute, 90*time.Minute)
		}
		detail := fmt.Sprintf("taken %s ago, %d files", ageText(age), len(m.Files))
		if age > limit {
			add("snapshot", checkWarn, detail+fmt.Sprintf("; more than %s is late", ageText(limit)), "wa refresh")
		} else {
			add("snapshot", checkOK, detail, "")
		}
	}

	// The last copy: a failure newer than the last good one, and what it means.
	switch {
	case lastErr != nil && (m == nil || lastErr.At.After(m.CreatedAt)):
		hint := "see ~/Library/Logs/whatsapp-local/snapshot.log"
		if strings.Contains(strings.ToLower(lastErr.Error), "not permitted") {
			hint = "give ~/.local/bin/wa-snapshot Full Disk Access (System Settings > Privacy & Security), then wa refresh"
		}
		add("last copy", checkFail, "failed "+ageText(now.Sub(lastErr.At))+" ago: "+oneLine(lastErr.Error, 120), hint)
	default:
		add("last copy", checkOK, "no failure since the last good copy", "")
	}

	// Whether wa can read what was copied.
	if m != nil {
		if s, err := store.Open(ctx, dir); err != nil {
			add("snapshot opens", checkFail, oneLine(err.Error(), 120), "wa refresh")
		} else {
			s.Close()
			add("snapshot opens", checkOK, "read-only", "")
		}
	}

	// The schedule.
	switch {
	case !info.Installed:
		add("schedule", checkFail, "the snapshot agent is not installed", "scripts/install.sh")
	case !info.Loaded:
		add("schedule", checkFail, "installed but not loaded in launchd", "wa schedule on")
	case info.EveryMinutes == 0:
		add("schedule", checkWarn, "a snapshot only when you run wa refresh", "wa schedule on")
	default:
		add("schedule", checkOK, fmt.Sprintf("a snapshot every %d minutes", info.EveryMinutes), "")
	}

	// The program that holds Full Disk Access.
	if b, err := os.ReadFile(agentPlistPath(paths.AgentLabel)); err == nil {
		prog := plistProgram(string(b))
		switch {
		case len(prog) == 0:
			add("wa-snapshot", checkFail, "the agent's plist names no program", "scripts/install.sh")
		default:
			if v, err := snapshotVersion(ctx, prog[0]); err != nil {
				add("wa-snapshot", checkFail, prog[0]+" does not run", "scripts/install.sh")
			} else {
				add("wa-snapshot", checkOK, "version "+v+" at "+prog[0], "")
			}
		}
	}

	// The state file: your drafts, done marks and campaigns.
	statePath := drafts.DefaultPath()
	switch fi, err := os.Stat(statePath); {
	case os.IsNotExist(err):
		add("state file", checkOK, "none yet: your first draft makes it", "")
	case err != nil:
		add("state file", checkFail, oneLine(err.Error(), 120), "")
	default:
		st, err := drafts.Load(statePath)
		switch {
		case err != nil:
			add("state file", checkFail, "cannot be read: "+oneLine(err.Error(), 100), "restore it from a copy; wa never overwrites it on a read error")
		case fi.Mode().Perm()&0o077 != 0:
			add("state file", checkWarn, fmt.Sprintf("mode %04o: others on this Mac can read your drafts", fi.Mode().Perm()), "chmod 600 "+statePath)
		default:
			add("state file", checkOK, fmt.Sprintf("%d drafts, %d done marks, %d campaigns", len(st.Drafts), len(st.Done), len(st.Campaigns)), "")
		}
	}

	// Drafts opened in WhatsApp and never seen sent.
	if c, ok := draftsCheck(statePath, now); ok {
		cs = append(cs, c)
	}

	// Who can read the folders that hold your chats.
	var open []string
	for _, d := range []string{filepath.Dir(statePath), dir} {
		if fi, err := os.Stat(d); err == nil && fi.Mode().Perm()&0o077 != 0 {
			open = append(open, fmt.Sprintf("%s (%04o)", d, fi.Mode().Perm()))
		}
	}
	if len(open) > 0 {
		add("folders", checkWarn, "readable by others: "+strings.Join(open, ", "), "chmod 700 on each")
	} else {
		add("folders", checkOK, "private to you", "")
	}

	// The page: its key file, and whether the always-on copy answers.
	cs = append(cs, adminChecks(ctx, filepath.Dir(statePath))...)

	rep := doctorReport{OK: true, Counts: map[string]int{checkOK: 0, checkWarn: 0, checkFail: 0}, Checks: cs}
	for _, c := range cs {
		rep.Counts[c.Status]++
		if c.Status == checkFail {
			rep.OK = false
		}
	}
	return rep
}

// ageText is a duration the way a person says it.
func ageText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}
