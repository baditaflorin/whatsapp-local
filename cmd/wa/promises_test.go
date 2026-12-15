package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// psTestStore writes a made-up snapshot from these statements, after
// WhatsApp's tables the store reads, and opens it.
func psTestStore(t *testing.T, chats, contacts []string) *store.Store {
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
	run("ChatStorage.sqlite", append([]string{
		`CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZCONTACTJID TEXT, ZPARTNERNAME TEXT,
			ZLASTMESSAGEDATE REAL, ZARCHIVED INTEGER, ZGROUPINFO INTEGER)`,
		`CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZMEMBERJID TEXT,
			ZCONTACTNAME TEXT, ZFIRSTNAME TEXT, ZISADMIN INTEGER, ZISACTIVE INTEGER)`,
		`CREATE TABLE ZWAPROFILEPUSHNAME (Z_PK INTEGER PRIMARY KEY, ZJID TEXT, ZPUSHNAME TEXT)`,
		`CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZISFROMME INTEGER,
			ZMESSAGEDATE REAL, ZFROMJID TEXT, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZGROUPMEMBER INTEGER)`,
	}, chats...)...)
	run("ContactsV2.sqlite", append([]string{
		`CREATE TABLE ZWAADDRESSBOOKCONTACT (Z_PK INTEGER PRIMARY KEY, ZWHATSAPPID TEXT, ZFULLNAME TEXT, ZLID TEXT)`,
	}, contacts...)...)
	s, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// psWants fails unless out holds every part.
func psWants(t *testing.T, what, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Fatalf("%s: %q missing from\n%s", what, p, out)
		}
	}
}

// daysAgo is an Apple timestamp this many days before now.
func daysAgo(d float64) string {
	return strconv.FormatInt(time.Now().Add(-time.Duration(d*24)*time.Hour).Unix()-978307200, 10)
}

// promisesStore: to Ana you promised an offer and sent a file and a text
// after it, then promised details and only she wrote since; to Bogdan you
// promised a call; in the group you promised photos 100 days ago and wrote
// again 5 days ago.
func promisesStore(t *testing.T) *store.Store {
	return psTestStore(t, []string{
		`INSERT INTO ZWACHATSESSION VALUES
			(1, '40711111111@s.whatsapp.net', 'Ana Pop', ` + daysAgo(7) + `, 0, NULL),
			(2, '111@g.us', 'Survival Week 2027', ` + daysAgo(5) + `, 0, NULL),
			(3, '40722222222@s.whatsapp.net', 'Bogdan Ionescu', ` + daysAgo(3) + `, 0, NULL)`,
		`INSERT INTO ZWAMESSAGE VALUES
			(1, 1, 1, ` + daysAgo(10) + `, NULL, 'Îți trimit mâine oferta', 0, NULL),
			(2, 1, 1, ` + daysAgo(9) + `, NULL, NULL, 8, NULL),
			(3, 1, 1, ` + daysAgo(8) + `, NULL, 'Revin cu detalii', 0, NULL),
			(4, 1, 0, ` + daysAgo(7) + `, '40711111111@s.whatsapp.net', 'Ok', 0, NULL),
			(5, 2, 1, ` + daysAgo(100) + `, NULL, 'I''ll send the photos', 0, NULL),
			(6, 2, 1, ` + daysAgo(5) + `, NULL, 'Trimite-mi adresa', 0, NULL),
			(7, 3, 1, ` + daysAgo(3) + `, NULL, 'Te sun diseară', 0, NULL)`,
	}, []string{
		`INSERT INTO ZWAADDRESSBOOKCONTACT VALUES (1, '40711111111@s.whatsapp.net', 'Ana Pop', NULL),
			(2, '40722222222@s.whatsapp.net', 'Bogdan Ionescu', NULL)`,
	})
}

func TestPromisesCommand(t *testing.T) {
	s := promisesStore(t)
	ctx := context.Background()
	do := func(o opts, pos ...string) (string, error) {
		t.Helper()
		since, err := parseWhen(o.since)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		err = runPromises(ctx, &b, s, "", pos, o, since, time.Time{})
		return b.String(), err
	}
	must := func(o opts, pos ...string) string {
		t.Helper()
		out, err := do(o, pos...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// The default is the last 60 days, open promises only, newest first.
	out := must(opts{})
	psWants(t, "promises", out, "3 promises since ", ": 2 open, 1 followed up (--all shows them)",
		"Bogdan Ionescu", "Te sun diseară", "OPEN, 1 from them since", "Revin cu detalii")
	if strings.Contains(out, "Îți trimit") || strings.Contains(out, "photos") || strings.Index(out, "Te sun") > strings.Index(out, "Revin") {
		t.Fatalf("promises:\n%s", out)
	}
	psWants(t, "--all", must(opts{all: true}), "FOLLOWED UP: file, text", "Îți trimit mâine oferta")
	psWants(t, "--since", must(opts{all: true, since: "200d"}), "4 promises", "I'll send the photos", "FOLLOWED UP: text")
	psWants(t, "--limit", must(opts{limit: 1}), "; newest 1 shown", "Te sun")
	if out := must(opts{chat: "Bogdan", all: true}); !strings.Contains(out, "1 promise since") || strings.Contains(out, "Revin") {
		t.Fatalf("--chat Bogdan:\n%s", out)
	}

	var ps []map[string]any
	if err := json.Unmarshal([]byte(must(opts{json: true, all: true})), &ps); err != nil {
		t.Fatal(err)
	}
	if len(ps) != 3 || ps[0]["state"] != "open" || ps[0]["phrase"] != "te sun" || ps[2]["state"] != "followed_up" {
		t.Fatalf("json = %v", ps)
	}
	if after := ps[2]["after"].(map[string]any); after["yours"] != 2.0 || after["theirs"] != 1.0 ||
		strings.Join([]string{after["kinds"].([]any)[0].(string), after["kinds"].([]any)[1].(string)}, ",") != "file,text" {
		t.Fatalf("after = %v", after)
	}
	if out := must(opts{json: true, chat: "Survival"}); strings.TrimSpace(out) != "[]" {
		t.Fatalf("no promise is an empty list, not null: %q", out)
	}
	if _, err := do(opts{}, "Ana"); !errors.Is(err, errUsage) {
		t.Fatalf("a chat without --chat: %v", err)
	}
}

func TestPromiseState(t *testing.T) {
	for _, c := range []struct {
		p    store.Promise
		want string
	}{
		{store.Promise{State: store.PromiseOpen}, "OPEN"},
		{store.Promise{State: store.PromiseOpen, After: store.PromiseAfter{Theirs: 2}}, "OPEN, 2 from them since"},
		{store.Promise{State: store.PromiseFollowedUp, After: store.PromiseAfter{Yours: 2, Kinds: []string{"file", "link"}}}, "FOLLOWED UP: file, link"},
	} {
		if got := promiseState(c.p); got != c.want {
			t.Errorf("promiseState = %q, want %q", got, c.want)
		}
	}
	since := time.Date(2026, 10, 14, 0, 0, 0, 0, time.Local)
	for _, c := range []struct {
		found, open, total, shown int
		all                       bool
		want                      string
	}{
		{1, 1, 1, 1, false, "1 promise since 2026-10-14: 1 open, 0 followed up"},
		{5, 2, 2, 2, false, "5 promises since 2026-10-14: 2 open, 3 followed up (--all shows them)"},
		{5, 2, 5, 3, true, "5 promises since 2026-10-14: 2 open, 3 followed up; newest 3 shown"},
	} {
		if got := promisesHead(c.found, c.open, c.total, c.shown, since, c.all); got != c.want {
			t.Errorf("promisesHead = %q, want %q", got, c.want)
		}
	}
}
