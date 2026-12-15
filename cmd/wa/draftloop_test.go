package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// draftLoopFix is the requests fixture with its state file (a draft for Nico,
// one opened for Maria: neither has a chat in the snapshot) and two more drafts
// that the snapshot answers. #3 is for Eli, made 8 days ago with the text you
// sent him 7 days ago. #4 is for Radu, made 8 days ago and opened 6 days ago
// with a text you never sent; you wrote him something else 5 days ago.
func draftLoopFix(t *testing.T) (dir, state string) {
	t.Helper()
	todayFix(t)
	dir, state = os.Getenv("WA_SNAPSHOT_DIR"), os.Getenv("WA_STATE_FILE")
	now := time.Now()
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		st.Add(drafts.Draft{ChatJID: jidEli, Chat: "Eli Req", Phone: "+40731000003", Text: "Salut, trimite un link"}, now.Add(-8*24*time.Hour))
		r := st.Add(drafts.Draft{ChatJID: jidRadu, Chat: "Radu Req", Phone: "+40731000002", Text: "Altceva"}, now.Add(-8*24*time.Hour))
		d, _ := st.Find(r.ID)
		opened := now.Add(-6 * 24 * time.Hour)
		d.Status, d.Opened = drafts.StatusOpened, &opened
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return dir, state
}

// setManifest replaces the snapshot's manifest in one rename, so that a loop
// reading it at that moment sees the old one or the new one, never half of one.
func setManifest(t *testing.T, dir string, at time.Time) {
	t.Helper()
	tmp := t.TempDir()
	writeManifest(t, tmp, at, 5000)
	if err := os.Rename(filepath.Join(tmp, snapshot.ManifestName), filepath.Join(dir, snapshot.ManifestName)); err != nil {
		t.Fatal(err)
	}
}

func stateOf(t *testing.T, state string) map[int]drafts.Draft {
	t.Helper()
	st, err := drafts.Load(state)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]drafts.Draft{}
	for _, d := range st.Drafts {
		out[d.ID] = d
	}
	return out
}

type fileSnap struct {
	size  int64
	mtime time.Time
	body  string
}

// dirSnap is every file in a directory with its size, modification time and
// bytes: two of them are equal when nothing was written, made or removed.
func dirSnap(t *testing.T, dir string) map[string]fileSnap {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]fileSnap{}
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		out[e.Name()] = fileSnap{fi.Size(), fi.ModTime(), string(b)}
	}
	return out
}

// draftProbe counts what the sync step does, around the real thing.
type draftProbe struct{ manifests, opens, runs atomic.Int32 }

func probeDraftSeams(t *testing.T) *draftProbe {
	t.Helper()
	p := &draftProbe{}
	oldM, oldO, oldR, oldSend := draftManifest, draftStoreOpen, draftSyncRun, notifySend
	t.Cleanup(func() { draftManifest, draftStoreOpen, draftSyncRun, notifySend = oldM, oldO, oldR, oldSend })
	draftManifest = func(dir string) (*snapshot.Manifest, error) { p.manifests.Add(1); return oldM(dir) }
	draftStoreOpen = func(ctx context.Context, dir string) (*store.Store, error) { p.opens.Add(1); return oldO(ctx, dir) }
	draftSyncRun = func(ctx context.Context, w io.Writer, s *store.Store, dir, statePath string, now time.Time, o opts) error {
		p.runs.Add(1)
		return oldR(ctx, w, s, dir, statePath, now, o)
	}
	// Settling drafts shows no desktop notice: a test that sees one fails.
	notifySend = func(context.Context, string, string) error { t.Error("a desktop notice was shown"); return nil }
	return p
}

func (p *draftProbe) is(t *testing.T, what string, manifests, opens, runs int32) {
	t.Helper()
	if m, o, r := p.manifests.Load(), p.opens.Load(), p.runs.Load(); m != manifests || o != opens || r != runs {
		t.Errorf("%s: %d manifest reads, %d snapshot opens, %d syncs; want %d, %d, %d", what, m, o, r, manifests, opens, runs)
	}
}

var movedLine = regexp.MustCompile(`^\S+ notices: (\d+ drafts?) moved on$`)

func TestDraftSyncRunsOncePerNewSnapshot(t *testing.T) {
	dir, state := draftLoopFix(t)
	p := probeDraftSeams(t)
	ctx := context.Background()
	log := &lockedBuffer{}
	now := at(10)
	var w draftWatch
	t1 := time.Now().Add(-30 * time.Minute)
	setManifest(t, dir, t1)

	// The first look counts as new: two drafts moved on, in one line of counts.
	w.step(ctx, dir, now, log)
	p.is(t, "first look", 1, 1, 1)
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 1 || !movedLine.MatchString(lines[0]) || movedLine.FindStringSubmatch(lines[0])[1] != "2 drafts" {
		t.Fatalf("log: %q", log.String())
	}
	if !w.synced.Equal(t1) {
		t.Errorf("remembered %v, want the snapshot's time %v", w.synced, t1)
	}
	got := stateOf(t, state)
	if d := got[3]; d.Status != drafts.StatusSent || d.Sent == nil || d.Sent.Sub(time.Now().Add(-7*24*time.Hour)).Abs() > time.Minute || !d.Updated.Equal(now) {
		t.Errorf("Eli's draft, whose text you sent: %+v", d)
	}
	if d := got[4]; d.Status != drafts.StatusReplied || d.Sent == nil || d.Sent.Sub(time.Now().Add(-5*24*time.Hour)).Abs() > time.Minute || !d.Updated.Equal(now) {
		t.Errorf("Radu's draft, after which you wrote other words: %+v", d)
	}
	if got[1].Status != drafts.StatusDraft || got[2].Status != drafts.StatusOpened || got[1].Updated.Equal(now) || got[2].Updated.Equal(now) {
		t.Errorf("drafts the snapshot says nothing about were touched: %+v %+v", got[1], got[2])
	}

	// More looks at the same snapshot: nothing is read of the snapshot, nothing said.
	before := dirSnap(t, filepath.Dir(state))
	for i := 0; i < 3; i++ {
		w.step(ctx, dir, now.Add(time.Duration(i+1)*time.Minute), log)
	}
	p.is(t, "same snapshot", 4, 1, 1)
	if !reflect.DeepEqual(before, dirSnap(t, filepath.Dir(state))) {
		t.Error("a look at the same snapshot wrote something")
	}

	// An older snapshot, as one put back from a copy: not new.
	setManifest(t, dir, t1.Add(-time.Hour))
	w.step(ctx, dir, now, log)
	p.is(t, "older snapshot", 5, 1, 1)
	if !w.synced.Equal(t1) {
		t.Errorf("an older snapshot changed what is remembered: %v", w.synced)
	}

	// A newer one is one more sync, which finds nothing to change: no line, no write.
	t2 := t1.Add(10 * time.Minute)
	setManifest(t, dir, t2)
	w.step(ctx, dir, now, log)
	p.is(t, "new snapshot", 6, 2, 2)
	w.step(ctx, dir, now, log)
	p.is(t, "same new snapshot", 7, 2, 2)
	if !w.synced.Equal(t2) || strings.Count(log.String(), "\n") != 1 {
		t.Errorf("remembered %v, log %q", w.synced, log.String())
	}
	if !reflect.DeepEqual(before, dirSnap(t, filepath.Dir(state))) {
		t.Error("a sync that changed nothing wrote something")
	}

	// A snapshot one nanosecond newer is newer.
	setManifest(t, dir, t2.Add(time.Nanosecond))
	w.step(ctx, dir, now, log)
	p.is(t, "a nanosecond later", 8, 3, 3)

	// A restart remembers nothing: the first look syncs once more, and changes
	// nothing that was settled.
	var fresh draftWatch
	fresh.step(ctx, dir, now, log)
	p.is(t, "restart", 9, 4, 4)
	fresh.step(ctx, dir, now, log)
	p.is(t, "after the restart", 10, 4, 4)
	if strings.Count(log.String(), "\n") != 1 {
		t.Errorf("the restart said something: %q", log.String())
	}
}

// Nothing waits: nothing is opened, written or made, and the snapshot is not
// counted as synced, so a draft saved afterwards is looked at against it.
func TestDraftSyncSkipsWhenNoDraftWaits(t *testing.T) {
	dir, state := draftLoopFix(t)
	p := probeDraftSeams(t)
	ctx := context.Background()
	log := &lockedBuffer{}
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		for i := range st.Drafts {
			st.Drafts[i].Status = drafts.StatusDropped
		}
		st.Drafts[0].Status, st.Drafts[1].Status = drafts.StatusSent, drafts.StatusReplied
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(state, old, old); err != nil {
		t.Fatal(err)
	}
	before := dirSnap(t, filepath.Dir(state))
	var w draftWatch
	setManifest(t, dir, time.Now())
	for i := 0; i < 3; i++ {
		w.step(ctx, dir, at(10), log)
	}
	p.is(t, "nothing waits", 3, 0, 0)
	if !w.synced.IsZero() || log.String() != "" {
		t.Errorf("remembered %v, log %q", w.synced, log.String())
	}
	if !reflect.DeepEqual(before, dirSnap(t, filepath.Dir(state))) {
		t.Error("with no draft waiting, a look wrote something")
	}
	if fi, _ := os.Stat(state); !fi.ModTime().Equal(old) {
		t.Errorf("state.json was touched: %v", fi.ModTime())
	}

	// No state file at all: none is made, not even its lock.
	empty := filepath.Join(t.TempDir(), "state", "state.json")
	t.Setenv("WA_STATE_FILE", empty)
	w.step(ctx, dir, at(10), log)
	p.is(t, "no state file", 4, 0, 0)
	if _, err := os.Stat(filepath.Dir(empty)); err == nil {
		t.Error("a look made the state directory")
	}

	// A draft saved now is checked against the snapshot that is already there, once.
	t.Setenv("WA_STATE_FILE", state)
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		st.Add(drafts.Draft{ChatJID: jidEli, Chat: "Eli Req", Text: "Salut, trimite un link"}, time.Now().Add(-8*24*time.Hour))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w.step(ctx, dir, at(10), log)
	p.is(t, "a draft is saved", 5, 1, 1)
	if !movedLine.MatchString(strings.TrimSpace(log.String())) || !strings.Contains(log.String(), "1 draft moved on") {
		t.Errorf("log %q", log.String())
	}
	w.step(ctx, dir, at(10), log)
	p.is(t, "and not again", 6, 1, 1)
}

// A look that finds nothing to change leaves state.json as it was, to the
// byte and the modification time, even though it did sync.
func TestDraftSyncWritesOnlyWhenADraftMoves(t *testing.T) {
	dir, state := draftLoopFix(t)
	p := probeDraftSeams(t)
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		st.Drafts[2].Status, st.Drafts[3].Status = drafts.StatusDropped, drafts.StatusDropped // Eli and Radu: Nico and Maria wait
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(state, old, old); err != nil {
		t.Fatal(err)
	}
	before := dirSnap(t, filepath.Dir(state))
	log := &lockedBuffer{}
	var w draftWatch
	setManifest(t, dir, time.Now())
	w.step(context.Background(), dir, at(10), log)
	p.is(t, "synced", 1, 1, 1)
	if log.String() != "" {
		t.Errorf("log %q", log.String())
	}
	after := dirSnap(t, filepath.Dir(state))
	if !reflect.DeepEqual(before, after) {
		t.Errorf("the state directory changed:\n%v\n%v", before, after)
	}
	if !after["state.json"].mtime.Equal(old) {
		t.Errorf("state.json modified at %v", after["state.json"].mtime)
	}

	// And one that does move a draft rewrites it, once.
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		st.Drafts[2].Status = drafts.StatusDraft
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	setManifest(t, dir, time.Now().Add(time.Second))
	w.step(context.Background(), dir, at(10), log)
	if got := stateOf(t, state)[3]; got.Status != drafts.StatusSent {
		t.Errorf("Eli's draft is %s", got.Status)
	}
}

func TestDraftSyncFailureIsLoggedOnce(t *testing.T) {
	dir, _ := draftLoopFix(t)
	p := probeDraftSeams(t)
	realSync := draftSyncRun
	ctx := context.Background()
	log := &lockedBuffer{}
	var w draftWatch
	setManifest(t, dir, time.Now())

	failure := errors.New("sync broke")
	draftSyncRun = func(context.Context, io.Writer, *store.Store, string, string, time.Time, opts) error {
		p.runs.Add(1)
		return failure
	}
	for i := 0; i < 4; i++ {
		w.step(ctx, dir, at(10), log)
	}
	if n := strings.Count(log.String(), "notices: drafts: sync broke\n"); n != 1 || strings.Count(log.String(), "\n") != 1 {
		t.Errorf("the same failure was logged %d times:\n%s", n, log.String())
	}
	// It was not counted as synced, so each look tried again.
	p.is(t, "failing", 4, 4, 4)
	if !w.synced.IsZero() {
		t.Errorf("a failed sync was remembered: %v", w.synced)
	}

	// Another failure is another line.
	failure = errors.New("another break")
	w.step(ctx, dir, at(10), log)
	w.step(ctx, dir, at(10), log)
	if n := strings.Count(log.String(), "\n"); n != 2 || !strings.Contains(log.String(), "notices: drafts: another break\n") {
		t.Errorf("log:\n%s", log.String())
	}

	// It works again: the drafts move, the count is said, and the failure is
	// forgotten, so that the same one is said again if it comes back.
	draftSyncRun = realSync
	w.step(ctx, dir, at(10), log)
	if n := strings.Count(log.String(), "\n"); n != 3 || !strings.Contains(log.String(), "2 drafts moved on\n") {
		t.Errorf("log:\n%s", log.String())
	}
	if w.lastErr != "" || w.synced.IsZero() {
		t.Errorf("after success: %+v", w)
	}
	draftSyncRun = func(context.Context, io.Writer, *store.Store, string, string, time.Time, opts) error { return failure }
	setManifest(t, dir, time.Now().Add(time.Minute))
	w.step(ctx, dir, at(10), log)
	if n := strings.Count(log.String(), "notices: drafts: another break\n"); n != 2 {
		t.Errorf("a failure that came back was not said again:\n%s", log.String())
	}
}

func TestDraftSyncManifestAndOutputProblems(t *testing.T) {
	dir, _ := draftLoopFix(t)
	p := probeDraftSeams(t)
	ctx := context.Background()
	log := &lockedBuffer{}
	var w draftWatch

	// A manifest that cannot be read is one line, and the look that follows a good one is quiet.
	if err := os.WriteFile(filepath.Join(dir, snapshot.ManifestName), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		w.step(ctx, dir, at(10), log)
	}
	if n := strings.Count(log.String(), "\n"); n != 1 || !strings.Contains(log.String(), "notices: drafts: ") {
		t.Errorf("log:\n%s", log.String())
	}
	p.is(t, "broken manifest", 3, 0, 0)
	// No snapshot yet is not a failure: there is nothing to say.
	os.Remove(filepath.Join(dir, snapshot.ManifestName))
	w.step(ctx, dir, at(10), log)
	p.is(t, "no manifest", 4, 0, 0)
	if strings.Count(log.String(), "\n") != 1 {
		t.Errorf("log:\n%s", log.String())
	}

	// A sync whose answer is not what draftSync prints is a failure, not "no change".
	setManifest(t, dir, time.Now())
	draftSyncRun = func(_ context.Context, w io.Writer, _ *store.Store, _, _ string, _ time.Time, _ opts) error {
		io.WriteString(w, "draft #3: sent\n")
		return nil
	}
	w.step(ctx, dir, at(10), log)
	if !strings.Contains(log.String(), "notices: drafts: draft sync: ") || !w.synced.IsZero() {
		t.Errorf("log:\n%s\nremembered %v", log.String(), w.synced)
	}

	// The count in the line is the count draftSync gives, said in the singular and the plural.
	for _, c := range []struct {
		changed int
		want    string
	}{{1, "1 draft moved on"}, {5, "5 drafts moved on"}} {
		var buf lockedBuffer
		var w2 draftWatch
		draftSyncRun = func(_ context.Context, out io.Writer, _ *store.Store, _, _ string, _ time.Time, _ opts) error {
			io.WriteString(out, `{"changed": `+string(rune('0'+c.changed))+`, "waiting": []}`)
			return nil
		}
		w2.step(ctx, dir, at(10), &buf)
		if got := strings.TrimSpace(buf.String()); !movedLine.MatchString(got) || movedLine.FindStringSubmatch(got)[1]+" moved on" != c.want {
			t.Errorf("changed %d: %q", c.changed, got)
		}
	}
	// A sync that changed nothing says nothing.
	draftSyncRun = func(_ context.Context, out io.Writer, _ *store.Store, _, _ string, _ time.Time, _ opts) error {
		io.WriteString(out, `{"changed": 0, "waiting": []}`)
		return nil
	}
	var quiet lockedBuffer
	var w3 draftWatch
	w3.step(ctx, dir, at(10), &quiet)
	if quiet.String() != "" || w3.synced.IsZero() {
		t.Errorf("a sync with no change: %q, remembered %v", quiet.String(), w3.synced)
	}
}

// A state file that cannot be read is one line of the log, however many looks
// it lasts, and is left as it is.
func TestDraftSyncStateFileThatCannotBeRead(t *testing.T) {
	dir, state := draftLoopFix(t)
	p := probeDraftSeams(t)
	log := &lockedBuffer{}
	if err := os.WriteFile(state, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	setManifest(t, dir, time.Now())
	var w draftWatch
	for i := 0; i < 3; i++ {
		w.step(context.Background(), dir, at(10), log)
	}
	p.is(t, "unreadable state", 3, 0, 0)
	if n := strings.Count(log.String(), "\n"); n != 1 || !strings.Contains(log.String(), "notices: drafts: ") {
		t.Errorf("log:\n%s", log.String())
	}
	if !w.synced.IsZero() {
		t.Errorf("remembered %v", w.synced)
	}
	if b, _ := os.ReadFile(state); string(b) != "{ not json" {
		t.Error("the sync rewrote a state file it could not read")
	}
}

// A snapshot that cannot be opened is the notices' to report, once, on their
// own line: the sync waits and tries again at the next look.
func TestDraftSyncWaitsForASnapshotThatOpens(t *testing.T) {
	dir, state := draftLoopFix(t)
	p := probeDraftSeams(t)
	ctx := context.Background()
	log := &lockedBuffer{}
	setManifest(t, dir, time.Now())
	realOpen := draftStoreOpen
	draftStoreOpen = func(ctx context.Context, d string) (*store.Store, error) {
		p.opens.Add(1)
		return nil, errors.New("cannot open")
	}
	var w draftWatch
	for i := 0; i < 3; i++ {
		w.step(ctx, dir, at(10), log)
	}
	p.is(t, "cannot open", 3, 3, 0)
	if log.String() != "" || !w.synced.IsZero() {
		t.Errorf("log %q, remembered %v", log.String(), w.synced)
	}
	draftStoreOpen = realOpen
	w.step(ctx, dir, at(10), log)
	if !strings.Contains(log.String(), "2 drafts moved on") || stateOf(t, state)[3].Status != drafts.StatusSent {
		t.Errorf("after it opens: %q", log.String())
	}
}

// Shutting down in the middle of a sync is not a failure to log.
func TestDraftSyncStopsQuietly(t *testing.T) {
	dir, _ := draftLoopFix(t)
	probeDraftSeams(t)
	setManifest(t, dir, time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	draftSyncRun = func(ctx context.Context, _ io.Writer, _ *store.Store, _, _ string, _ time.Time, _ opts) error {
		cancel()
		return ctx.Err()
	}
	log := &lockedBuffer{}
	var w draftWatch
	w.step(ctx, dir, at(10), log)
	if log.String() != "" {
		t.Errorf("shutting down was logged as a failure: %q", log.String())
	}
}

// The count in a line of the log is all it says: no name, no text, no number.
func TestDraftSyncSaysCountsOnly(t *testing.T) {
	dir, _ := draftLoopFix(t)
	probeDraftSeams(t)
	setManifest(t, dir, time.Now())
	log := &lockedBuffer{}
	var w draftWatch
	w.step(context.Background(), dir, at(10), log)
	if !movedLine.MatchString(strings.TrimSpace(log.String())) {
		t.Fatalf("log %q", log.String())
	}
	for _, bad := range []string{"Eli", "Radu", "Nico", "Maria", "Salut", "Altceva", "4073", "link", "@"} {
		if strings.Contains(log.String(), bad) {
			t.Errorf("the log says %q: %q", bad, log.String())
		}
	}
}

// The loop looks at the drafts after each new snapshot only, and it stops when told to.
func TestAdminNoticesLoopSettlesDrafts(t *testing.T) {
	dir, state := draftLoopFix(t)
	p := probeDraftSeams(t)
	sent := &sentLog{}
	oldNow, oldFirst := notifyNow, adminNoticeFirst
	defer func() { notifyNow, adminNoticeFirst = oldNow, oldFirst }()
	notifyNow, adminNoticeFirst = func() time.Time { return at(10) }, 5*time.Millisecond
	notifySend = sent.send // the notices of the same look may use it; the drafts may not
	setManifest(t, dir, time.Now().Add(-time.Hour))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := &lockedBuffer{}
	done := make(chan struct{})
	go func() { adminNotices(ctx, dir, 5*time.Millisecond, log); close(done) }()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 600; i++ {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	looks := func(n int32) func() bool {
		base := p.manifests.Load()
		return func() bool { return p.manifests.Load() >= base+n }
	}

	wait("the drafts to move on", func() bool { return strings.Contains(log.String(), "2 drafts moved on") })
	got := stateOf(t, state)
	if got[3].Status != drafts.StatusSent || got[4].Status != drafts.StatusReplied {
		t.Errorf("after the first look: %s %s", got[3].Status, got[4].Status)
	}
	wait("more looks", looks(8))
	if p.runs.Load() != 1 || strings.Count(log.String(), "moved on") != 1 {
		t.Errorf("%d syncs in several looks at one snapshot; log:\n%s", p.runs.Load(), log.String())
	}

	// A new snapshot is one more.
	setManifest(t, dir, time.Now())
	wait("the next sync", func() bool { return p.runs.Load() == 2 })
	wait("more looks", looks(8))
	if p.runs.Load() != 2 {
		t.Errorf("%d syncs for two snapshots", p.runs.Load())
	}
	if strings.Count(log.String(), "moved on") != 1 || strings.Contains(log.String(), "notices: drafts:") {
		t.Errorf("log:\n%s", log.String())
	}
	if sent.count() != 0 {
		t.Errorf("a desktop notice came with it: %v", sent.bodies)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the loop did not stop")
	}
}

// The state file is changed in one place, through drafts.Update: the sync step
// has no way of its own to write it.
func TestDraftLoopHasNoWritePathOfItsOwn(t *testing.T) {
	src, err := os.ReadFile("draftloop.go")
	if err != nil {
		t.Fatal(err)
	}
	var code bytes.Buffer
	for _, line := range strings.Split(string(src), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "//") {
			code.WriteString(line + "\n")
		}
	}
	for _, bad := range []string{"os.WriteFile", "os.Create", "os.Rename", "os.OpenFile", "os.Remove", "drafts.Update", "Flock", "ioutil"} {
		if strings.Contains(code.String(), bad) {
			t.Errorf("draftloop.go writes by itself: %s", bad)
		}
	}
}

// The doctor's check: opened and never seen sent for more than three days.
func TestDoctorDrafts(t *testing.T) {
	d := healthy(t)
	if c := d.want("drafts", checkOK); c.Detail != "no opened draft has gone unseen for more than 3 days" || c.Hint != "" { // no drafts at all
		t.Errorf("%+v", c)
	}
	setDrafts := func(fn func(st *drafts.State)) {
		t.Helper()
		if _, err := drafts.Update(d.state, func(st *drafts.State) error { st.Drafts = nil; fn(st); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	add := func(st *drafts.State, status drafts.Status, created time.Time, opened *time.Time, updated time.Time) {
		dr := st.Add(drafts.Draft{ChatJID: jidEli, Chat: "Eli Req", Phone: "+40731000003", Text: "Salut Eli"}, created)
		x, _ := st.Find(dr.ID)
		x.Status, x.Opened, x.Updated = status, opened, updated
	}
	ago := func(h time.Duration) *time.Time { x := d.now.Add(-h); return &x }
	const day = 24 * time.Hour

	// Opened more than three days ago.
	setDrafts(func(st *drafts.State) { add(st, drafts.StatusOpened, d.now.Add(-5*day), ago(4*day), d.now) })
	c := d.want("drafts", checkWarn)
	if c.Detail != "1 opened draft not seen sent for 3+ days" || c.Hint != "run wa refresh, then wa draft sync; if you did not send them, drop them" {
		t.Errorf("%+v", c)
	}
	// The count, in the plural; and a fresh one does not count.
	setDrafts(func(st *drafts.State) {
		add(st, drafts.StatusOpened, d.now.Add(-9*day), ago(8*day), d.now)
		add(st, drafts.StatusOpened, d.now.Add(-9*day), ago(30*day), d.now)
		add(st, drafts.StatusOpened, d.now.Add(-9*day), ago(time.Hour), d.now)
	})
	if c := d.want("drafts", checkWarn); c.Detail != "2 opened drafts not seen sent for 3+ days" {
		t.Errorf("%+v", c)
	}
	// The edge: three days is not more than three days.
	setDrafts(func(st *drafts.State) { add(st, drafts.StatusOpened, d.now.Add(-5*day), ago(3*day), d.now) })
	d.want("drafts", checkOK)
	setDrafts(func(st *drafts.State) { add(st, drafts.StatusOpened, d.now.Add(-5*day), ago(3*day+time.Second), d.now) })
	d.want("drafts", checkWarn)
	setDrafts(func(st *drafts.State) { add(st, drafts.StatusOpened, d.now.Add(-5*day), ago(3*day-time.Second), d.now) })
	d.want("drafts", checkOK)
	// It is when it was opened that counts, not when it was made or last changed.
	setDrafts(func(st *drafts.State) {
		add(st, drafts.StatusOpened, d.now.Add(-10*day), ago(time.Hour), d.now.Add(-10*day))
	})
	d.want("drafts", checkOK)
	setDrafts(func(st *drafts.State) { add(st, drafts.StatusOpened, d.now, ago(5*day), d.now) })
	d.want("drafts", checkWarn)
	// An opened draft with no opening time goes by when it was last changed.
	setDrafts(func(st *drafts.State) { add(st, drafts.StatusOpened, d.now.Add(-9*day), nil, d.now.Add(-5*day)) })
	d.want("drafts", checkWarn)
	setDrafts(func(st *drafts.State) { add(st, drafts.StatusOpened, d.now.Add(-9*day), nil, d.now.Add(-time.Hour)) })
	d.want("drafts", checkOK)
	// Only an opened draft counts: the others are not "opened and unseen".
	for _, status := range []drafts.Status{drafts.StatusDraft, drafts.StatusSent, drafts.StatusReplied, drafts.StatusDropped} {
		setDrafts(func(st *drafts.State) { add(st, status, d.now.Add(-20*day), ago(10*day), d.now.Add(-10*day)) })
		if c := d.want("drafts", checkOK); c.Hint != "" {
			t.Errorf("%s: %+v", status, c)
		}
	}
	// Counts only, in the report and in the text.
	setDrafts(func(st *drafts.State) { add(st, drafts.StatusOpened, d.now.Add(-5*day), ago(4*day), d.now) })
	rep := d.report()
	if !rep.OK || rep.Counts[checkWarn] != 1 || rep.Counts[checkFail] != 0 {
		t.Errorf("a warning only: %+v", rep.Counts)
	}
	out, err := runCmd(t, "doctor")
	if err != nil || !strings.Contains(out, "1 opened draft not seen sent for 3+ days") || !strings.Contains(out, "-> run wa refresh, then wa draft sync; if you did not send them, drop them") {
		t.Errorf("text: %q %v", out, err)
	}
	for _, name := range []string{"Eli", "Salut"} {
		if strings.Contains(out, name) {
			t.Errorf("wa doctor names %q:\n%s", name, out)
		}
	}
	// A state file that cannot be read is the state file's check to report.
	os.WriteFile(d.state, []byte("{ not json"), 0o600)
	rep = d.report()
	for _, c := range rep.Checks {
		if c.Name == "drafts" {
			t.Errorf("a drafts check without a state file to read: %+v", c)
		}
	}
	d.want("state file", checkFail)
	// And no state file at all is nothing opened.
	os.Remove(d.state)
	d.want("drafts", checkOK)
}

// wa doctor only reads: the drafts check changes no file and makes none.
func TestDoctorDraftsChangesNothing(t *testing.T) {
	d := healthy(t)
	if _, err := drafts.Update(d.state, func(st *drafts.State) error {
		dr := st.Add(drafts.Draft{ChatJID: jidEli, Chat: "Eli Req", Text: "Salut Eli"}, d.now.Add(-9*24*time.Hour))
		x, _ := st.Find(dr.ID)
		opened := d.now.Add(-5 * 24 * time.Hour)
		x.Status, x.Opened = drafts.StatusOpened, &opened
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(d.state, old, old); err != nil {
		t.Fatal(err)
	}
	before := dirSnap(t, filepath.Dir(d.state))
	d.want("drafts", checkWarn)
	var b bytes.Buffer
	if err := runDoctor(context.Background(), &b, nil, d.snap, nil, opts{json: true}, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `"drafts"`) {
		t.Errorf("the report has no drafts check:\n%s", b.String())
	}
	if after := dirSnap(t, filepath.Dir(d.state)); !reflect.DeepEqual(before, after) {
		t.Errorf("wa doctor changed the state directory:\n%v\n%v", before, after)
	}
	if st := stateOf(t, d.state)[1]; st.Status != drafts.StatusOpened {
		t.Errorf("wa doctor moved a draft on: %+v", st)
	}
}
