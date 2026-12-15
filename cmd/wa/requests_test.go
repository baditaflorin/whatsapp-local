package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// requestsStore writes a made-up snapshot dated back from now. You (number
// 40700000000, @lid 11111) are in TEDx Global, Book Club and Hike Club. In
// TEDx Global, asking to join (an event of type 38 about an inactive
// member), newest last:
//
//	Eli, 8 days ago: you wrote 7 days ago, no answer
//	Sam, 7.5 days ago: you wrote 7 days ago, he answered with a word
//	Radu, 6 days ago: you wrote 5 days ago, he answered with a link
//	Vlad, 5 days ago, and joined by link 4.5 days ago
//	Zed, 4 days ago, marked done 3 days ago
//	Pia, 4 days ago, marked done 3 days ago, then wrote to you yesterday
//	Ioana, 3 days ago, nothing yet (and in Book Club 1.5 days ago)
//	Nico, 2.1 days ago, a draft waits; Maria, 2 days ago, a draft was opened
//	Anon, yesterday, known only by an @lid
func requestsStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	now := time.Now()
	back := func(days float64) string {
		return strconv.FormatInt(now.Add(-time.Duration(days*float64(24*time.Hour))).Unix()-978307200, 10)
	}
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
	notice := func(id, chat int, g string, member int, days float64, typ int) string {
		return fmt.Sprintf("(%d, %d, 0, %s, '%s', NULL, 6, %d, %d)", id, chat, back(days), g, member, typ)
	}
	run("ChatStorage.sqlite",
		`CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZCONTACTJID TEXT, ZPARTNERNAME TEXT,
			ZLASTMESSAGEDATE REAL, ZARCHIVED INTEGER, ZGROUPINFO INTEGER, ZREMOVED INTEGER)`,
		`CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZMEMBERJID TEXT,
			ZCONTACTNAME TEXT, ZFIRSTNAME TEXT, ZISADMIN INTEGER, ZISACTIVE INTEGER)`,
		`CREATE TABLE ZWAPROFILEPUSHNAME (Z_PK INTEGER PRIMARY KEY, ZJID TEXT, ZPUSHNAME TEXT)`,
		`CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZISFROMME INTEGER,
			ZMESSAGEDATE REAL, ZFROMJID TEXT, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZGROUPMEMBER INTEGER, ZGROUPEVENTTYPE INTEGER)`,
		`INSERT INTO ZWACHATSESSION VALUES
			(1, '111@g.us', 'TEDx Global', `+back(1)+`, 0, NULL, 0),
			(2, '222@g.us', 'Book Club', `+back(1.5)+`, 0, NULL, 0),
			(3, '333@g.us', 'Hike Club', `+back(30)+`, 0, NULL, 0),
			(4, '40731000002@s.whatsapp.net', NULL, `+back(4)+`, 0, NULL, 0),
			(5, '40731000003@s.whatsapp.net', NULL, `+back(7)+`, 0, NULL, 0),
			(6, '40731000009@s.whatsapp.net', NULL, `+back(1)+`, 0, NULL, 0),
			(7, '40731000010@s.whatsapp.net', NULL, `+back(6.5)+`, 0, NULL, 0)`,
		`INSERT INTO ZWAGROUPMEMBER VALUES
			(1, 1, '11111@lid', NULL, NULL, 1, 1), (2, 2, '11111@lid', NULL, NULL, 0, 1), (3, 3, '11111@lid', NULL, NULL, 0, 1),
			(11, 1, '31001@lid', NULL, NULL, 0, 0), (12, 1, '31002@lid', NULL, NULL, 0, 0), (13, 1, '31003@lid', NULL, NULL, 0, 0),
			(14, 1, '31004@lid', NULL, NULL, 0, 0), (15, 1, '31005@lid', NULL, NULL, 0, 0), (16, 1, '31006@lid', NULL, NULL, 0, 1),
			(17, 1, '31007@lid', NULL, NULL, 0, 0), (18, 1, '31008@lid', NULL, NULL, 0, 0), (19, 1, '31009@lid', NULL, NULL, 0, 0),
			(20, 1, '31010@lid', NULL, NULL, 0, 0), (21, 2, '31001@lid', NULL, NULL, 0, 0)`,
		`INSERT INTO ZWAPROFILEPUSHNAME VALUES (1, '31001@lid', 'Ioana Req'), (2, '31002@lid', 'Radu Req'), (3, '31003@lid', 'Eli Req'),
			(4, '31004@lid', 'Maria Req'), (5, '31005@lid', 'Nico Req'), (6, '31006@lid', 'Vlad Req'), (7, '31007@lid', 'Anon Seven'),
			(8, '31008@lid', 'Zed Req'), (9, '31009@lid', 'Pia Req'), (10, '31010@lid', 'Sam Req')`,
		`INSERT INTO ZWAMESSAGE VALUES `+strings.Join([]string{
			notice(1, 1, "111@g.us", 11, 3, 38), notice(2, 2, "222@g.us", 21, 1.5, 38), notice(3, 1, "111@g.us", 12, 6, 38),
			notice(4, 1, "111@g.us", 13, 8, 38), notice(5, 1, "111@g.us", 14, 2, 38), notice(6, 1, "111@g.us", 15, 2.1, 38),
			notice(7, 1, "111@g.us", 16, 5, 38), notice(8, 1, "111@g.us", 16, 4.5, 15), notice(9, 1, "111@g.us", 17, 1, 38),
			notice(10, 1, "111@g.us", 18, 4, 38), notice(11, 1, "111@g.us", 19, 4, 38), notice(12, 1, "111@g.us", 20, 7.5, 38),
		}, ", ")+`,
			(20, 4, 1, `+back(5)+`, NULL, 'Salut, trimite un link', 0, NULL, NULL),
			(21, 4, 0, `+back(4)+`, '40731000002@s.whatsapp.net', 'https://example.org/radu', 0, NULL, NULL),
			(22, 5, 1, `+back(7)+`, NULL, 'Salut, trimite un link', 0, NULL, NULL),
			(23, 6, 0, `+back(1)+`, '40731000009@s.whatsapp.net', 'Hei, sunt Pia', 0, NULL, NULL),
			(24, 7, 1, `+back(7)+`, NULL, 'Salut, trimite un link', 0, NULL, NULL),
			(25, 7, 0, `+back(6.5)+`, '40731000010@s.whatsapp.net', 'ok', 0, NULL, NULL),
			(30, 1, 1, `+back(20)+`, NULL, 'Bun venit', 0, NULL, NULL),
			(31, 2, 1, `+back(20)+`, NULL, 'Bun venit', 0, NULL, NULL),
			(32, 3, 1, `+back(30)+`, NULL, 'Bun venit', 0, NULL, NULL)`,
	)
	run("ContactsV2.sqlite", `CREATE TABLE ZWAADDRESSBOOKCONTACT (Z_PK INTEGER PRIMARY KEY, ZWHATSAPPID TEXT, ZFULLNAME TEXT, ZLID TEXT)`)
	var lids []string
	for i, n := range []int{1, 2, 3, 4, 5, 6, 8, 9, 10} { // Anon (31007) has no number
		lids = append(lids, fmt.Sprintf("(%d, '%d@lid', '407310000%02d', NULL, NULL)", i+2, 31000+n, n))
	}
	run("LID.sqlite",
		`CREATE TABLE ZWAZACCOUNT (Z_PK INTEGER PRIMARY KEY, ZIDENTIFIER TEXT, ZPHONENUMBER TEXT, ZDISPLAYNAME TEXT, ZUSERNAME TEXT)`,
		`INSERT INTO ZWAZACCOUNT VALUES (1, '11111@lid', '40700000000', NULL, NULL), `+strings.Join(lids, ", "))
	t.Setenv("WA_SNAPSHOT_DIR", dir) // for the tests that go through run
	s, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if s.Me() != "40700000000@s.whatsapp.net" {
		t.Fatalf("the fixture should know who you are, got %q", s.Me())
	}
	return s
}

// requestsState gives the fixture its state file: a draft waits for Nico, one
// was opened for Maria, Zed and Pia are marked done three days ago.
func requestsState(t *testing.T) string {
	t.Helper()
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	now := time.Now()
	three := now.Add(-72 * time.Hour)
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		st.Add(drafts.Draft{ChatJID: "40731000005@s.whatsapp.net", Chat: "Nico Req", Phone: "+40731000005", Text: "Salut Nico", Status: drafts.StatusDraft}, now)
		m := st.Add(drafts.Draft{ChatJID: "40731000004@s.whatsapp.net", Chat: "Maria Req", Phone: "+40731000004", Text: "Salut Maria", Status: drafts.StatusDraft}, now)
		d, _ := st.Find(m.ID)
		d.Status, d.Opened = drafts.StatusOpened, &now
		st.Done = map[string]drafts.Done{
			"40731000008@s.whatsapp.net": {At: three},
			"40731000009@s.whatsapp.net": {At: three},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return state
}

func requestsRun(t *testing.T, s *store.Store, o opts, pos ...string) (string, error) {
	t.Helper()
	var b bytes.Buffer
	err := commands["requests"].run(context.Background(), &b, s, "", pos, o, time.Now().AddDate(0, 0, -30), time.Time{})
	return b.String(), err
}

type requestsJSON struct {
	Total    int            `json:"total"`
	Hidden   int            `json:"hidden"`
	Counts   map[string]int `json:"counts"`
	Requests []requestRow   `json:"requests"`
}

func requestList(t *testing.T, s *store.Store, o opts, pos ...string) requestsJSON {
	t.Helper()
	o.json = true
	out, err := requestsRun(t, s, o, pos...)
	if err != nil {
		t.Fatal(err)
	}
	var got requestsJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	return got
}

func requestOrder(rs []requestRow) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Name+":"+r.State)
	}
	return strings.Join(out, " ")
}

func TestRequestState(t *testing.T) {
	at := time.Now()
	for _, c := range []struct {
		d    *drafts.Draft
		ex   store.Exchange
		want string
	}{
		{nil, store.Exchange{}, stateNew},
		{&drafts.Draft{Status: drafts.StatusDraft}, store.Exchange{}, stateDrafted},
		{&drafts.Draft{Status: drafts.StatusOpened}, store.Exchange{}, stateOpened},
		{&drafts.Draft{Status: drafts.StatusSent}, store.Exchange{}, stateAsked},
		{&drafts.Draft{Status: drafts.StatusOpened}, store.Exchange{YouWrote: &at}, stateAsked},
		{nil, store.Exchange{YouWrote: &at}, stateAsked},
		{nil, store.Exchange{YouWrote: &at, TheyWrote: &at}, stateAnswered},
		{&drafts.Draft{Status: drafts.StatusSent}, store.Exchange{YouWrote: &at, TheyWrote: &at}, stateAnswered},
	} {
		if got := requestState(c.d, c.ex); got != c.want {
			t.Errorf("requestState(%+v, %+v) = %s, want %s", c.d, c.ex, got, c.want)
		}
	}
}

func TestRequestsCommand(t *testing.T) {
	s := requestsStore(t)
	requestsState(t)

	got := requestList(t, s, opts{})
	// Answered first (the one with a link first), then new, drafted, opened,
	// asked, each oldest request first. Zed is marked done, Pia is back
	// because she wrote after the mark, Vlad was let in.
	want := "Radu Req:answered Sam Req:answered Pia Req:new Ioana Req:new Ioana Req:new Anon Seven:new Nico Req:drafted Maria Req:opened Eli Req:asked"
	if o := requestOrder(got.Requests); o != want {
		t.Fatalf("requests =\n%s\nwant\n%s", o, want)
	}
	if got.Total != 9 || got.Hidden != 1 {
		t.Fatalf("total %d, hidden %d, want 9 and 1", got.Total, got.Hidden)
	}
	if c := got.Counts; c[stateAnswered] != 2 || c[stateNew] != 4 || c[stateDrafted] != 1 || c[stateOpened] != 1 || c[stateAsked] != 1 {
		t.Fatalf("counts = %v", c)
	}
	radu, eli := got.Requests[0], got.Requests[8]
	if strings.Join(radu.Links, " ") != "https://example.org/radu" || radu.Phone != "+40731000002" || radu.Group != "TEDx Global" {
		t.Fatalf("Radu = %+v", radu)
	}
	if radu.DaysWaiting != 6 || eli.DaysWaiting != 7 {
		t.Fatalf("days: Radu %d (from his request), Eli %d (from your message), want 6 and 7", radu.DaysWaiting, eli.DaysWaiting)
	}
	if got.Requests[7].Draft != 2 || got.Requests[6].Draft != 1 || got.Requests[5].Phone != "" {
		t.Fatalf("drafts: Maria %d, Nico %d; Anon's phone %q", got.Requests[7].Draft, got.Requests[6].Draft, got.Requests[5].Phone)
	}

	// The same as text.
	out, err := requestsRun(t, s, opts{})
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "text", out, "9 requests waiting to be let in in 2 groups (since",
		"2 answered, 4 new, 1 drafted, 1 opened, 1 asked", "1 marked done left out (--all)",
		"answered, 1 link", "https://example.org/radu", "asked 7d ago, no answer", "drafted (draft #1)", "opened (draft #2)",
		"new, asked 3d ago", "wa campaign add NAME --requests GROUP --template T", "wa never lets anyone in")

	// --all brings Zed back, marked.
	all := requestList(t, s, opts{all: true})
	if all.Total != 10 || all.Hidden != 0 {
		t.Fatalf("--all: total %d, hidden %d", all.Total, all.Hidden)
	}
	n := 0
	for _, r := range all.Requests {
		if r.Done {
			n++
			if r.Name != "Zed Req" {
				t.Fatalf("done: %s", r.Name)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d rows marked done, want 1", n)
	}

	// One group: its name goes into the hint.
	book := requestList(t, s, opts{}, "Book Club")
	if o := requestOrder(book.Requests); o != "Ioana Req:new" {
		t.Fatalf("Book Club = %s", o)
	}
	out, _ = requestsRun(t, s, opts{}, "Book Club")
	wants(t, "one group", out, "1 request waiting to be let in in Book Club", `--requests "Book Club"`)

	// A shorter window leaves out the older ones; a group nobody asked to
	// join says so.
	var b bytes.Buffer
	if err := commands["requests"].run(context.Background(), &b, s, "", nil, opts{since: "5d"}, time.Now().AddDate(0, 0, -5), time.Time{}); err != nil {
		t.Fatal(err)
	}
	wants(t, "since 5d", b.String(), "6 requests waiting", "1 marked done")
	if strings.Contains(b.String(), "Eli Req") || strings.Contains(b.String(), "Radu Req") {
		t.Fatalf("since 5d lists older requests:\n%s", b.String())
	}
	out, err = requestsRun(t, s, opts{}, "Hike Club")
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "nobody", out, "nobody is waiting to be let in", "Pending requests")
	if _, err := requestsRun(t, s, opts{}, "Hike Club", "x"); !errors.Is(err, errUsage) {
		t.Fatalf("two arguments: %v", err)
	}
}

func TestCampaignRequests(t *testing.T) {
	s := requestsStore(t)
	state := requestsState(t)
	text := "Hi {first}, I'm Florin from TEDx Global. Please send a link to your work."
	add := func(o opts, pos ...string) string {
		t.Helper()
		out, err := outreachRun(s, "campaign", o, append([]string{"add"}, pos...)...)
		if err != nil {
			t.Fatalf("campaign add %v %+v: %v", pos, o, err)
		}
		return out
	}

	// Only the new ones get a draft: Pia, Ioana and Anon. None of them is
	// somebody you wrote to or share a group with, and Anon has no number;
	// they wrote first, so that is no reason to leave them out. Not drafted:
	// Eli, Sam and Radu (you wrote), Nico and Maria (a draft waits), Zed
	// (done).
	out := add(opts{text: text, requests: "TEDx Global"}, "tedx")
	wants(t, "requests", out, "campaign tedx: 3 new draft(s), 3 people in it now",
		"Hi Pia, I'm Florin from TEDx Global.",
		"skipped 3: you wrote to them or they wrote back already", "skipped 2: a draft for them waits already", "skipped 1: marked done")
	if got := strings.Join(campaignDrafts(t, state, "tedx"), "|"); got !=
		"Pia:Hi Pia, I'm Florin from TEDx Global. Please send a link to your work.|Ioana:Hi Ioana, I'm Florin from TEDx Global. Please send a link to your work.|Anon:Hi Anon, I'm Florin from TEDx Global. Please send a link to your work." {
		t.Fatalf("tedx drafts = %s", got)
	}
	st, err := drafts.Load(state)
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := st.Latest("31007@lid"); !ok || d.Phone != "" || d.Campaign != "tedx" {
		t.Fatalf("Anon's draft = %+v (no number: it goes to the clipboard)", d)
	}

	// The drafts show in wa requests now, and a second run drafts nobody.
	got := requestList(t, s, opts{})
	if c := got.Counts; c[stateDrafted] != 5 || c[stateNew] != 0 {
		t.Fatalf("counts after the campaign = %v (Ioana's Book Club request has her draft too, so she is drafted there as well)", c)
	}
	out = add(opts{requests: "TEDx Global"}, "tedx")
	wants(t, "re-run", out, "campaign tedx: 0 new draft(s), 3 people in it now", "skipped 3: already in this campaign")
	if strings.Contains(out, "nothing is sent") {
		t.Fatalf("no new drafts, no next step:\n%s", out)
	}
	// Ioana has her draft from the round above, wherever she asked.
	out = add(opts{text: text, requests: "Book Club"}, "book")
	wants(t, "book", out, "0 new draft(s)")
	if _, err := outreachRun(s, "campaign", opts{text: text, requests: "TEDx Global", group: "Book Club"}, "add", "x"); !errors.Is(err, errUsage) {
		t.Fatalf("--requests with --group: %v", err)
	}
	if _, err := outreachRun(s, "campaign", opts{text: text, requests: "Nobody Group"}, "add", "y"); err == nil {
		t.Fatal("a group that does not exist should be an error")
	}
	if _, err := outreachRun(s, "campaign", opts{text: text, requests: "Ana"}, "add", "z"); err == nil {
		t.Fatal("a person is not a group")
	}
}
