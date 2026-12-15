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

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// graphStore writes a made-up snapshot dated back from now: you (number
// 40700000000, @lid 11111) in five groups; Ana Pop by number in Hike Club
// and Book Club; Bogdan Ionescu by number in Hike Club and by @lid in Book
// Club; Dana only by @lid in Hike Club. Dana joined Hike Club by link two
// days ago and left it 40 days ago; Ana added Bogdan to Book Club yesterday
// and renamed Hike Club (an event type wa does not decode). You and Bogdan
// wrote each other, he last; Ana wrote you and you answered. As in WhatsApp,
// ordinary messages carry ZGROUPEVENTTYPE 2 too.
func graphStore(t *testing.T) *store.Store {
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
	run("ChatStorage.sqlite",
		`CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZCONTACTJID TEXT, ZPARTNERNAME TEXT,
			ZLASTMESSAGEDATE REAL, ZARCHIVED INTEGER, ZGROUPINFO INTEGER, ZREMOVED INTEGER)`,
		`CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZMEMBERJID TEXT,
			ZCONTACTNAME TEXT, ZFIRSTNAME TEXT, ZISADMIN INTEGER, ZISACTIVE INTEGER)`,
		`CREATE TABLE ZWAPROFILEPUSHNAME (Z_PK INTEGER PRIMARY KEY, ZJID TEXT, ZPUSHNAME TEXT)`,
		`CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZISFROMME INTEGER,
			ZMESSAGEDATE REAL, ZFROMJID TEXT, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZGROUPMEMBER INTEGER, ZGROUPEVENTTYPE INTEGER)`,
		`INSERT INTO ZWACHATSESSION VALUES
			(1, '111@g.us', 'Hike Club', `+back(2)+`, 0, NULL, 0),
			(2, '222@g.us', 'Book Club', `+back(1)+`, 0, NULL, 0),
			(3, '333@g.us', 'Choir', `+back(8)+`, 0, NULL, 0),
			(4, '444@g.us', 'Chess', `+back(8)+`, 0, NULL, 0),
			(5, '555@g.us', 'Garden', `+back(8)+`, 0, NULL, 0),
			(6, '40711111111@s.whatsapp.net', 'Ana Pop', `+back(2.9)+`, 0, NULL, 0),
			(7, '40722222222@s.whatsapp.net', 'Bogdan Ionescu', `+back(0.5)+`, 0, NULL, 0)`,
		`INSERT INTO ZWAGROUPMEMBER VALUES
			(1, 1, '11111@lid', NULL, NULL, 0, 1), (2, 2, '11111@lid', NULL, NULL, 0, 1), (3, 3, '11111@lid', NULL, NULL, 0, 1),
			(4, 4, '11111@lid', NULL, NULL, 0, 1), (5, 5, '11111@lid', NULL, NULL, 0, 1),
			(6, 1, '40711111111@s.whatsapp.net', NULL, NULL, 1, 1), (7, 2, '40711111111@s.whatsapp.net', NULL, NULL, 0, 1),
			(8, 1, '40722222222@s.whatsapp.net', NULL, NULL, 0, 1), (9, 2, '55555@lid', NULL, NULL, 0, 1),
			(10, 1, '99999@lid', NULL, NULL, 0, 1)`,
		`INSERT INTO ZWAPROFILEPUSHNAME VALUES (1, '99999@lid', 'Dana ~ hiker')`,
		`INSERT INTO ZWAMESSAGE VALUES
			(1, 1, 1, `+back(10)+`, NULL, 'Salut club', 0, NULL, 2),
			(2, 2, 1, `+back(9)+`, NULL, 'Carte noua', 0, NULL, 2),
			(3, 3, 1, `+back(8)+`, NULL, 'Cor', 0, NULL, 2),
			(4, 4, 1, `+back(8)+`, NULL, 'Sah', 0, NULL, 2),
			(5, 5, 1, `+back(8)+`, NULL, 'Gradina', 0, NULL, 2),
			(6, 1, 0, `+back(5)+`, '111@g.us', 'Vin si eu', 0, 8, 2),
			(7, 2, 0, `+back(4)+`, '222@g.us', 'Citesc', 0, 7, 2),
			(8, 6, 0, `+back(3)+`, '40711111111@s.whatsapp.net', 'Ce faci?', 0, NULL, 2),
			(9, 6, 1, `+back(2.9)+`, NULL, 'Bine', 0, NULL, 2),
			(10, 7, 1, `+back(20)+`, NULL, 'Prima intrebare', 0, NULL, 2),
			(11, 7, 0, `+back(19)+`, '40722222222@s.whatsapp.net', 'Primul raspuns', 0, NULL, 2),
			(12, 7, 1, `+back(1)+`, NULL, 'Ultima intrebare', 0, NULL, 2),
			(13, 7, 0, `+back(0.5)+`, '40722222222@s.whatsapp.net', 'Ultimul raspuns', 0, NULL, 2),
			(20, 1, 0, `+back(2)+`, '111@g.us', NULL, 6, 10, 15),
			(21, 2, 0, `+back(1)+`, '222@g.us', '40711111111@s.whatsapp.net', 6, 9, 2),
			(22, 1, 0, `+back(40)+`, '111@g.us', NULL, 6, 10, 3),
			(23, 1, 0, `+back(3)+`, '111@g.us', 'Hike Club 2027', 6, 6, 1)`,
	)
	run("ContactsV2.sqlite",
		`CREATE TABLE ZWAADDRESSBOOKCONTACT (Z_PK INTEGER PRIMARY KEY, ZWHATSAPPID TEXT, ZFULLNAME TEXT, ZLID TEXT)`,
		`INSERT INTO ZWAADDRESSBOOKCONTACT VALUES (1, '40711111111@s.whatsapp.net', 'Ana Pop', NULL),
			(2, '40722222222@s.whatsapp.net', 'Bogdan Ionescu', '55555@lid')`,
	)
	run("LID.sqlite",
		`CREATE TABLE ZWAZACCOUNT (Z_PK INTEGER PRIMARY KEY, ZIDENTIFIER TEXT, ZPHONENUMBER TEXT, ZDISPLAYNAME TEXT, ZUSERNAME TEXT)`,
		`INSERT INTO ZWAZACCOUNT VALUES (1, '11111@lid', '40700000000', NULL, NULL), (2, '99999@lid', '40744444444', NULL, NULL),
			(3, '55555@lid', '40722222222', NULL, NULL)`,
	)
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

// graphRun runs a registered command the way run does, without a snapshot
// directory, and with its own state file.
func graphRun(t *testing.T, s *store.Store, name string, o opts, since time.Time, pos ...string) (string, error) {
	t.Helper()
	if _, ok := commands[name]; !ok {
		t.Fatalf("wa %s is not registered", name)
	}
	var b bytes.Buffer
	err := commands[name].run(context.Background(), &b, s, "", pos, o, since, time.Time{})
	return b.String(), err
}

func TestJoinsCommand(t *testing.T) {
	t.Setenv("WA_STATE_FILE", filepath.Join(t.TempDir(), "state.json"))
	s := graphStore(t)
	out, err := graphRun(t, s, "joins", opts{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "joins", out, "2 group events in 2 groups since ", ": 1 joined by link, 1 added",
		"Book Club", "added by Ana Pop", "Bogdan Ionescu", "+40722222222", "yes, 4 msgs",
		"Hike Club", "joined by link", "Dana ~ hiker", "+40744444444",
		"not shown: 1 group event of types wa does not decode yet (1)",
		"welcome them: wa draft add NAME... --template welcome")
	if strings.Contains(out, "left") || strings.Contains(out, "Hike Club 2027") {
		t.Fatalf("an event before the window, or event text, shows:\n%s", out)
	}
	// Dana is in one group and never wrote you; Bogdan is in two.
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		switch {
		case strings.Contains(l, "Dana") && (f[len(f)-1] != "1" || f[len(f)-2] != "no"):
			t.Fatalf("Dana's row = %q", l)
		case strings.Contains(l, "Bogdan") && f[len(f)-1] != "2":
			t.Fatalf("Bogdan's row = %q", l)
		}
	}

	out, _ = graphRun(t, s, "joins", opts{since: "60d"}, time.Now().AddDate(0, 0, -60))
	wants(t, "joins --since 60d", out, "3 group events", "1 left")
	out, _ = graphRun(t, s, "joins", opts{all: true}, time.Time{})
	wants(t, "joins --all", out, "3 group events", "1 other", "other (type 1)")
	if strings.Contains(out, "not shown") || strings.Contains(out, "Hike Club 2027") {
		t.Fatalf("joins --all:\n%s", out)
	}
	out, _ = graphRun(t, s, "joins", opts{}, time.Time{}, "Book")
	wants(t, "joins Book", out, "1 group event in Book Club since", "added by Ana Pop")
	if strings.Contains(out, "Dana") {
		t.Fatalf("joins Book shows another group:\n%s", out)
	}
	out, _ = graphRun(t, s, "joins", opts{limit: 1}, time.Time{})
	wants(t, "joins --limit 1", out, "newest 1 shown", "Bogdan")

	out, err = graphRun(t, s, "joins", opts{json: true}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var j struct {
		Total      int                `json:"total"`
		Events     []store.GroupEvent `json:"events"`
		NotDecoded map[string]int     `json:"not_decoded"`
	}
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if j.Total != 2 || len(j.Events) != 2 || j.Events[0].By != "Ana Pop" || j.Events[0].DirectMessages != 4 || j.NotDecoded["1"] != 1 {
		t.Fatalf("joins --json = %+v", j)
	}

	if _, err := graphRun(t, s, "joins", opts{}, time.Time{}, "Hike", "Book"); !errors.Is(err, errUsage) {
		t.Fatalf("two groups: %v", err)
	}
}

// The new commands' help lines follow the usage block: two spaces, the
// command, and the description at column 35 or on the next lines there.
func TestGraphUsageLines(t *testing.T) {
	help := helpText()
	for _, u := range []string{joinsUsage, timelineUsage, introUsage} {
		if !strings.Contains(help, u) {
			t.Errorf("help is missing %q", u)
		}
		for _, l := range strings.Split(strings.TrimSuffix(u, "\n"), "\n") {
			switch {
			case strings.HasPrefix(l, strings.Repeat(" ", 34)):
				if len(l) == 34 || l[34] == ' ' {
					t.Errorf("continuation not at column 35: %q", l)
				}
			case !strings.HasPrefix(l, "  wa "):
				t.Errorf("not a command line: %q", l)
			case len(l) > 34 && l[32:34] == "  " && l[34] == ' ':
				t.Errorf("description past column 35: %q", l)
			}
		}
	}
}
