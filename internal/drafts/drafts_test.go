package drafts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUpdateKeepsEveryWriterAndThePrivacy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "state.json")
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Update(path, func(st *State) error {
				st.Add(Draft{ChatJID: "1@s.whatsapp.net", Text: "hi"}, now)
				return nil
			}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for _, d := range st.Drafts {
		seen[d.ID] = true
	}
	if len(st.Drafts) != 20 || len(seen) != 20 || st.NextID != 21 {
		t.Fatalf("%d drafts, %d distinct ids, next %d; want 20, 20, 21", len(st.Drafts), len(seen), st.NextID)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode %v, want 0600", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("state dir mode %v, want 0700", di.Mode().Perm())
	}
}

func TestUpdateWritesNothingWhenFnFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	now := time.Now()
	if _, err := Update(path, func(st *State) error { st.Add(Draft{Text: "a"}, now); return nil }); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	if _, err := Update(path, func(st *State) error { st.Add(Draft{Text: "b"}, now); return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	st, _ := Load(path)
	if len(st.Drafts) != 1 || st.Drafts[0].Text != "a" {
		t.Fatalf("drafts = %+v", st.Drafts)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".state-*"))
	if len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestLoadMissingAndNextIDRepair(t *testing.T) {
	dir := t.TempDir()
	st, err := Load(filepath.Join(dir, "none.json"))
	if err != nil || st.NextID != 1 || len(st.Drafts) != 0 {
		t.Fatalf("missing file = %+v, %v", st, err)
	}
	path := filepath.Join(dir, "state.json")
	os.WriteFile(path, []byte(`{"next_id": 2, "drafts": [{"id": 7, "status": "draft"}]}`), 0o600)
	if st, _ := Load(path); st.NextID != 8 {
		t.Fatalf("next id after #7 = %d, want 8", st.NextID)
	}
	os.WriteFile(path, []byte(`{"next_id": `), 0o600)
	if _, err := Load(path); err == nil {
		t.Fatal("a broken state file should be an error, not an empty state")
	}
}

func TestFindNextLatestList(t *testing.T) {
	now := time.Now()
	st := &State{NextID: 1}
	a := st.Add(Draft{ChatJID: "a", Text: "1"}, now)
	b := st.Add(Draft{ChatJID: "b", Text: "2"}, now)
	c := st.Add(Draft{ChatJID: "a", Text: "3"}, now)
	if d, _ := st.Find(b.ID); d.Text != "2" {
		t.Fatalf("Find(%d) = %+v", b.ID, d)
	}
	if _, err := st.Find(99); err == nil {
		t.Fatal("Find(99) should fail")
	}
	first, _ := st.Find(a.ID)
	first.Status = StatusOpened
	if d, ok := st.Next(); !ok || d.ID != b.ID {
		t.Fatalf("Next = %+v, want #%d (#%d is opened)", d, b.ID, a.ID)
	}
	last, _ := st.Find(c.ID)
	last.Status = StatusDropped
	if d, ok := st.Latest("a"); !ok || d.ID != a.ID {
		t.Fatalf("Latest(a) = %+v, want #%d (#%d is dropped)", d, a.ID, c.ID)
	}
	if n, all := len(st.List(false)), len(st.List(true)); n != 2 || all != 3 {
		t.Fatalf("List = %d open, %d all; want 2, 3", n, all)
	}
}

func TestHidden(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	at := func(h int) *time.Time { t := now.Add(time.Duration(h) * time.Hour); return &t }
	st := &State{Done: map[string]Done{
		"done":    {At: *at(-2)},
		"snoozed": {At: *at(-2), Until: at(24)},
		"woke":    {At: *at(-48), Until: at(-1)},
	}}
	for _, c := range []struct {
		jid  string
		last *time.Time
		want bool
	}{
		{"never", at(-1), false},
		{"done", at(-3), true},    // nothing new since the mark
		{"done", at(-1), false},   // they wrote again
		{"snoozed", at(-1), true}, // snooze not over, even with a new message
		{"woke", at(-30), false},  // snooze over
		{"done", nil, true},
	} {
		if got := st.Hidden(c.jid, c.last, now); got != c.want {
			t.Errorf("Hidden(%s, %v) = %v, want %v", c.jid, c.last, got, c.want)
		}
	}
}

func TestFill(t *testing.T) {
	for _, c := range []struct {
		tmpl, name, want string
		ok               bool
	}{
		{"Bună {first}! Vii în mai?", "Ana Pop", "Bună Ana! Vii în mai?", true},
		{"Dear {name},", "  Ana Pop ", "Dear Ana Pop,", true},
		{"Bună {first}!", "", "", false},
		{"No name needed", "", "No name needed", true},
	} {
		got, ok := Fill(c.tmpl, c.name)
		if got != c.want || ok != c.ok {
			t.Errorf("Fill(%q, %q) = %q, %v; want %q, %v", c.tmpl, c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestSameText(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Bună! Vii?", "  Bună!  Vii? \n", true},
		{"line one\nline two", "line one \nline  two", true},
		{"line one\nline two", "line one line two", false},
		{"Vii?", "Vii!", false},
	} {
		if got := SameText(c.a, c.b); got != c.want {
			t.Errorf("SameText(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestTemplateNames(t *testing.T) {
	st := &State{Templates: map[string]string{"walk": "a", "family": "b"}}
	if got := st.TemplateNames(); len(got) != 2 || got[0] != "family" || got[1] != "walk" {
		t.Fatalf("names = %v", got)
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("WA_STATE_FILE", "/x/state.json")
	if got := DefaultPath(); got != "/x/state.json" {
		t.Fatalf("with WA_STATE_FILE: %q", got)
	}
	t.Setenv("WA_STATE_FILE", "")
	if got := DefaultPath(); !strings.HasSuffix(got, "/Library/Application Support/whatsapp-local/state.json") {
		t.Fatalf("default: %q", got)
	}
}

func TestCampaignsLoadFromOldFilesAndRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	// A state file from before campaigns existed.
	os.WriteFile(path, []byte(`{"next_id": 3, "drafts": [{"id": 2, "chat_jid": "a", "text": "x", "status": "draft"}],
		"templates": {"walk": "Bună {first}!"}}`), 0o600)
	st, err := Load(path)
	if err != nil || len(st.Campaigns) != 0 || st.Drafts[0].Campaign != "" {
		t.Fatalf("old file = %+v, %v", st, err)
	}
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	if _, err := Update(path, func(st *State) error {
		st.Campaigns = map[string]Campaign{"walk": {Name: "walk", Text: "Bună {first}!", Created: now, People: []string{"b"}}}
		st.Add(Draft{ChatJID: "b", Text: "Bună B!", Campaign: "walk"}, now)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	c := st.Campaigns["walk"]
	if !c.Has("b") || c.Has("a") || !c.Created.Equal(now) || st.Drafts[1].Campaign != "walk" || st.Templates["walk"] == "" {
		t.Fatalf("after the round trip: %+v", st)
	}
}

func TestNextInAndCampaignOpens(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	at := func(h int) *time.Time { t := now.Add(time.Duration(h) * time.Hour); return &t }
	st := &State{NextID: 1}
	for _, d := range []Draft{
		{ChatJID: "a"},                     // #1 no campaign
		{ChatJID: "b", Campaign: "walk"},   // #2 opened 2h ago
		{ChatJID: "c", Campaign: "walk"},   // #3 waits
		{ChatJID: "d", Campaign: "family"}, // #4 waits
		{ChatJID: "e", Campaign: "walk"},   // #5 waits
		{ChatJID: "f", Campaign: "walk"},   // #6 sent, opened 30h ago
		{ChatJID: "g", Campaign: "family"}, // #7 opened 5h ago
	} {
		st.Add(d, now)
	}
	set := func(id int, s Status, opened *time.Time) {
		d, _ := st.Find(id)
		d.Status, d.Opened = s, opened
	}
	set(2, StatusOpened, at(-2))
	set(6, StatusSent, at(-30))
	set(7, StatusOpened, at(-5))
	set(1, StatusOpened, at(-1)) // not a campaign draft: never counted
	if d, ok := st.NextIn("walk"); !ok || d.ID != 3 {
		t.Fatalf("NextIn(walk) = %+v, want #3", d)
	}
	if d, ok := st.NextIn("family"); !ok || d.ID != 4 {
		t.Fatalf("NextIn(family) = %+v, want #4", d)
	}
	if _, ok := st.NextIn("none"); ok {
		t.Fatal("NextIn(none) should find nothing")
	}
	if _, ok := st.NextIn(""); ok {
		t.Fatal(`NextIn("") must not pick drafts outside campaigns`)
	}
	opens := st.CampaignOpens(now.Add(-24 * time.Hour))
	if len(opens) != 2 || !opens[0].Equal(*at(-5)) || !opens[1].Equal(*at(-2)) {
		t.Fatalf("opens in 24h = %v, want 5h and 2h ago, oldest first", opens)
	}
	if n := len(st.CampaignOpens(now.Add(-48 * time.Hour))); n != 3 {
		t.Fatalf("opens in 48h = %d, want 3", n)
	}
}
