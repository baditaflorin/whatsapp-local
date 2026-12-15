package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// nov is a time on a day of November 2026, as an Apple timestamp.
func nov(d, h int) string {
	t := time.Date(2026, 11, d, h, 0, 0, 0, time.UTC)
	return strconv.FormatInt(t.Unix()-978307200, 10)
}

// replyStore writes a made-up snapshot: a group, Ana Pop and Ana Popescu
// (one name inside the other), and Dana, known only by an @lid with no
// number. You answered Ana; you wrote Ana Popescu something; Dana wrote last.
func replyStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(file string, stmts ...string) {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for _, q := range stmts {
			if _, err := db.Exec(q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	}
	run("ChatStorage.sqlite",
		`CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZCONTACTJID TEXT, ZPARTNERNAME TEXT,
			ZLASTMESSAGEDATE REAL, ZARCHIVED INTEGER, ZGROUPINFO INTEGER, ZREMOVED INTEGER)`,
		`CREATE TABLE ZWAGROUPINFO (Z_PK INTEGER PRIMARY KEY, ZCREATIONDATE REAL)`,
		`CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZMEMBERJID TEXT,
			ZCONTACTNAME TEXT, ZFIRSTNAME TEXT, ZISADMIN INTEGER, ZISACTIVE INTEGER)`,
		`CREATE TABLE ZWAPROFILEPUSHNAME (Z_PK INTEGER PRIMARY KEY, ZJID TEXT, ZPUSHNAME TEXT)`,
		`CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZISFROMME INTEGER,
			ZMESSAGEDATE REAL, ZFROMJID TEXT, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZGROUPMEMBER INTEGER)`,
		`INSERT INTO ZWAGROUPINFO VALUES (1, `+nov(1, 12)+`)`,
		`INSERT INTO ZWACHATSESSION VALUES
			(1, '111@g.us', 'Survival Week 2027', `+nov(20, 12)+`, 0, 1, 0),
			(2, '40711111111@s.whatsapp.net', 'Ana Pop', `+nov(19, 12)+`, 0, NULL, 0),
			(3, '40712222222@s.whatsapp.net', 'Ana Popescu', `+nov(19, 12)+`, 0, NULL, 0),
			(4, '99999@lid', 'Dana ~ hiker', `+nov(20, 12)+`, 0, NULL, 0)`,
		`INSERT INTO ZWAGROUPMEMBER VALUES (1, 1, '40711111111@s.whatsapp.net', NULL, NULL, 0, 1)`,
		`INSERT INTO ZWAPROFILEPUSHNAME VALUES (1, '99999@lid', 'Dana ~ hiker')`,
		`INSERT INTO ZWAMESSAGE VALUES
			(1, 2, 0, `+nov(18, 12)+`, '40711111111@s.whatsapp.net', 'Vii în mai?', 0, NULL),
			(2, 2, 1, `+nov(19, 12)+`, NULL, ' Da,  sigur! ', 0, NULL),
			(3, 3, 1, `+nov(19, 12)+`, NULL, 'Altceva', 0, NULL),
			(4, 4, 0, `+nov(20, 12)+`, '99999@lid', 'Ce faci?', 0, NULL),
			(5, 1, 0, `+nov(20, 12)+`, '111@g.us', 'Cine vine?', 0, 1)`,
	)
	run("ContactsV2.sqlite",
		`CREATE TABLE ZWAADDRESSBOOKCONTACT (Z_PK INTEGER PRIMARY KEY, ZWHATSAPPID TEXT, ZFULLNAME TEXT, ZLID TEXT)`,
		`INSERT INTO ZWAADDRESSBOOKCONTACT VALUES (1, '40711111111@s.whatsapp.net', 'Ana Pop', NULL),
			(2, '40712222222@s.whatsapp.net', 'Ana Popescu', NULL)`,
	)
	run("LID.sqlite",
		`CREATE TABLE ZWAZACCOUNT (Z_PK INTEGER PRIMARY KEY, ZIDENTIFIER TEXT, ZPHONENUMBER TEXT, ZDISPLAYNAME TEXT, ZUSERNAME TEXT)`,
	)
	s, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func TestResolveTarget(t *testing.T) {
	s, _ := replyStore(t)
	ctx := context.Background()
	for _, c := range []struct {
		q, want string // want: jid|name|phone|kind, or "error: <part of it>"
	}{
		{"Ana Pop", "40711111111@s.whatsapp.net|Ana Pop|+40711111111|person"}, // not Ana Popescu
		{"popescu", "40712222222@s.whatsapp.net|Ana Popescu|+40712222222|person"},
		{"+40 711 111 111", "40711111111@s.whatsapp.net|Ana Pop|+40711111111|person"},
		{"0040711111111", "40711111111@s.whatsapp.net|Ana Pop|+40711111111|person"},
		{"Dana", "99999@lid|Dana ~ hiker||person"},
		{"Survival", "111@g.us|Survival Week 2027||group"},
		{"111@g.us", "111@g.us|Survival Week 2027||group"},
		{"Ana", "error: 3 people match"}, // Dana too: names match anywhere
		{"0711 111 111", "error: country code"},
		{"nobody", "error: no person or group"},
	} {
		tg, err := resolveTarget(ctx, s, c.q)
		got := strings.Join([]string{tg.JID, tg.Name, tg.Phone, string(tg.Kind)}, "|")
		if err != nil {
			got = "error: " + err.Error()
		}
		if !strings.HasPrefix(c.want, "error: ") && got != c.want || strings.HasPrefix(c.want, "error: ") && !strings.Contains(got, strings.TrimPrefix(c.want, "error: ")) {
			t.Errorf("resolveTarget(%q) = %q, want %q", c.q, got, c.want)
		}
	}
}

// do runs one reply command against the fixture and its own state file.
type cli struct {
	t     *testing.T
	s     *store.Store
	dir   string
	state string
}

func (c cli) do(cmd string, o opts, pos ...string) (string, error) {
	c.t.Helper()
	var b bytes.Buffer
	if o.since == "" {
		o.since = "2026-11-01"
	}
	err := runReply(context.Background(), &b, c.s, c.dir, cmd, pos, o, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	return b.String(), err
}

func (c cli) must(cmd string, o opts, pos ...string) string {
	c.t.Helper()
	out, err := c.do(cmd, o, pos...)
	if err != nil {
		c.t.Fatalf("wa %s %v: %v", cmd, pos, err)
	}
	return out
}

func wants(t *testing.T, what, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Fatalf("%s: %q missing from\n%s", what, p, out)
		}
	}
}

func TestDraftsEndToEnd(t *testing.T) {
	s, dir := replyStore(t)
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	c := cli{t, s, dir, state}

	c.must("template", opts{text: "Bună {first}! Vii în mai?"}, "add", "walk")
	wants(t, "template ls", c.must("template", opts{}, "ls"), "walk", "Bună {first}!")

	out := c.must("draft", opts{template: "walk"}, "add", "Ana Pop", "Dana", "+40 799 999 999")
	wants(t, "template drafts", out, "draft #1 for Ana Pop +40711111111: Bună Ana! Vii în mai?",
		"draft #2 for Dana ~ hiker: Bună Dana! Vii în mai?", "skipped +40799999999 (no name for the template)", "nothing is sent")

	out = c.must("draft", opts{text: "Da, sigur!"}, "add", "Ana Pop")
	wants(t, "reply draft", out, "draft #3 for Ana Pop")
	st, _ := drafts.Load(state)
	if d, _ := st.Find(3); !strings.Contains(d.ReplyTo, "Ana Pop: Vii în mai?") || d.ChatJID != "40711111111@s.whatsapp.net" {
		t.Fatalf("draft #3 = %+v", d)
	}
	c.must("draft", opts{text: "Salut"}, "add", "Popescu")

	if _, err := c.do("draft", opts{}, "add", "Ana Pop"); !errors.Is(err, errUsage) {
		t.Fatalf("draft add without text: %v", err)
	}
	if _, err := c.do("draft", opts{text: "x", template: "walk"}, "add", "Ana Pop"); !errors.Is(err, errUsage) {
		t.Fatalf("draft add with text and template: %v", err)
	}
	if _, err := c.do("draft", opts{template: "nope"}, "add", "Ana Pop"); err == nil {
		t.Fatal("unknown template should fail")
	}

	// #3 and #4 were made before the fixture's messages; #4 was opened.
	early := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	drafts.Update(state, func(st *drafts.State) error {
		d3, _ := st.Find(3)
		d3.Created = early
		d4, _ := st.Find(4)
		d4.Created, d4.Opened, d4.Status = early, &early, drafts.StatusOpened
		return nil
	})
	out = c.must("draft", opts{}, "sync")
	wants(t, "sync", out, "draft #3: sent", "draft #4: not sent as written", "2 draft(s) changed, 2 still waiting")

	out = c.must("draft", opts{}, "ls")
	wants(t, "ls", out, "#1", "#2")
	if strings.Contains(out, "#3") || strings.Contains(out, "#4") {
		t.Fatalf("ls shows handled drafts:\n%s", out)
	}
	wants(t, "ls --all", c.must("draft", opts{all: true}, "ls"), "#3", "sent", "#4", "replied")

	c.must("draft", opts{text: "Bună Ana!"}, "edit", "1")
	if _, err := c.do("draft", opts{text: "x"}, "edit", "3"); err == nil || !strings.Contains(err.Error(), "is sent") {
		t.Fatalf("editing a sent draft: %v", err)
	}
	wants(t, "show", c.must("draft", opts{}, "show", "#1"), "draft #1, draft, for Ana Pop", "---\nBună Ana!\n---")

	c.must("draft", opts{}, "drop", "2")
	if out := c.must("draft", opts{}, "ls"); strings.Contains(out, "#2") {
		t.Fatalf("dropped draft still listed:\n%s", out)
	}
	if _, err := c.do("draft", opts{}, "drop", "2", "99"); err == nil {
		t.Fatal("dropping a missing draft should fail")
	}

	link := "whatsapp://send?phone=40711111111&text=Bun%C4%83%20Ana%21"
	if out := c.must("draft", opts{print: true}, "open", "1"); strings.TrimSpace(out) != link {
		t.Fatalf("open --print = %q, want %q", out, link)
	}
	if out := c.must("draft", opts{print: true, next: true}, "open"); strings.TrimSpace(out) != link {
		t.Fatalf("open --next --print = %q", out)
	}
	if st, _ := drafts.Load(state); st.Drafts[0].Status != drafts.StatusDraft {
		t.Fatalf("--print must not mark the draft opened: %+v", st.Drafts[0])
	}
	c.must("draft", opts{text: "Bine, tu?"}, "add", "Dana")
	if _, err := c.do("draft", opts{print: true}, "open", "5"); err == nil || !strings.Contains(err.Error(), "no link opens") {
		t.Fatalf("a draft for an @lid without a number has no link: %v", err)
	}
	if _, err := c.do("draft", opts{print: true}, "open", "3"); err == nil {
		t.Fatal("opening a sent draft should fail")
	}

	// Dana wrote last; Ana and Ana Popescu were answered.
	out = c.must("inbox", opts{})
	wants(t, "inbox", out, "1 conversation waits for you", "wrote last", "Dana ~ hiker", "#5 draft", "Ce faci?")
	if strings.Contains(out, "Ana") {
		t.Fatalf("inbox shows answered chats:\n%s", out)
	}
	wants(t, "done", c.must("done", opts{}, "Dana"), "out of the inbox until they write again")
	wants(t, "inbox after done", c.must("inbox", opts{}), "0 conversations", "1 more marked done")
	wants(t, "inbox --all", c.must("inbox", opts{all: true}), "Dana ~ hiker")
	c.must("done", opts{undo: true}, "Dana")
	wants(t, "inbox after undo", c.must("inbox", opts{}), "1 conversation waits")
	wants(t, "snooze", c.must("done", opts{snooze: "3d"}, "Dana"), "out of the inbox until")
	if st, _ := drafts.Load(state); st.Done["99999@lid"].Until == nil {
		t.Fatalf("snooze not stored: %+v", st.Done)
	}

	out = c.must("thread", opts{}, "Ana Pop")
	wants(t, "thread", out, "Ana Pop +40711111111 (person)", "Ana Pop: Vii în mai?", "you wrote last")
	out = c.must("thread", opts{}, "Dana")
	wants(t, "thread Dana", out, "Dana ~ hiker: Ce faci?", "you have not written", "draft #5 (draft): Bine, tu?")

	c.must("template", opts{}, "rm", "walk")
	if _, err := c.do("template", opts{}, "rm", "walk"); err == nil {
		t.Fatal("removing a missing template should fail")
	}
}

func TestSyncStatus(t *testing.T) {
	at := func(d int) *time.Time { t := time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC); return &t }
	mine := func(d int, text string) store.Message { return store.Message{FromMe: true, Time: at(d), Text: text} }
	theirs := func(d int, text string) store.Message { return store.Message{Time: at(d), Text: text} }
	draft := drafts.Draft{Text: "Da, sigur!", Created: *at(10)}
	opened := draft
	opened.Opened = at(12)
	for _, c := range []struct {
		name string
		d    drafts.Draft
		ms   []store.Message
		want string
	}{
		{"nothing", draft, nil, ""},
		{"sent", draft, []store.Message{theirs(11, "Da, sigur!"), mine(13, "Da,  sigur! ")}, "sent 13"},
		{"the first of two sends", draft, []store.Message{mine(14, "Da, sigur!"), mine(13, "Da, sigur!")}, "sent 13"},
		{"said before the draft", draft, []store.Message{mine(9, "Da, sigur!")}, ""},
		{"other words, not opened", draft, []store.Message{mine(13, "ok")}, ""},
		{"other words after opening", opened, []store.Message{mine(11, "before"), mine(14, "ok"), mine(13, "ok too")}, "replied 13"},
		{"sent wins over replied", opened, []store.Message{mine(13, "ok"), mine(14, "Da, sigur!")}, "sent 14"},
		{"their message is not yours", opened, []store.Message{theirs(13, "ok")}, ""},
	} {
		status, when := syncStatus(c.d, c.ms)
		got := string(status)
		if when != nil {
			got += " " + strconv.Itoa(when.Day())
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestParseSnooze(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		in   string
		want time.Time
	}{
		{"3d", now.AddDate(0, 0, 3)},
		{"12h", now.Add(12 * time.Hour)},
		{"2026-12-20", time.Date(2026, 12, 20, 0, 0, 0, 0, time.Local)},
	} {
		got, err := parseSnooze(c.in, now)
		if err != nil || !got.Equal(c.want) {
			t.Errorf("parseSnooze(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}
	for _, bad := range []string{"", "0d", "-2d", "soon", "-1h"} {
		if _, err := parseSnooze(bad, now); !errors.Is(err, errUsage) {
			t.Errorf("parseSnooze(%q) should be a usage error, got %v", bad, err)
		}
	}
}

func TestReadTextAndDraftID(t *testing.T) {
	old := stdin
	defer func() { stdin = old }()
	stdin = strings.NewReader("Bună!\nVii?\n\n")
	if got, err := readText("-"); err != nil || got != "Bună!\nVii?" {
		t.Fatalf("readText(-) = %q, %v", got, err)
	}
	if got, _ := readText("as typed "); got != "as typed " {
		t.Fatalf("readText = %q", got)
	}
	for in, want := range map[string]int{"7": 7, "#12": 12} {
		if got, err := draftID([]string{in}); err != nil || got != want {
			t.Errorf("draftID(%q) = %d, %v", in, got, err)
		}
	}
	for _, bad := range [][]string{nil, {"0"}, {"x"}, {"1", "2"}} {
		if _, err := draftID(bad); !errors.Is(err, errUsage) {
			t.Errorf("draftID(%v) should be a usage error", bad)
		}
	}
}
