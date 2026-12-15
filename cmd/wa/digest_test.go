package main

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// digestAt fixes the clock to 25 Nov 2026 09:00 UTC, a few days after the
// messages of replyStore: Dana wrote last on the 20th, you wrote last to both
// Anas on the 19th.
func digestAt(t *testing.T) time.Time {
	t.Helper()
	now := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	old := digestNow
	digestNow = func() time.Time { return now }
	t.Cleanup(func() { digestNow = old })
	return now
}

func TestDigestCounts(t *testing.T) {
	now := digestAt(t)
	_, dir := replyStore(t)
	// You promised something in the group on the 21st and wrote nothing there since.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "ChatStorage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO ZWAMESSAGE VALUES (6, 1, 1, ` + nov(21, 9) + `, NULL, 'Îți trimit mâine lista', 0, NULL)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	since := now.AddDate(0, 0, -30)

	// Nothing saved yet.
	p, err := gatherDigest(context.Background(), s, dir, since, now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Waiting != 1 || p.Stale != 1 || p.Hidden != 0 || len(p.Longest) != 1 || p.Longest[0].Name != "Dana ~ hiker" || p.Longest[0].Days != 4 {
		t.Fatalf("plain digest = %+v", p)
	}
	if p.NotAnswering != 2 || p.PromisesOpen != 1 || p.DraftsToOpen+p.DraftsOpened != 0 || len(p.Campaigns) != 0 || len(p.SnoozesEnding) != 0 {
		t.Fatalf("plain digest = %+v", p)
	}
	if p.SnapshotAge != nil {
		t.Fatalf("no manifest, no snapshot age: %v", *p.SnapshotAge)
	}

	// Dana is marked done, Ana Popescu is snoozed until tonight, two drafts
	// wait (one opened), and a campaign has one draft not opened.
	ana, popescu := "40711111111@s.whatsapp.net", "40712222222@s.whatsapp.net"
	late := now.Add(10 * time.Hour)
	far := now.Add(5 * 24 * time.Hour)
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		d1 := st.Add(drafts.Draft{ChatJID: ana, Chat: "Ana Pop", Text: "Da"}, now)
		st.Add(drafts.Draft{ChatJID: popescu, Chat: "Ana Popescu", Text: "Salut"}, now)
		st.Add(drafts.Draft{ChatJID: ana, Chat: "Ana Pop", Text: "walk text", Campaign: "walk"}, now)
		d, _ := st.Find(d1.ID)
		d.Status = drafts.StatusOpened
		st.Campaigns = map[string]drafts.Campaign{"walk": {Name: "walk", Created: now, People: []string{ana}}}
		st.Done = map[string]drafts.Done{
			"99999@lid": {At: now},
			popescu:     {At: now, Until: &late},
			ana:         {At: now, Until: &far}, // ends in 5 days: not listed
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p, err = gatherDigest(context.Background(), s, dir, since, now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Waiting != 0 || p.Hidden != 1 || p.Stale != 0 || len(p.Longest) != 0 {
		t.Fatalf("with Dana done: %+v", p)
	}
	if p.DraftsToOpen != 2 || p.DraftsOpened != 1 {
		t.Fatalf("drafts: %d to open, %d opened", p.DraftsToOpen, p.DraftsOpened)
	}
	if len(p.SnoozesEnding) != 1 || p.SnoozesEnding[0].Name != "Ana Popescu" {
		t.Fatalf("snoozes ending = %+v", p.SnoozesEnding)
	}
	if len(p.Campaigns) != 1 || p.Campaigns[0].Name != "walk" || p.Campaigns[0].People != 1 || p.Campaigns[0].ToOpen != 1 {
		t.Fatalf("campaigns = %+v", p.Campaigns)
	}

	var out bytes.Buffer
	renderDigest(&out, p)
	for _, want := range []string{"0 conversations wait for you", "(1 more marked done or snoozed)", "DRAFTS", "2 to open",
		"1 opened and not seen sent", "SNOOZE ENDING", "Ana Popescu", "CAMPAIGNS", "walk: 1 people, 1 to open, 0 sent, 0 answered", "NOT ANSWERING"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("digest page lacks %q:\n%s", want, out.String())
		}
	}
}

func TestLongestWaiting(t *testing.T) {
	at := func(d int) *time.Time { t := time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC); return &t }
	asks := []digestAsk{{Name: "c", Last: at(12)}, {Name: "a", Last: at(3)}, {Name: "d", Last: at(20)}, {Name: "b", Last: at(8)},
		{Name: "e", Last: at(22)}, {Name: "f", Last: at(23)}, {Name: "g", Last: at(1)}}
	names := func(as []digestAsk) string {
		var out []string
		for _, a := range as {
			out = append(out, a.Name)
		}
		return strings.Join(out, "")
	}
	if got := names(longestWaiting(asks, 5)); got != "gabcd" {
		t.Fatalf("longest 5 = %q, want gabcd (oldest first, the newest two left out)", got)
	}
	if names(asks) != "cadbefg" {
		t.Fatalf("the input was reordered: %q", names(asks))
	}
	if got := names(longestWaiting(asks[:2], 5)); got != "ac" {
		t.Fatalf("fewer than n = %q", got)
	}
}

func TestRunDigestAndRender(t *testing.T) {
	digestAt(t)
	s, dir := replyStore(t)
	t.Setenv("WA_STATE_FILE", filepath.Join(t.TempDir(), "state.json"))
	var b bytes.Buffer
	if err := runDigest(context.Background(), &b, s, dir, nil, opts{}, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	wants(t, "digest", b.String(), "Digest, ", "1 conversation waits for you", "4 days  Dana ~ hiker (wrote last)", "NOT ANSWERING")
	if strings.Contains(b.String(), "DRAFTS") || strings.Contains(b.String(), "CAMPAIGNS") {
		t.Fatalf("empty sections must stay out:\n%s", b.String())
	}
	b.Reset()
	if err := runDigest(context.Background(), &b, s, dir, nil, opts{json: true}, time.Time{}, time.Time{}); err != nil || !strings.Contains(b.String(), `"waiting": 1`) {
		t.Fatalf("json digest = %q, %v", b.String(), err)
	}
	if err := runDigest(context.Background(), &b, s, dir, []string{"x"}, opts{}, time.Time{}, time.Time{}); err == nil {
		t.Fatal("a stray argument is a usage error")
	}

	for _, c := range []struct {
		mins int
		want string
	}{{20, "snapshot 20 min old"}, {13 * 60, "snapshot 13 h old: run wa refresh first"}} {
		var b bytes.Buffer
		renderDigest(&b, digestPage{Now: digestNow(), SnapshotAge: &c.mins, Since: digestNow(), Longest: []digestAsk{}})
		if !strings.Contains(b.String(), c.want) {
			t.Errorf("age %d min: %q", c.mins, strings.SplitN(b.String(), "\n", 2)[0])
		}
	}
	var g bytes.Buffer
	renderDigest(&g, digestPage{Now: digestNow(), Since: digestNow(), Waiting: 1, Longest: []digestAsk{{Name: "Survival", Kind: store.KindGroup, Why: []string{"mentioned you"}, Days: 3}}})
	wants(t, "group line", g.String(), "3 days  Survival (group) (mentioned you)")
}
