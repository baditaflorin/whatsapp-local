package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// at is today, at this hour, here.
func at(hour int) time.Time {
	n := time.Now()
	return time.Date(n.Year(), n.Month(), n.Day(), hour, 0, 0, 0, n.Location())
}

type sentLog struct {
	mu     sync.Mutex
	titles []string
	bodies []string
	fail   error
}

func (l *sentLog) send(_ context.Context, title, body string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return l.fail
	}
	l.titles, l.bodies = append(l.titles, title), append(l.bodies, body)
	return nil
}

func (l *sentLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.bodies)
}

func (l *sentLog) last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.bodies) == 0 {
		return ""
	}
	return l.bodies[len(l.bodies)-1]
}

func notifyFix(t *testing.T) (*store.Store, string, *sentLog) {
	t.Helper()
	s, dir := todayFix(t)
	return s, dir, &sentLog{}
}

func seenKeys(t *testing.T) map[string]int64 {
	t.Helper()
	b, err := os.ReadFile(notifiedPath())
	if err != nil {
		t.Fatal(err)
	}
	var n notified
	if err := json.Unmarshal(b, &n); err != nil {
		t.Fatal(err)
	}
	return n.Seen
}

// The sentences hold counts and nothing else: no name, no number, no text.
var countsOnly = regexp.MustCompile(`^(\d+ [a-z0-9+ ]+)(; \d+ [a-z0-9+ ]+)*\. Open the page: wa admin$`)

func TestNotifyFirstRunRemembersAndSaysNothing(t *testing.T) {
	s, dir, log := notifyFix(t)
	ctx := context.Background()
	// A dry first run changes nothing.
	res, err := notifyOnce(ctx, s, dir, at(10), true, log.send)
	if err != nil || !res.Baseline || res.Sent || res.Body != "" {
		t.Fatalf("dry first run: %+v %v", res, err)
	}
	if _, err := os.Stat(notifiedPath()); err == nil {
		t.Fatal("a dry run wrote notified.json")
	}
	// The real one remembers the two answers and today's count, and is silent.
	res, err = notifyOnce(ctx, s, dir, at(10), false, log.send)
	if err != nil || !res.Baseline || res.Sent || log.count() != 0 {
		t.Fatalf("first run: %+v %v, %d sent", res, err, log.count())
	}
	keys := seenKeys(t)
	answered := 0
	for k := range keys {
		if strings.HasPrefix(k, "answered:") {
			answered++
		}
	}
	if answered != 2 || len(keys) != 3 {
		t.Errorf("remembered %v", keys)
	}
	if _, ok := keys["stale:"+at(10).Format("2006-01-02")]; !ok {
		t.Error("today's count is not remembered, so the first notice would repeat it")
	}
	fi, _ := os.Stat(notifiedPath())
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("notified.json mode %v", fi.Mode().Perm())
	}
	// And then there is nothing new.
	res, err = notifyOnce(ctx, s, dir, at(10), false, log.send)
	if err != nil || res.Baseline || res.Body != "" || res.Sent || log.count() != 0 {
		t.Errorf("second run: %+v %v", res, err)
	}
}

func TestNotifySaysWhatIsNewOnce(t *testing.T) {
	s, dir, log := notifyFix(t)
	ctx := context.Background()
	notifyOnce(ctx, s, dir, at(10), false, log.send) // the baseline

	// An ended snooze is new.
	until := at(10).Add(-time.Hour)
	setDone(t, map[string]drafts.Done{jidEli: {At: at(10).Add(-72 * time.Hour), Until: &until}})
	res, err := notifyOnce(ctx, s, dir, at(10), true, log.send)
	if err != nil || res.Sent || log.count() != 0 || res.Body != "1 snooze ended. Open the page: wa admin" {
		t.Fatalf("dry run: %+v %v", res, err)
	}
	if len(seenKeys(t)) != 3 {
		t.Error("a dry run remembered something")
	}
	res, err = notifyOnce(ctx, s, dir, at(10), false, log.send)
	if err != nil || !res.Sent || log.count() != 1 || log.last() != res.Body || log.titles[0] != "WhatsApp" {
		t.Fatalf("run: %+v %v, sent %v", res, err, log.bodies)
	}
	if !countsOnly.MatchString(res.Body) {
		t.Errorf("%q is more than counts", res.Body)
	}
	if res.Counts[todaySnooze] != 1 || len(res.Counts) != 1 {
		t.Errorf("counts %v", res.Counts)
	}
	// Said once.
	res, _ = notifyOnce(ctx, s, dir, at(10), false, log.send)
	if res.Sent || res.Body != "" || log.count() != 1 {
		t.Errorf("repeated: %+v, sent %d", res, log.count())
	}
	if len(seenKeys(t)) != 4 {
		t.Errorf("remembered %v", seenKeys(t))
	}
}

func TestNotifyNeverNamesAnyone(t *testing.T) {
	s, dir, log := notifyFix(t)
	notifyOnce(context.Background(), s, dir, at(10), false, log.send)
	// Several things at once: every snooze that can end, and a stale day.
	until := at(10).Add(-time.Hour)
	setDone(t, map[string]drafts.Done{
		jidEli: {At: at(10).Add(-72 * time.Hour), Until: &until}, jidNico: {At: at(10).Add(-72 * time.Hour), Until: &until},
		jidMaria: {At: at(10).Add(-72 * time.Hour), Until: &until},
	})
	// Today's count has not been said yet: take its key out of what is remembered.
	seen, _ := loadNotified(notifiedPath())
	delete(seen.Seen, "stale:"+at(10).Format("2006-01-02"))
	if err := seen.save(notifiedPath(), at(10)); err != nil {
		t.Fatal(err)
	}
	res, err := notifyOnce(context.Background(), s, dir, at(10), false, log.send)
	if err != nil || !res.Sent {
		t.Fatalf("%+v %v", res, err)
	}
	if res.Counts[todaySnooze] != 3 || res.Counts["stale"] == 0 {
		t.Errorf("counts %v", res.Counts)
	}
	if !countsOnly.MatchString(res.Body) || !strings.HasPrefix(res.Body, "3 snoozes ended; ") {
		t.Errorf("%q", res.Body)
	}
	for _, name := range []string{"Eli", "Nico", "Maria", "Radu", "Sam", "Pia", "TEDx", "4073", "example.org"} {
		if strings.Contains(res.Body, name) || strings.Contains(strings.Join(log.titles, " "), name) {
			t.Errorf("the notice names %q: %q", name, res.Body)
		}
	}
}

func TestNoticeBody(t *testing.T) {
	for _, c := range []struct {
		counts map[string]int
		want   string
	}{
		{map[string]int{todayAnswered: 1}, "1 join request answered. Open the page: wa admin"},
		{map[string]int{todayAnswered: 2, todaySnooze: 1, "stale": 4}, "2 join requests answered; 1 snooze ended; 4 chats waiting 2+ days. Open the page: wa admin"},
		{map[string]int{todaySnooze: 3}, "3 snoozes ended. Open the page: wa admin"},
		{map[string]int{"stale": 1}, "1 chat waiting 2+ days. Open the page: wa admin"},
	} {
		if got := noticeBody(c.counts); got != c.want {
			t.Errorf("%v: %q, want %q", c.counts, got, c.want)
		}
		if !countsOnly.MatchString(c.want) {
			t.Errorf("%q is not counts only", c.want)
		}
	}
}

func TestNotifyQuietHours(t *testing.T) {
	s, dir, log := notifyFix(t)
	ctx := context.Background()
	notifyOnce(ctx, s, dir, at(10), false, log.send)
	until := at(6) // ended before the morning
	setDone(t, map[string]drafts.Done{jidEli: {At: at(10).Add(-72 * time.Hour), Until: &until}})
	for _, h := range []int{0, 3, 7, 22, 23} {
		res, err := notifyOnce(ctx, s, dir, at(h), false, log.send)
		if err != nil || !res.Quiet || res.Sent || log.count() != 0 {
			t.Errorf("%02d:00: %+v %v", h, res, err)
		}
	}
	if len(seenKeys(t)) != 3 {
		t.Error("the night's quiet remembered the news, so the morning would say nothing")
	}
	// The morning says it.
	res, err := notifyOnce(ctx, s, dir, at(8), false, log.send)
	if err != nil || !res.Sent || log.count() != 1 {
		t.Errorf("08:00: %+v %v", res, err)
	}
	// 21:59 is still the day.
	setDone(t, map[string]drafts.Done{jidNico: {At: at(10).Add(-72 * time.Hour), Until: &until}})
	if res, _ := notifyOnce(ctx, s, dir, at(21), false, log.send); !res.Sent {
		t.Errorf("21:00: %+v", res)
	}
}

func TestNotifyDailyCount(t *testing.T) {
	s, dir, log := notifyFix(t)
	ctx := context.Background()
	// Yesterday's baseline: only the answers are remembered, not today's count.
	page, events, _ := gatherToday(ctx, s, dir, at(9), 0)
	seen := notified{Seen: map[string]int64{}}
	for _, e := range events {
		seen.Seen[e.Key] = at(9).Unix()
	}
	if err := seen.save(notifiedPath(), at(9)); err != nil {
		t.Fatal(err)
	}
	waiting := 0
	for _, r := range page.Rows {
		if hasKind(r, todayReply) && r.Days >= notifyStale {
			waiting++
		}
	}
	if waiting == 0 {
		t.Fatal("the fixture has nobody waiting two days")
	}
	// Before nine: not yet.
	if res, _ := notifyOnce(ctx, s, dir, at(8), false, log.send); res.Sent || res.Body != "" {
		t.Errorf("08:00: %+v", res)
	}
	res, err := notifyOnce(ctx, s, dir, at(9), false, log.send)
	if err != nil || !res.Sent || res.Counts["stale"] != waiting {
		t.Fatalf("09:00: %+v %v, want %d waiting", res, err, waiting)
	}
	if !strings.Contains(res.Body, "waiting 2+ days") || !countsOnly.MatchString(res.Body) {
		t.Errorf("%q", res.Body)
	}
	// Once a day.
	if res, _ := notifyOnce(ctx, s, dir, at(15), false, log.send); res.Sent || log.count() != 1 {
		t.Errorf("15:00: %+v, %d sent", res, log.count())
	}
}

func TestNotifySendFailureIsRetried(t *testing.T) {
	s, dir, log := notifyFix(t)
	ctx := context.Background()
	notifyOnce(ctx, s, dir, at(10), false, log.send)
	until := at(10).Add(-time.Hour)
	setDone(t, map[string]drafts.Done{jidEli: {At: at(10).Add(-72 * time.Hour), Until: &until}})
	log.fail = errors.New("osascript: not allowed")
	res, err := notifyOnce(ctx, s, dir, at(10), false, log.send)
	if err == nil || !strings.Contains(err.Error(), "notification") || res.Sent {
		t.Fatalf("failure: %+v %v", res, err)
	}
	if len(seenKeys(t)) != 3 {
		t.Error("a notice that was not shown was marked as said")
	}
	log.fail = nil
	res, err = notifyOnce(ctx, s, dir, at(10), false, log.send)
	if err != nil || !res.Sent || log.count() != 1 {
		t.Errorf("retry: %+v %v", res, err)
	}
}

func TestNotifiedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "notified.json")
	if n, ok := loadNotified(path); ok || n.Seen == nil || len(n.Seen) != 0 {
		t.Errorf("missing file: %v %v", n, ok)
	}
	now := time.Now()
	n := notified{Seen: map[string]int64{"fresh": now.Unix(), "old": now.Add(-61 * 24 * time.Hour).Unix(), "edge": now.Add(-59 * 24 * time.Hour).Unix()}}
	if err := n.save(path, now); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(path)); fi.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v", fi.Mode().Perm())
	}
	got, ok := loadNotified(path)
	if !ok || len(got.Seen) != 2 || got.Seen["old"] != 0 {
		t.Errorf("after save: %v", got.Seen)
	}
	os.WriteFile(path, []byte("{broken"), 0o600)
	if n, ok := loadNotified(path); ok || len(n.Seen) != 0 {
		t.Errorf("a broken file counts as a first run: %v %v", n, ok)
	}
	os.WriteFile(path, []byte(`{"other":1}`), 0o600)
	if _, ok := loadNotified(path); ok {
		t.Error("a file without seen counts as a first run")
	}
}

func TestRunNotify(t *testing.T) {
	_, _, log := notifyFix(t)
	oldSend, oldNow := notifySend, notifyNow
	defer func() { notifySend, notifyNow = oldSend, oldNow }()
	notifySend, notifyNow = log.send, func() time.Time { return at(10) }

	out, err := runCmd(t, "notify")
	if err != nil || !strings.Contains(out, "first run: remembered") {
		t.Errorf("first: %q %v", out, err)
	}
	out, _ = runCmd(t, "notify")
	if !strings.Contains(out, "nothing new") {
		t.Errorf("nothing: %q", out)
	}
	until := at(10).Add(-time.Hour)
	setDone(t, map[string]drafts.Done{jidEli: {At: at(10).Add(-72 * time.Hour), Until: &until}})
	out, _ = runCmd(t, "notify", "--dry-run")
	if !strings.Contains(out, "would say: 1 snooze ended") || log.count() != 0 {
		t.Errorf("dry: %q", out)
	}
	out, _ = runCmd(t, "notify")
	if !strings.Contains(out, "said: 1 snooze ended") || log.count() != 1 {
		t.Errorf("said: %q", out)
	}
	notifyNow = func() time.Time { return at(23) }
	out, _ = runCmd(t, "notify")
	if !strings.Contains(out, "quiet hours") {
		t.Errorf("night: %q", out)
	}
	out, err = runCmd(t, "notify", "--json")
	var res noticeResult
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || !res.Quiet {
		t.Errorf("json: %q %v", out, err)
	}
	if _, err := runCmd(t, "notify", "extra"); !errors.Is(err, errUsage) {
		t.Errorf("an argument: %v", err)
	}
	if commands["notify"].noStore {
		t.Error("notify reads the snapshot")
	}
	if !mcpForbidden("notify", nil) {
		t.Error("an MCP tool could show notices")
	}
}

// The osascript call passes the text as arguments, never inside the script.
func TestNotifySendNeverBuildsAScript(t *testing.T) {
	src, err := os.ReadFile("notify.go")
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(src, []byte("var notifySend"))
	if i < 0 {
		t.Fatal("notifySend not found")
	}
	j := bytes.Index(src[i:], []byte("\n}\n"))
	if j < 0 {
		t.Fatal("the end of notifySend not found")
	}
	body := string(src[i : i+j])
	if !strings.Contains(body, "item 1 of argv") || !strings.Contains(body, "item 2 of argv") || strings.Contains(body, "Sprintf") || strings.Contains(body, "+ body") || strings.Contains(body, "+ title") {
		t.Errorf("notifySend builds its script from the text:\n%s", body)
	}
}

// The always-on page looks, says what is new once, and logs a failure once.
func TestAdminNoticesLoop(t *testing.T) {
	s, dir, log := notifyFix(t)
	s.Close() // the loop opens its own store on each look
	oldNow, oldFirst, oldSend := notifyNow, adminNoticeFirst, notifySend
	defer func() { notifyNow, adminNoticeFirst, notifySend = oldNow, oldFirst, oldSend }()
	notifyNow, adminNoticeFirst, notifySend = func() time.Time { return at(10) }, 5*time.Millisecond, log.send

	ctx, cancel := context.WithCancel(context.Background())
	logBuf := &lockedBuffer{}
	done := make(chan struct{})
	go func() { adminNotices(ctx, dir, 10*time.Millisecond, logBuf); close(done) }()

	wait := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 300; i++ {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	wait("the baseline", func() bool { _, err := os.Stat(notifiedPath()); return err == nil })
	if log.count() != 0 {
		t.Error("the first look said something")
	}
	until := at(10).Add(-time.Hour)
	setDone(t, map[string]drafts.Done{jidEli: {At: at(10).Add(-72 * time.Hour), Until: &until}})
	wait("the notice", func() bool { return log.count() >= 1 })
	time.Sleep(60 * time.Millisecond) // several more looks
	if log.count() != 1 {
		t.Errorf("said %d times: %v", log.count(), log.bodies)
	}
	// Stop this loop before the snapshot is broken, so that no look is half
	// way through when the file goes: the failure must then be one message.
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the loop did not stop")
	}
	if err := os.Remove(filepath.Join(dir, "ChatStorage.sqlite")); err != nil {
		t.Fatal(err)
	}
	// A snapshot that cannot be opened is logged once, however often it is looked at.
	ctx2, cancel2 := context.WithCancel(context.Background())
	failLog := &lockedBuffer{}
	done2 := make(chan struct{})
	go func() { adminNotices(ctx2, dir, 10*time.Millisecond, failLog); close(done2) }()
	wait("the failure in the log", func() bool { return strings.Contains(failLog.String(), "notices:") })
	time.Sleep(100 * time.Millisecond) // many more looks
	if n := strings.Count(failLog.String(), "notices:"); n != 1 {
		t.Errorf("the same failure was logged %d times:\n%s", n, failLog.String())
	}
	cancel2()
	select {
	case <-done2:
	case <-time.After(3 * time.Second):
		t.Fatal("the second loop did not stop")
	}
}
