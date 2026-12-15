package main

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
)

// ctNow is the clock of the contacts tests.
var ctNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

func ctAgo(days float64) time.Time { return ctNow.Add(-time.Duration(days * float64(24*time.Hour))) }

// contactsFix writes a made-up snapshot and a state file, and fixes the
// clock at 14 Dec 2026 12:00 UTC. You are 40700000000 (@lid 11111), the one
// member of all three groups you wrote in. The direct chats, by days since
// their last written message, who wrote it, and what else is in them:
//
//	Maria 1 (them, marked done before it), Ana 3 (you, a chat by number and
//	one by @lid), Eli 5 (them), Tie Tom 7 (a chat of each side at the same
//	moment), Dana 9.5 (them, known only by @lid), Radu 10 (you; a system notice
//	and a call entry after it; one of your messages exactly 90 days ago and
//	one a second earlier), Nico 20 (you, done), Zed 25 (them, snooze ended),
//	Pia 30 (them, snoozed), seven names that need CSV care at 61 to 67,
//	Old Oana 200 (you).
//
// Left out: three groups, a status, your chat with yourself, a chat of one
// call entry and a removed chat.
func contactsFix(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	db := func(file string, stmts ...string) *sql.DB {
		d, err := sql.Open("sqlite", "file:"+filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close() })
		for _, q := range stmts {
			if _, err := d.Exec(q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		return d
	}
	chat := db("ChatStorage.sqlite",
		`CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZCONTACTJID TEXT, ZPARTNERNAME TEXT,
			ZLASTMESSAGEDATE REAL, ZARCHIVED INTEGER, ZGROUPINFO INTEGER, ZREMOVED INTEGER)`,
		`CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZMEMBERJID TEXT,
			ZCONTACTNAME TEXT, ZFIRSTNAME TEXT, ZISADMIN INTEGER, ZISACTIVE INTEGER)`,
		`CREATE TABLE ZWAPROFILEPUSHNAME (Z_PK INTEGER PRIMARY KEY, ZJID TEXT, ZPUSHNAME TEXT)`,
		`CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZISFROMME INTEGER,
			ZMESSAGEDATE REAL, ZFROMJID TEXT, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZGROUPMEMBER INTEGER)`,
		`INSERT INTO ZWAGROUPMEMBER VALUES (1, 1, '11111@lid', NULL, NULL, 1, 1), (2, 2, '11111@lid', NULL, NULL, 0, 1), (3, 3, '11111@lid', NULL, NULL, 0, 1)`)
	apple := func(at time.Time) int64 { return at.Unix() - 978307200 }
	chats := []struct {
		id      int
		jid     string
		name    any
		removed int
	}{
		{1, "111@g.us", "Group One", 0}, {2, "222@g.us", "Group Two", 0}, {3, "333@g.us", "Group Three", 0},
		{4, "40731000001@s.whatsapp.net", "Eli Test", 0},
		{5, "40731000002@s.whatsapp.net", "Radu Test", 0},
		{6, "40731000003@s.whatsapp.net", "Maria Test", 0},
		{7, "40731000004@s.whatsapp.net", "Nico Test", 0},
		{8, "40731000005@s.whatsapp.net", "Pia Test", 0},
		{9, "40731000006@s.whatsapp.net", "Zed Test", 0},
		{10, "40731000008@s.whatsapp.net", "=SUM(1+1)", 0},
		{11, "40731000009@s.whatsapp.net", "+Plus Man", 0},
		{12, "40731000010@s.whatsapp.net", "-Minus", 0},
		{13, "40731000011@s.whatsapp.net", "@Handle", 0},
		{14, "40731000012@s.whatsapp.net", `Smith, John "Jr"`, 0},
		{15, "40731000013@s.whatsapp.net", "Line\nBreak", 0},
		{16, "40731000019@s.whatsapp.net", "\tTabbed", 0},
		{17, "40731000014@s.whatsapp.net", "Ana Lid", 0},
		{18, "50001@lid", nil, 0},
		{19, "40731000020@s.whatsapp.net", "Tie Tom", 0},
		{20, "50002@lid", nil, 0},
		{21, "60001@lid", "Dana Lid", 0},
		{22, "40700000000@s.whatsapp.net", "Me Myself", 0},
		{23, "9999@status", "A status", 0},
		{24, "40731000016@s.whatsapp.net", "Call Only", 0},
		{25, "40731000017@s.whatsapp.net", "Removed Rick", 1},
		{26, "40731000018@s.whatsapp.net", "Old Oana", 0},
	}
	for _, c := range chats {
		if _, err := chat.Exec(`INSERT INTO ZWACHATSESSION VALUES (?, ?, ?, ?, 0, NULL, ?)`, c.id, c.jid, c.name, apple(ctAgo(1)), c.removed); err != nil {
			t.Fatal(err)
		}
	}
	jidOf := map[int]string{}
	for _, c := range chats {
		jidOf[c.id] = c.jid
	}
	type msg struct {
		id, chat int
		mine     bool
		at       time.Time
		typ      int
	}
	var msgs []msg
	add := func(id, chat int, mine bool, at time.Time, typ int) {
		msgs = append(msgs, msg{id, chat, mine, at, typ})
	}
	for i := 1; i <= 3; i++ {
		add(89+i, i, true, ctAgo(1), 0) // you wrote in each group
	}
	add(101, 4, false, ctAgo(40), 0)
	add(102, 4, true, ctAgo(30), 0)
	add(103, 4, false, ctAgo(6), 0)
	add(104, 4, false, ctAgo(5), 0)
	add(105, 5, true, ctAgo(90), 0)
	add(106, 5, true, ctAgo(90).Add(-time.Second), 0)
	add(107, 5, false, ctAgo(50), 0)
	add(108, 5, true, ctAgo(10), 0)
	add(109, 5, false, ctAgo(2), 10) // a system notice
	add(110, 5, false, ctAgo(1), 59) // a call entry
	add(111, 6, false, ctAgo(1), 0)
	add(112, 7, true, ctAgo(20), 0)
	add(113, 8, false, ctAgo(30), 0)
	add(114, 9, false, ctAgo(25), 0)
	for i := 0; i < 7; i++ {
		add(115+i, 10+i, false, ctAgo(float64(61+i)), 0)
	}
	add(130, 17, false, ctAgo(4), 0)
	add(131, 17, true, ctAgo(70), 0)
	add(132, 18, true, ctAgo(3), 0)
	add(133, 18, false, ctAgo(80), 0)
	add(134, 19, true, ctAgo(7), 0)
	add(135, 20, false, ctAgo(7), 0)
	add(136, 21, false, ctAgo(9.5), 0)
	add(137, 22, true, ctAgo(0.5), 0)
	add(138, 23, false, ctAgo(0.2), 0)
	add(139, 24, false, ctAgo(2), 59)
	add(140, 25, false, ctAgo(3), 0)
	add(141, 26, true, ctAgo(200), 0)
	for _, m := range msgs {
		var from any
		if !m.mine && !strings.HasSuffix(jidOf[m.chat], "@g.us") {
			from = jidOf[m.chat]
		}
		mine := 0
		if m.mine {
			mine = 1
		}
		if _, err := chat.Exec(`INSERT INTO ZWAMESSAGE VALUES (?, ?, ?, ?, ?, 'hello', ?, NULL)`, m.id, m.chat, mine, apple(m.at), from, m.typ); err != nil {
			t.Fatal(err)
		}
	}
	db("ContactsV2.sqlite", `CREATE TABLE ZWAADDRESSBOOKCONTACT (Z_PK INTEGER PRIMARY KEY, ZWHATSAPPID TEXT, ZFULLNAME TEXT, ZLID TEXT)`)
	db("LID.sqlite",
		`CREATE TABLE ZWAZACCOUNT (Z_PK INTEGER PRIMARY KEY, ZIDENTIFIER TEXT, ZPHONENUMBER TEXT, ZDISPLAYNAME TEXT, ZUSERNAME TEXT)`,
		`INSERT INTO ZWAZACCOUNT VALUES (1, '11111@lid', '40700000000', NULL, NULL), (2, '50001@lid', '40731000014', NULL, NULL), (3, '50002@lid', '40731000020', NULL, NULL)`)
	t.Setenv("WA_SNAPSHOT_DIR", dir)

	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	soon, ended := ctNow.Add(72*time.Hour), ctAgo(1)
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		st.Done = map[string]drafts.Done{
			"40731000003@s.whatsapp.net": {At: ctAgo(3)},                 // Maria wrote after: no longer done
			"40731000004@s.whatsapp.net": {At: ctAgo(15)},                // Nico: nothing since
			"40731000005@s.whatsapp.net": {At: ctAgo(2), Until: &soon},   // Pia: snoozed
			"40731000006@s.whatsapp.net": {At: ctAgo(10), Until: &ended}, // Zed: the snooze is over
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	old := contactsNow
	contactsNow = func() time.Time { return ctNow }
	t.Cleanup(func() { contactsNow = old })
}

func ctRun(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runCmd(t, "contacts", args...)
	if err != nil {
		t.Fatalf("wa contacts %q: %v\n%s", args, err, out)
	}
	return out
}

func ctFail(t *testing.T, want string, args ...string) error {
	t.Helper()
	out, err := runCmd(t, "contacts", args...)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("wa contacts %q: err %v, out %q; want an error with %q", args, err, out, want)
	}
	return err
}

// ctWant is every row of the fixture, newest last contact first.
func ctWant() []contactRow {
	return []contactRow{
		{"Maria Test", "40731000003", "2026-12-13T12:00:00Z", "them", 1, "you", false, 0, 1},
		{"Ana Lid", "40731000014", "2026-12-11T12:00:00Z", "you", 3, "them", false, 2, 2},
		{"Eli Test", "40731000001", "2026-12-09T12:00:00Z", "them", 5, "you", false, 1, 3},
		{"Tie Tom", "40731000020", "2026-12-07T12:00:00Z", "them", 7, "you", false, 1, 1},
		{"Dana Lid", "", "2026-12-05T00:00:00Z", "them", 9, "you", false, 0, 1},
		{"Radu Test", "40731000002", "2026-12-04T12:00:00Z", "you", 10, "them", false, 2, 1},
		{"Nico Test", "40731000004", "2026-11-24T12:00:00Z", "you", 20, "them", true, 1, 0},
		{"Zed Test", "40731000006", "2026-11-19T12:00:00Z", "them", 25, "you", false, 0, 1},
		{"Pia Test", "40731000005", "2026-11-14T12:00:00Z", "them", 30, "you", true, 0, 1},
		{"=SUM(1+1)", "40731000008", "2026-10-14T12:00:00Z", "them", 61, "you", false, 0, 1},
		{"+Plus Man", "40731000009", "2026-10-13T12:00:00Z", "them", 62, "you", false, 0, 1},
		{"-Minus", "40731000010", "2026-10-12T12:00:00Z", "them", 63, "you", false, 0, 1},
		{"@Handle", "40731000011", "2026-10-11T12:00:00Z", "them", 64, "you", false, 0, 1},
		{`Smith, John "Jr"`, "40731000012", "2026-10-10T12:00:00Z", "them", 65, "you", false, 0, 1},
		{"Line\nBreak", "40731000013", "2026-10-09T12:00:00Z", "them", 66, "you", false, 0, 1},
		{"\tTabbed", "40731000019", "2026-10-08T12:00:00Z", "them", 67, "you", false, 0, 1},
		{"Old Oana", "40731000018", "2026-05-28T12:00:00Z", "you", 200, "them", false, 0, 0},
	}
}

func ctParse(t *testing.T, out string) []contactRow {
	t.Helper()
	var rows []contactRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	return rows
}

func TestContactsEveryColumnAndTheOrder(t *testing.T) {
	contactsFix(t)
	got := ctParse(t, ctRun(t, "--json"))
	want := ctWant()
	if len(got) != len(want) {
		var names []string
		for _, r := range got {
			names = append(names, r.Name)
		}
		t.Fatalf("%d rows %q, want %d", len(got), names, len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("row %d:\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}
	// Left out: groups, a status, you, a chat of one call entry, a removed chat.
	for _, r := range got {
		for _, no := range []string{"Group", "A status", "Me Myself", "Call Only", "Removed Rick"} {
			if strings.Contains(r.Name, no) {
				t.Errorf("row for %q should not be there", r.Name)
			}
		}
	}
}

func TestContactsSinceAndLimit(t *testing.T) {
	contactsFix(t)
	names := func(rows []contactRow) string {
		var n []string
		for _, r := range rows {
			n = append(n, strings.Fields(r.Name + " ")[0])
		}
		return strings.Join(n, ",")
	}
	// The 17th of November, in any time zone: Zed (19th) is in, Pia (14th) is out.
	if got := names(ctParse(t, ctRun(t, "--json", "--since", "2026-11-17"))); got != "Maria,Ana,Eli,Tie,Dana,Radu,Nico,Zed" {
		t.Errorf("--since 2026-11-17: %s", got)
	}
	if got := names(ctParse(t, ctRun(t, "--json", "--limit", "3"))); got != "Maria,Ana,Eli" {
		t.Errorf("--limit 3: %s", got)
	}
	// The limit counts after the date: the newest 2 of those since the 17th.
	if got := names(ctParse(t, ctRun(t, "--json", "--since", "2026-11-17", "--limit", "2"))); got != "Maria,Ana" {
		t.Errorf("--since and --limit: %s", got)
	}
	if n := len(ctParse(t, ctRun(t, "--json", "--limit", "100"))); n != 17 {
		t.Errorf("--limit 100 gives %d rows, want all 17", n)
	}
	// The 90-day counts do not follow --since.
	rows := ctParse(t, ctRun(t, "--json", "--since", "2026-12-01"))
	if r := rows[len(rows)-1]; r.Name != "Radu Test" || r.WrittenYou90d != 2 || r.WrittenThem90d != 1 {
		t.Errorf("Radu with --since = %+v", r)
	}
	if out := ctRun(t, "--json", "--since", "2027-01-01"); strings.TrimSpace(out) != "[]" {
		t.Errorf("nobody since 2027: %q", out)
	}
	if out := ctRun(t, "--csv", "--since", "2027-01-01"); out != strings.Join(contactsHeader, ",")+"\n" {
		t.Errorf("csv of nobody: %q", out)
	}
	if out := ctRun(t, "--since", "2027-01-01"); !strings.Contains(out, "no direct chat with a written message") {
		t.Errorf("text of nobody: %q", out)
	}
}

func TestContactsCSV(t *testing.T) {
	contactsFix(t)
	out := ctRun(t, "--csv")
	lines := []string{
		"name,phone,last_contact,last_from,days_quiet,owes,done,written_you_90d,written_them_90d",
		"Maria Test,40731000003,2026-12-13T12:00:00Z,them,1,you,false,0,1",
		"Ana Lid,40731000014,2026-12-11T12:00:00Z,you,3,them,false,2,2",
		"Eli Test,40731000001,2026-12-09T12:00:00Z,them,5,you,false,1,3",
		"Tie Tom,40731000020,2026-12-07T12:00:00Z,them,7,you,false,1,1",
		"Dana Lid,,2026-12-05T00:00:00Z,them,9,you,false,0,1",
		"Radu Test,40731000002,2026-12-04T12:00:00Z,you,10,them,false,2,1",
		"Nico Test,40731000004,2026-11-24T12:00:00Z,you,20,them,true,1,0",
		"Zed Test,40731000006,2026-11-19T12:00:00Z,them,25,you,false,0,1",
		"Pia Test,40731000005,2026-11-14T12:00:00Z,them,30,you,true,0,1",
		// A name a spreadsheet would run as a formula starts with a single quote.
		"'=SUM(1+1),40731000008,2026-10-14T12:00:00Z,them,61,you,false,0,1",
		"'+Plus Man,40731000009,2026-10-13T12:00:00Z,them,62,you,false,0,1",
		"'-Minus,40731000010,2026-10-12T12:00:00Z,them,63,you,false,0,1",
		"'@Handle,40731000011,2026-10-11T12:00:00Z,them,64,you,false,0,1",
		// Commas, quotes and new lines are quoted.
		`"Smith, John ""Jr""",40731000012,2026-10-10T12:00:00Z,them,65,you,false,0,1`,
		"\"Line",
		"Break\",40731000013,2026-10-09T12:00:00Z,them,66,you,false,0,1",
		"'\tTabbed,40731000019,2026-10-08T12:00:00Z,them,67,you,false,0,1",
		"Old Oana,40731000018,2026-05-28T12:00:00Z,you,200,them,false,0,0",
	}
	if want := strings.Join(lines, "\n") + "\n"; out != want {
		t.Fatalf("csv:\n%s\nwant:\n%s", out, want)
	}
	// It reads back as 18 records of 9 cells, and a name that has a comma, quotes
	// or a new line comes back as it was (the quote in front of a formula stays).
	recs, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil || len(recs) != 18 {
		t.Fatalf("%d records, %v", len(recs), err)
	}
	for _, r := range recs {
		if len(r) != 9 {
			t.Errorf("record %q has %d cells", r, len(r))
		}
	}
	if recs[14][0] != `Smith, John "Jr"` || recs[15][0] != "Line\nBreak" || recs[10][0] != "'=SUM(1+1)" {
		t.Errorf("names read back as %q %q %q", recs[14][0], recs[15][0], recs[10][0])
	}
	// The same rows as JSON have the names as they are.
	if got := ctParse(t, ctRun(t, "--json")); got[9].Name != "=SUM(1+1)" || got[15].Name != "\tTabbed" {
		t.Errorf("JSON names = %q, %q", got[9].Name, got[15].Name)
	}
	// Both formats at once is a mistake.
	if err := ctFail(t, "--json or --csv, not both", "--json", "--csv"); !errors.Is(err, errUsage) {
		t.Errorf("not a usage error: %v", err)
	}
}

func TestContactsCell(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1": "'=1+1", "+40 700": "'+40 700", "-x": "'-x", "@SUM(A1)": "'@SUM(A1)", "\tx": "'\tx", "\rx": "'\rx",
		"": "", "Eli": "Eli", "a=b": "a=b", "x+": "x+", "a-b": "a-b", "mail@x": "mail@x", "'=1": "'=1", " =1": " =1", "40731000001": "40731000001",
		"2026-12-13T12:00:00Z": "2026-12-13T12:00:00Z", "0": "0",
	} {
		if got := contactsCell(in); got != want {
			t.Errorf("contactsCell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestContactsText(t *testing.T) {
	contactsFix(t)
	out := ctRun(t)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if f := strings.Fields(lines[0]); strings.Join(f, " ") != "LAST FROM QUIET OWES DONE YOU 90D THEM 90D NAME PHONE" {
		t.Errorf("header = %q", lines[0])
	}
	// Maria: 13 Dec, them, 1d, you owe, not done, 0 and 1, name, number.
	if f := strings.Fields(lines[1]); strings.Join(f, " ") != "2026-12-13 them 1d you 0 1 Maria Test 40731000003" {
		t.Errorf("Maria's line = %q", lines[1])
	}
	// Nico: you wrote last, they owe you, done.
	var nico string
	for _, l := range lines {
		if strings.Contains(l, "Nico Test") {
			nico = strings.Join(strings.Fields(l), " ")
		}
	}
	if nico != "2026-11-24 you 20d them done 1 0 Nico Test 40731000004" {
		t.Errorf("Nico's line = %q", nico)
	}
	if strings.Contains(out, "Line\nBreak") {
		t.Error("a name with a new line breaks the table")
	}
	if !strings.Contains(out, "Line Break") {
		t.Error("the name with a new line is not in the table")
	}
	if len(lines) != 18 { // the header and 17 rows: a new line in a name became a space
		t.Errorf("%d lines, want 18", len(lines))
	}
	if !strings.Contains(out, " Tabbed ") {
		t.Errorf("the name with a tab is not one cell:\n%s", out)
	}
}

func TestContactsMarkedDone(t *testing.T) {
	contactsFix(t)
	done := map[string]bool{}
	for _, r := range ctParse(t, ctRun(t, "--json")) {
		done[strings.Fields(r.Name)[0]] = r.Done
	}
	// A mark holds while nothing newer arrived (Nico) or the snooze runs
	// (Pia); it does not once they wrote after it (Maria) or the snooze ended (Zed).
	for name, want := range map[string]bool{"Nico": true, "Pia": true, "Maria": false, "Zed": false, "Eli": false, "Radu": false} {
		if done[name] != want {
			t.Errorf("%s: done = %v, want %v", name, done[name], want)
		}
	}
}

func TestContactsUsage(t *testing.T) {
	contactsFix(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"Eli"}, "wa contacts"},
		{[]string{"--until", "3d"}, "wa contacts"},
		{[]string{"--limit=-1"}, "--limit is a positive number"},
		{[]string{"--out", "x/"}, "names a file, not a folder"},
	} {
		if err := ctFail(t, c.want, c.args...); !errors.Is(err, errUsage) {
			t.Errorf("%q: not a usage error: %v", c.args, err)
		}
	}
	c, ok := commands["contacts"]
	if !ok || c.noStore {
		t.Fatalf("wa contacts = %+v", c)
	}
	for _, part := range []string{"wa contacts [--csv | --json] [--since D] [--limit N] [--out FILE]", "names and numbers", "outside any git repository"} {
		if !strings.Contains(helpText(), part) {
			t.Errorf("help lacks %q", part)
		}
	}
}

// Nothing is written without --out: no file in the folder wa runs in.
func TestContactsWritesNothingWithoutOut(t *testing.T) {
	contactsFix(t)
	cwd := t.TempDir()
	t.Chdir(cwd)
	for _, args := range [][]string{nil, {"--csv"}, {"--json"}, {"--since", "2026-11-17", "--limit", "2"}} {
		ctRun(t, args...)
	}
	if left, _ := os.ReadDir(cwd); len(left) != 0 {
		t.Fatalf("files appeared without --out: %v", left)
	}
}

func ctOutside(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if repo := contactsGitTree(dir); repo != "" {
		t.Fatalf("the test's temporary folder is inside a git work tree (%s): the --out tests cannot run here", repo)
	}
	return dir
}

func ctMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestContactsOutWritesAPrivateFile(t *testing.T) {
	contactsFix(t)
	dir := ctOutside(t)
	path := filepath.Join(dir, "retreats", "whatsapp", "contacts.csv")

	// It prints the number of rows and the name of the file, and nothing else.
	out := ctRun(t, "--out", path)
	if out != "wrote 17 rows to contacts.csv\n" {
		t.Fatalf("stdout = %q", out)
	}
	for _, leak := range []string{dir, "retreats", "Maria", "40731"} {
		if strings.Contains(out, leak) {
			t.Errorf("stdout shows %q", leak)
		}
	}
	// The default format is CSV: the same bytes --csv prints.
	got, err := os.ReadFile(path)
	if err != nil || string(got) != ctRun(t, "--csv") {
		t.Fatalf("file = %q, %v", got, err)
	}
	if m := ctMode(t, path); m != 0o600 {
		t.Errorf("file mode %v, want 0600", m)
	}
	for _, d := range []string{filepath.Join(dir, "retreats"), filepath.Join(dir, "retreats", "whatsapp")} {
		if m := ctMode(t, d); m != 0o700 {
			t.Errorf("folder %s mode %v, want 0700", filepath.Base(d), m)
		}
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("folder holds %d entries, want only the file", len(left))
	}

	// --json chooses JSON, --limit applies, and a file that was there is replaced.
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := ctRun(t, "--out", path, "--json", "--limit", "1"); out != "wrote 1 row to contacts.csv\n" {
		t.Errorf("stdout = %q", out)
	}
	got, _ = os.ReadFile(path)
	if rows := ctParse(t, string(got)); len(rows) != 1 || rows[0].Name != "Maria Test" {
		t.Errorf("file = %q", got)
	}
	if string(got) != ctRun(t, "--json", "--limit", "1") {
		t.Error("the JSON file is not what --json prints")
	}
	if m := ctMode(t, path); m != 0o600 {
		t.Errorf("a replaced file has mode %v, want 0600", m)
	}
	// --csv says it again; and no rows is still a file.
	if out := ctRun(t, "--out", path, "--csv", "--since", "2027-01-01"); out != "wrote 0 rows to contacts.csv\n" {
		t.Errorf("stdout = %q", out)
	}
	if got, _ = os.ReadFile(path); string(got) != strings.Join(contactsHeader, ",")+"\n" {
		t.Errorf("file = %q", got)
	}
	// A relative path is relative to where wa runs.
	t.Chdir(dir)
	if out := ctRun(t, "--out", "here.csv"); out != "wrote 17 rows to here.csv\n" {
		t.Errorf("stdout = %q", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "here.csv")); err != nil {
		t.Error(err)
	}
}

func TestContactsOutRefusesAGitWorkTree(t *testing.T) {
	contactsFix(t)
	outside := ctOutside(t)

	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A linked work tree has a .git file, not a folder.
	linked := t.TempDir()
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	through := filepath.Join(outside, "link")
	if err := os.Symlink(repo, through); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"the root of a repository":        filepath.Join(repo, "contacts.csv"),
		"a folder in it":                  filepath.Join(repo, "docs", "contacts.csv"),
		"folders in it, not made yet":     filepath.Join(repo, "a", "b", "c", "contacts.csv"),
		"inside .git itself":              filepath.Join(repo, ".git", "contacts.csv"),
		"a linked work tree":              filepath.Join(linked, "contacts.csv"),
		"a link that leads into a repo":   filepath.Join(through, "contacts.csv"),
		"a link and folders not made yet": filepath.Join(through, "x", "contacts.csv"),
	} {
		err := ctFail(t, "git work tree", "--out", path)
		if strings.Contains(err.Error(), repo) || strings.Contains(err.Error(), linked) || strings.Contains(err.Error(), outside) {
			t.Errorf("%s: the error shows a path: %v", name, err)
		}
		if !strings.Contains(err.Error(), "contacts.csv") {
			t.Errorf("%s: the error does not name the file: %v", name, err)
		}
	}
	// Nothing was made: no file, no folders.
	for _, p := range []string{"contacts.csv", "docs", "a"} {
		if _, err := os.Lstat(filepath.Join(repo, p)); err == nil {
			t.Errorf("%s was made inside the repository", p)
		}
	}
	if left, _ := os.ReadDir(linked); len(left) != 1 {
		t.Errorf("the linked work tree holds %d entries", len(left))
	}
	if _, err := os.Lstat(filepath.Join(repo, ".git", "contacts.csv")); err == nil {
		t.Error("a file in .git")
	}
	// The same, with a relative path from inside the repository.
	t.Chdir(repo)
	ctFail(t, "git work tree", "--out", "contacts.csv")
	ctFail(t, "git work tree", "--out", "sub/contacts.csv")
	if _, err := os.Stat("contacts.csv"); err == nil {
		t.Error("a relative path wrote into the repository")
	}
	// Outside is fine, and a folder is not a repository for having a .git elsewhere.
	t.Chdir(outside)
	if out := ctRun(t, "--out", "ok.csv"); !strings.HasPrefix(out, "wrote 17 rows to ok.csv") {
		t.Errorf("outside: %q", out)
	}
	if out := ctRun(t, "--out", filepath.Join(outside, "no", "repo", "here", "ok.csv")); !strings.HasPrefix(out, "wrote 17 rows") {
		t.Errorf("outside, new folders: %q", out)
	}
}

func TestContactsOutRefusesWhatIsNotAPlainFile(t *testing.T) {
	contactsFix(t)
	dir := ctOutside(t)
	if err := os.Mkdir(filepath.Join(dir, "adir"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "alink.csv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "nowhere"), filepath.Join(dir, "dangling.csv")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"adir", "alink.csv", "dangling.csv"} {
		err := ctFail(t, "is not a regular file", "--out", filepath.Join(dir, name))
		if strings.Contains(err.Error(), dir) {
			t.Errorf("%s: the error shows the folder: %v", name, err)
		}
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Errorf("the file a link points to was written: %q", b)
	}
	if _, err := os.Lstat(filepath.Join(dir, "nowhere")); err == nil {
		t.Error("a dangling link was followed")
	}
	// A file that is not a folder cannot have files in it.
	if err := os.WriteFile(filepath.Join(dir, "plain"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ctFail(t, "not a directory", "--out", filepath.Join(dir, "plain", "contacts.csv")); strings.Contains(err.Error(), dir) {
		t.Errorf("the error shows the folder: %v", err)
	}
}

// The file is either what it was or all the new rows, and no temporary file
// is left.
func TestContactsOutIsAtomic(t *testing.T) {
	contactsFix(t)
	dir := ctOutside(t)
	path := filepath.Join(dir, "contacts.csv")
	entries := func() []string {
		var names []string
		es, _ := os.ReadDir(dir)
		for _, e := range es {
			names = append(names, e.Name())
		}
		return names
	}

	// The write breaks half way.
	oldWrite := contactsWriteTemp
	contactsWriteTemp = func(f *os.File, b []byte) (int, error) {
		n, _ := f.Write(b[:len(b)/2])
		return n, errors.New("disk full")
	}
	t.Cleanup(func() { contactsWriteTemp = oldWrite })
	err := ctFail(t, "disk full", "--out", path)
	if strings.Contains(err.Error(), dir) {
		t.Errorf("the error shows the folder: %v", err)
	}
	if got := entries(); len(got) != 0 {
		t.Fatalf("a failed write left %v", got)
	}

	// With a file there already, it stays as it was.
	if err := os.WriteFile(path, []byte("old rows"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctFail(t, "disk full", "--out", path)
	if b, _ := os.ReadFile(path); string(b) != "old rows" {
		t.Fatalf("a failed write changed the file to %q", b)
	}
	if got := entries(); len(got) != 1 {
		t.Fatalf("a failed write left %v", got)
	}
	contactsWriteTemp = oldWrite

	// The rename fails.
	oldRename := contactsRename
	contactsRename = func(string, string) error { return errors.New("cannot rename") }
	t.Cleanup(func() { contactsRename = oldRename })
	ctFail(t, "cannot rename", "--out", path)
	if b, _ := os.ReadFile(path); string(b) != "old rows" {
		t.Fatalf("a failed rename changed the file to %q", b)
	}
	if got := entries(); len(got) != 1 {
		t.Fatalf("a failed rename left %v", got)
	}
	contactsRename = oldRename

	// And when it works the file is whole, with nothing else beside it.
	ctRun(t, "--out", path)
	if b, _ := os.ReadFile(path); string(b) != ctRun(t, "--csv") {
		t.Fatalf("file = %q", b)
	}
	if got := entries(); len(got) != 1 || got[0] != "contacts.csv" {
		t.Fatalf("folder = %v", got)
	}
}

func TestContactsOutPathHelpers(t *testing.T) {
	dir := ctOutside(t)
	// resolve keeps what does not exist yet, after what does.
	resolved, _ := filepath.EvalSymlinks(dir)
	if got := contactsResolve(filepath.Join(dir, "a", "b")); got != filepath.Join(resolved, "a", "b") {
		t.Errorf("contactsResolve = %q, want %q", got, filepath.Join(resolved, "a", "b"))
	}
	if got := contactsGitTree(filepath.Join(dir, "a", "b")); got != "" {
		t.Errorf("a folder outside every repository is in %q", got)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := contactsGitTree(filepath.Join(dir, "a", "b")); got != resolved {
		t.Errorf("contactsGitTree = %q, want %q", got, resolved)
	}
	if got := contactsGitTree(dir); got != resolved {
		t.Errorf("the folder that holds .git is in %q, want itself", got)
	}
}
