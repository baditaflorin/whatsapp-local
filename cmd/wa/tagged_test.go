package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// outreachStore writes a made-up snapshot for tags and campaigns. The
// address book tags Ana, Bogdan, Hana and Ion "Retreat 2025", Eva "Retreat
// 2024" and Filip "retreat 2025 staff"; Cora has no tag. Ana wrote last to
// you, you wrote last to Bogdan and Filip, Gina (no name anywhere) wrote to
// you. Walk 2027 holds Ana, Bogdan, Cora, Hana, Ion and Lia (an @lid with
// no number); Dan left it. Eva shares nothing with you.
func outreachStore(t *testing.T) *store.Store {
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
		`CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZMEMBERJID TEXT,
			ZCONTACTNAME TEXT, ZFIRSTNAME TEXT, ZISADMIN INTEGER, ZISACTIVE INTEGER)`,
		`CREATE TABLE ZWAPROFILEPUSHNAME (Z_PK INTEGER PRIMARY KEY, ZJID TEXT, ZPUSHNAME TEXT)`,
		`CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZISFROMME INTEGER,
			ZMESSAGEDATE REAL, ZFROMJID TEXT, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZGROUPMEMBER INTEGER)`,
		`INSERT INTO ZWACHATSESSION VALUES
			(1, '111@g.us', 'Walk 2027', `+nov(20, 12)+`, 0, NULL, 0),
			(2, '40711111111@s.whatsapp.net', NULL, `+nov(18, 12)+`, 0, NULL, 0),
			(3, '40712222222@s.whatsapp.net', NULL, `+nov(19, 12)+`, 0, NULL, 0),
			(4, '40715555555@s.whatsapp.net', NULL, `+nov(10, 12)+`, 0, NULL, 0),
			(5, '40716666666@s.whatsapp.net', NULL, `+nov(12, 12)+`, 0, NULL, 0)`,
		`INSERT INTO ZWAGROUPMEMBER VALUES
			(1, 1, '40711111111@s.whatsapp.net', NULL, NULL, 0, 1),
			(2, 1, '40712222222@s.whatsapp.net', NULL, NULL, 0, 1),
			(3, 1, '40713333333@s.whatsapp.net', NULL, NULL, 0, 1),
			(4, 1, '40714444444@s.whatsapp.net', NULL, NULL, 0, 0),
			(5, 1, '88888@lid', NULL, NULL, 0, 1),
			(6, 1, '40717777777@s.whatsapp.net', NULL, NULL, 0, 1),
			(7, 1, '40718888888@s.whatsapp.net', NULL, NULL, 0, 1)`,
		`INSERT INTO ZWAPROFILEPUSHNAME VALUES (1, '88888@lid', 'Lia')`,
		`INSERT INTO ZWAMESSAGE VALUES
			(1, 2, 1, `+nov(17, 12)+`, NULL, 'Salut', 0, NULL),
			(2, 2, 0, `+nov(18, 12)+`, '40711111111@s.whatsapp.net', 'Vin', 0, NULL),
			(3, 3, 1, `+nov(19, 12)+`, NULL, 'Hei', 0, NULL),
			(4, 4, 1, `+nov(10, 12)+`, NULL, 'Ce faci?', 0, NULL),
			(5, 5, 0, `+nov(12, 12)+`, '40716666666@s.whatsapp.net', 'Buna', 0, NULL),
			(6, 1, 0, `+nov(20, 12)+`, '111@g.us', 'Cine vine?', 0, 1)`,
	)
	run("ContactsV2.sqlite",
		`CREATE TABLE ZWAADDRESSBOOKCONTACT (Z_PK INTEGER PRIMARY KEY, ZWHATSAPPID TEXT, ZFULLNAME TEXT, ZLID TEXT)`,
		`INSERT INTO ZWAADDRESSBOOKCONTACT VALUES
			(1, '40711111111@s.whatsapp.net', 'Ana Pop Retreat 2025', NULL),
			(2, '40712222222@s.whatsapp.net', 'Bogdan Retreat 2025', NULL),
			(3, '40713333333@s.whatsapp.net', 'Cora Ionescu', NULL),
			(4, '40719999999@s.whatsapp.net', 'Eva Retreat 2024', NULL),
			(5, '40715555555@s.whatsapp.net', 'Filip retreat 2025 staff', NULL),
			(6, '40717777777@s.whatsapp.net', 'Hana Retreat 2025', NULL),
			(7, '40718888888@s.whatsapp.net', 'Ion Retreat 2025', NULL)`,
	)
	run("LID.sqlite",
		`CREATE TABLE ZWAZACCOUNT (Z_PK INTEGER PRIMARY KEY, ZIDENTIFIER TEXT, ZPHONENUMBER TEXT, ZDISPLAYNAME TEXT, ZUSERNAME TEXT)`,
	)
	t.Setenv("WA_SNAPSHOT_DIR", dir) // for the tests that go through run
	s, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// outreachRun runs a registered command (tagged, campaign) the way run does.
func outreachRun(s *store.Store, name string, o opts, pos ...string) (string, error) {
	var b bytes.Buffer
	err := commands[name].run(context.Background(), &b, s, "", pos, o, time.Time{}, time.Time{})
	return b.String(), err
}

func TestTagged(t *testing.T) {
	s := outreachStore(t)
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	later := time.Now().AddDate(0, 0, 5)
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		st.Done = map[string]drafts.Done{
			"40711111111@s.whatsapp.net": {At: time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)},                // after her message
			"40712222222@s.whatsapp.net": {At: time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC), Until: &later}, // snoozed
		}
		st.Add(drafts.Draft{ChatJID: "40715555555@s.whatsapp.net", Text: "x"}, time.Now())
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	out, err := outreachRun(s, "tagged", opts{json: true}, "retreat")
	if err != nil {
		t.Fatal(err)
	}
	var rows []taggedRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		dr := ""
		if r.Draft != nil {
			dr = r.Draft.Text
		}
		got = append(got, strings.Join([]string{strings.Fields(r.Name)[0], r.WroteLast, itoa(r.Groups), strings.Fields(r.Mark + " -")[0], dr}, " "))
	}
	// They who wrote last first; then you, newest first; then never, by shared groups.
	want := []string{
		"Ana them 1 done ",
		"Bogdan you 1 snoozed ",
		"Filip you 0 - x",
		"Hana never 1 - ",
		"Ion never 1 - ",
		"Eva never 0 - ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("tagged =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if rows[0].JID != "40711111111@s.whatsapp.net" || rows[0].Phone != "+40711111111" || rows[0].Last == nil || rows[0].Last.Day() != 18 {
		t.Fatalf("Ana = %+v", rows[0])
	}

	out, err = outreachRun(s, "tagged", opts{not: "STAFF|2024", limit: 2}, "retreat")
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "tagged --not --limit", out,
		`4 people with a contact name matching "retreat" and not "STAFF|2024": 1 wrote last, 1 answered by you, 2 never written to; first 2 shown`,
		"Ana Pop Retreat 2025", "Bogdan Retreat 2025", "snoozed to ")
	if strings.Contains(out, "Hana") || strings.Contains(out, "Filip") {
		t.Fatalf("--limit 2 or --not let someone through:\n%s", out)
	}
	if out, _ := outreachRun(s, "tagged", opts{}, "nobody"); !strings.Contains(out, "0 people with a contact name") {
		t.Fatalf("no match: %q", out)
	}
	for _, bad := range []struct {
		o   opts
		pos []string
	}{{opts{}, nil}, {opts{}, []string{"a", "b"}}, {opts{}, []string{"("}}, {opts{not: "["}, []string{"a"}}} {
		if _, err := outreachRun(s, "tagged", bad.o, bad.pos...); !errors.Is(err, errUsage) {
			t.Errorf("tagged %v %+v: %v, want a usage error", bad.pos, bad.o, err)
		}
	}
}
