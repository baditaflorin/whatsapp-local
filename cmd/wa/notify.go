package main

// wa notify, and the notices of the always-on page: one macOS notification,
// by counts only, when something new needs you that WhatsApp itself does not
// tell you about: someone you asked to join a group answered, a snooze you set
// ended, and once a day how many chats have waited two days or more. It names
// no person and quotes no message; a notification is read over your shoulder.
//
// What was said is remembered in notified.json next to state.json, so the
// same thing is never announced twice. The first run only remembers what is
// there, so turning notices on does not announce the past. Nothing is said
// between 22:00 and 08:00; it waits for the morning.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["notify"] = command{
		usage: "  wa notify [--dry-run|--test] [--json]\n" +
			"                                  show a desktop notice with counts only if something new needs you\n" +
			"                                  (an answered join request, an ended snooze, a daily count of\n" +
			"                                  chats waiting 2+ days); the always-on page does this by itself\n",
		run: runNotify,
	}
}

// notifyTestBody is what wa notify --test says: no chat, no count.
const notifyTestBody = "This is a test. Real notices say counts only. Open the page: wa admin"

const (
	notifyFile    = "notified.json"
	notifyFrom    = 8  // local hour: no notice before it
	notifyTo      = 22 // and none from it
	notifyStaleAt = 9  // local hour of the daily count
	notifyStale   = 2  // days a chat waited before it counts
	notifyKeep    = 60 * 24 * time.Hour
)

// notifyNow is the clock of the notices, and adminNoticeFirst how long the
// always-on page waits before it looks the first time; tests replace both.
var (
	notifyNow        = time.Now
	adminNoticeFirst = 30 * time.Second
)

// notifySend shows a notification; tests replace it. The text goes to
// osascript as arguments, never inside the script.
var notifySend = func(ctx context.Context, title, body string) error {
	return exec.CommandContext(ctx, "osascript",
		"-e", "on run argv",
		"-e", "display notification (item 1 of argv) with title (item 2 of argv)",
		"-e", "end run", body, title).Run()
}

type noticeResult struct {
	Body     string         `json:"body,omitempty"`
	Counts   map[string]int `json:"counts"`
	Sent     bool           `json:"sent"`
	Baseline bool           `json:"baseline,omitempty"` // first run: remembered, said nothing
	Quiet    bool           `json:"quiet,omitempty"`    // the night: said nothing, will in the morning
}

func notifiedPath() string { return filepath.Join(filepath.Dir(drafts.DefaultPath()), notifyFile) }

type notified struct {
	Seen map[string]int64 `json:"seen"`
}

func loadNotified(path string) (notified, bool) {
	first := notified{Seen: map[string]int64{}}
	b, err := os.ReadFile(path)
	if err != nil {
		return first, false
	}
	var n notified
	if json.Unmarshal(b, &n) != nil || n.Seen == nil {
		return first, false
	}
	return n, true
}

func (n notified) save(path string, now time.Time) error {
	for k, at := range n.Seen {
		if now.Sub(time.Unix(at, 0)) > notifyKeep {
			delete(n.Seen, k)
		}
	}
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func runNotify(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, _, _ time.Time) error {
	if len(pos) != 0 || (o.test && o.dry) {
		return fmt.Errorf("%w: wa notify [--dry-run|--test] [--json]", errUsage)
	}
	if o.test {
		// Whether a notice reaches you at all depends on macOS settings that
		// only a notice can show: this one says nothing about your chats.
		if err := notifySend(ctx, "WhatsApp", notifyTestBody); err != nil {
			return fmt.Errorf("notification: %v (macOS may be holding notices from Script Editor: System Settings > Notifications)", err)
		}
		if o.json {
			return writeJSON(w, noticeResult{Body: notifyTestBody, Counts: map[string]int{}, Sent: true})
		}
		fmt.Fprintln(w, "said:", notifyTestBody)
		return nil
	}
	res, err := notifyOnce(ctx, s, dir, notifyNow(), o.dry, notifySend)
	if err != nil {
		return err
	}
	if o.json {
		return writeJSON(w, res)
	}
	switch {
	case res.Baseline && o.dry:
		fmt.Fprintln(w, "first run: it would remember what is there now and say nothing")
	case res.Baseline:
		fmt.Fprintln(w, "first run: remembered what is there now; notices start with what comes next")
	case res.Quiet:
		fmt.Fprintf(w, "quiet hours (%02d:00 to %02d:00): nothing said, it waits for the morning\n", notifyTo, notifyFrom)
	case res.Body == "":
		fmt.Fprintln(w, "nothing new")
	case o.dry:
		fmt.Fprintln(w, "would say:", res.Body)
	default:
		fmt.Fprintln(w, "said:", res.Body)
	}
	return nil
}

// notifyOnce says what is new, once. With dry set it changes nothing.
func notifyOnce(ctx context.Context, s *store.Store, dir string, now time.Time, dry bool, send func(context.Context, string, string) error) (noticeResult, error) {
	res := noticeResult{Counts: map[string]int{}}
	page, events, err := gatherToday(ctx, s, dir, now, 0)
	if err != nil {
		return res, err
	}
	stale := 0
	for _, r := range page.Rows {
		for _, k := range r.Kinds {
			if k == todayReply && r.Days >= notifyStale {
				stale++
				break
			}
		}
	}
	staleKey := "stale:" + now.Format("2006-01-02")
	path := notifiedPath()
	seen, existed := loadNotified(path)

	if !existed {
		res.Baseline = true
		if dry {
			return res, nil
		}
		for _, e := range events {
			seen.Seen[e.Key] = now.Unix()
		}
		seen.Seen[staleKey] = now.Unix()
		return res, seen.save(path, now)
	}
	if now.Hour() < notifyFrom || now.Hour() >= notifyTo {
		res.Quiet = true
		return res, nil
	}
	var fresh []string
	for _, e := range events {
		if _, ok := seen.Seen[e.Key]; !ok {
			fresh = append(fresh, e.Key)
			res.Counts[e.Kind]++
		}
	}
	if _, ok := seen.Seen[staleKey]; !ok && now.Hour() >= notifyStaleAt && stale > 0 {
		fresh = append(fresh, staleKey)
		res.Counts["stale"] = stale
	}
	if len(fresh) == 0 {
		return res, nil
	}
	res.Body = noticeBody(res.Counts)
	if dry {
		return res, nil
	}
	if err := send(ctx, "WhatsApp", res.Body); err != nil {
		return res, fmt.Errorf("notification: %v", err)
	}
	for _, k := range fresh {
		seen.Seen[k] = now.Unix()
	}
	res.Sent = true
	return res, seen.save(path, now)
}

// noticeBody is the words of a notice: counts and nothing else.
func noticeBody(c map[string]int) string {
	var parts []string
	if n := c[todayAnswered]; n == 1 {
		parts = append(parts, "1 join request answered")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d join requests answered", n))
	}
	if n := c[todaySnooze]; n == 1 {
		parts = append(parts, "1 snooze ended")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d snoozes ended", n))
	}
	if n := c["stale"]; n == 1 {
		parts = append(parts, "1 chat waiting 2+ days")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d chats waiting 2+ days", n))
	}
	return strings.Join(parts, "; ") + ". Open the page: wa admin"
}

// adminNotices is the loop of the always-on page: look every so often and say
// what is new, and settle drafts after a new snapshot (draftloop.go). A
// failure is logged once, not every time.
func adminNotices(ctx context.Context, dir string, every time.Duration, log io.Writer) {
	timer := time.NewTimer(adminNoticeFirst)
	defer timer.Stop()
	last := ""
	var watch draftWatch
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		err := func() error {
			s, err := store.Open(ctx, dir)
			if err != nil {
				return err
			}
			defer s.Close()
			_, err = notifyOnce(ctx, s, dir, notifyNow(), false, notifySend)
			return err
		}()
		if msg := fmt.Sprint(err); err != nil && msg != last {
			fmt.Fprintf(log, "%s notices: %v\n", time.Now().Format(time.RFC3339), err)
			last = msg
		} else if err == nil {
			last = ""
		}
		watch.step(ctx, dir, notifyNow(), log)
		timer.Reset(every)
	}
}
