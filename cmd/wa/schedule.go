package main

// wa schedule: have launchd take a snapshot on its own, every so often, so
// that the page, the digest and the queue are not a day old. It edits the
// plist of the snapshot job and reloads it. It does not touch wa-snapshot:
// macOS ties Full Disk Access to that binary, and a schedule is only a line
// in the job's plist.

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/paths"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["schedule"] = command{
		usage: "  wa schedule [status|on|off] [--every 30m]\n" +
			"                                  take a snapshot by itself, every 10 minutes to 24 hours\n" +
			"                                  (default 30m); off: only when you run wa refresh\n",
		noStore: true,
		run:     runSchedule,
	}
}

const (
	scheduleDefault = 30 * time.Minute
	scheduleMin     = 10 * time.Minute
	scheduleMax     = 24 * time.Hour
)

const scheduleUsage = "wa schedule [status|on|off] [--every 30m] [--json]"

// scheduleInfo is where the snapshot job stands.
type scheduleInfo struct {
	Installed    bool `json:"installed"`
	Loaded       bool `json:"loaded"`
	Running      bool `json:"running"`
	EveryMinutes int  `json:"every_minutes"` // 0: only when you run wa refresh
	SnapshotAge  *int `json:"snapshot_age_minutes,omitempty"`
	CopySeconds  *int `json:"copy_seconds,omitempty"`
}

func readScheduleInfo(ctx context.Context, dir string, now time.Time) scheduleInfo {
	var info scheduleInfo
	if b, err := os.ReadFile(agentPlistPath(paths.AgentLabel)); err == nil {
		info.Installed = true
		info.EveryMinutes = plistInterval(string(b)) / 60
	}
	st := agentStatus(ctx, paths.AgentLabel)
	info.Loaded, info.Running = st.Loaded, st.Running
	if m, err := snapshot.ReadManifest(dir); err == nil && m != nil {
		mins := int(now.Sub(m.CreatedAt).Minutes())
		info.SnapshotAge = &mins
		var ms int64
		for _, f := range m.Files {
			ms += f.DurationMS
		}
		secs := int((ms + 500) / 1000)
		info.CopySeconds = &secs
	}
	return info
}

// scheduledMinutes is the interval in the installed plist, read without
// launchctl: 0 when the job only runs on request or is not installed.
func scheduledMinutes() int {
	b, err := os.ReadFile(agentPlistPath(paths.AgentLabel))
	if err != nil {
		return 0
	}
	return plistInterval(string(b)) / 60
}

func runSchedule(ctx context.Context, w io.Writer, _ *store.Store, dir string, pos []string, o opts, _, _ time.Time) error {
	verb := "status"
	switch {
	case len(pos) == 1:
		verb = pos[0]
	case len(pos) > 1:
		return fmt.Errorf("%w: %s", errUsage, scheduleUsage)
	}
	if o.every != 0 && verb != "on" {
		return fmt.Errorf("%w: --every goes with `wa schedule on`", errUsage)
	}
	switch verb {
	case "status":
		return scheduleStatus(ctx, w, dir, o)
	case "on":
		every := o.every
		if every == 0 {
			every = scheduleDefault
		}
		if every < scheduleMin || every > scheduleMax || every%time.Minute != 0 {
			return fmt.Errorf("%w: --every is a whole number of minutes from %d to %d (for example 30m or 2h)", errUsage, int(scheduleMin.Minutes()), int(scheduleMax.Minutes()))
		}
		return scheduleSet(ctx, w, dir, int(every.Seconds()))
	case "off":
		return scheduleSet(ctx, w, dir, 0)
	}
	return fmt.Errorf("%w: %s", errUsage, scheduleUsage)
}

func scheduleStatus(ctx context.Context, w io.Writer, dir string, o opts) error {
	info := readScheduleInfo(ctx, dir, time.Now())
	if o.json {
		return writeJSON(w, info)
	}
	switch {
	case !info.Installed:
		fmt.Fprintln(w, "the snapshot agent is not installed: run scripts/install.sh")
		return nil
	case info.EveryMinutes > 0:
		fmt.Fprintf(w, "a snapshot every %d minutes", info.EveryMinutes)
	default:
		fmt.Fprint(w, "a snapshot only when you run wa refresh")
	}
	if !info.Loaded {
		fmt.Fprint(w, " (the agent is not loaded: wa schedule on loads it)")
	}
	fmt.Fprintln(w)
	if info.SnapshotAge != nil {
		fmt.Fprintf(w, "last snapshot %d min ago", *info.SnapshotAge)
		if info.CopySeconds != nil {
			fmt.Fprintf(w, "; a copy takes about %d s", *info.CopySeconds)
		}
		fmt.Fprintln(w)
	}
	return nil
}

// scheduleSet writes the interval (0: none) into the job's plist and loads it.
func scheduleSet(ctx context.Context, w io.Writer, dir string, seconds int) error {
	path := agentPlistPath(paths.AgentLabel)
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("the snapshot agent is not installed (%v): run scripts/install.sh", err)
	}
	old := string(b)
	text, err := withInterval(old, seconds)
	if err != nil {
		return err
	}
	st := agentStatus(ctx, paths.AgentLabel)
	if text == old && st.Loaded {
		fmt.Fprintln(w, scheduleSaid(seconds, true))
		return nil
	}
	// Reloading stops a copy in progress, and a half-taken copy is wasted.
	if st.Running {
		return fmt.Errorf("a snapshot is being taken right now: run this again in a few minutes")
	}
	if text != old {
		if err := writePlist(ctx, path, text); err != nil {
			return err
		}
	}
	if err := reloadAgent(ctx, paths.AgentLabel, path); err != nil {
		return err
	}
	fmt.Fprintln(w, scheduleSaid(seconds, false))
	if seconds > 0 {
		if info := readScheduleInfo(ctx, dir, time.Now()); info.CopySeconds != nil && *info.CopySeconds > 0 {
			fmt.Fprintf(w, "a copy takes about %d s of low-priority disk work each time\n", *info.CopySeconds)
			if *info.CopySeconds*8 > seconds {
				fmt.Fprintln(w, "that is a large share of the interval: consider a longer one with --every")
			}
		}
	}
	return nil
}

func scheduleSaid(seconds int, already bool) string {
	switch {
	case seconds == 0 && already:
		return "already: a snapshot only when you run wa refresh"
	case seconds == 0:
		return "a snapshot now only when you run wa refresh"
	case already:
		return fmt.Sprintf("already: a snapshot every %d minutes", seconds/60)
	}
	return fmt.Sprintf("a snapshot every %d minutes from now on (wa schedule off stops it)", seconds/60)
}
