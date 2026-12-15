package demo

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
)

// A fixed afternoon, so the story is the same on every run.
var testNow = time.Date(2027, 3, 10, 15, 30, 0, 0, time.UTC)

func build(t *testing.T) World {
	t.Helper()
	w, err := Build(filepath.Join(t.TempDir(), "world"), testNow)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func open(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestBuildWritesTheFilesWaReads(t *testing.T) {
	w := build(t)
	for _, name := range []string{"ChatStorage.sqlite", "ContactsV2.sqlite", "LID.sqlite", snapshot.ManifestName} {
		st, err := os.Stat(filepath.Join(w.SnapshotDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is readable by others: %v", name, st.Mode())
		}
	}
	m, err := snapshot.ReadManifest(w.SnapshotDir)
	if err != nil || m == nil {
		t.Fatalf("manifest: %v %v", m, err)
	}
	if age := testNow.Sub(m.CreatedAt); age != 4*time.Minute {
		t.Errorf("the copy is %v old, want 4m", age)
	}
	db := open(t, filepath.Join(w.SnapshotDir, "ChatStorage.sqlite"))
	if n := count(t, db, `SELECT COUNT(*) FROM ZWACHATSESSION WHERE ZGROUPINFO IS NOT NULL`); n != 5 {
		t.Errorf("%d groups, want 5", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM ZWAMESSAGE`); n < 200 {
		t.Errorf("only %d messages: the chart on the Overview would be empty", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM ZWAMESSAGE WHERE ZMESSAGEDATE > ?`, apple(testNow)); n != 0 {
		t.Errorf("%d messages are in the future", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM ZWAMESSAGE WHERE ZMESSAGETYPE = 6 AND ZGROUPEVENTTYPE = 38`); n != 5 {
		t.Errorf("%d join requests, want 5", n)
	}
}

func TestBuildIsTheSameEveryTime(t *testing.T) {
	a, b := build(t), build(t)
	for _, name := range []string{"ChatStorage.sqlite", "ContactsV2.sqlite", "LID.sqlite"} {
		x, _ := os.ReadFile(filepath.Join(a.SnapshotDir, name))
		y, _ := os.ReadFile(filepath.Join(b.SnapshotDir, name))
		if string(x) != string(y) {
			t.Errorf("%s differs between two builds at the same moment", name)
		}
	}
}

// Rule: the demo shows nobody. Every phone number in it sits in the range
// Ofcom keeps for television drama, and none is a real person's.
func TestEveryNumberIsInventedAndReserved(t *testing.T) {
	w := build(t)
	reserved := regexp.MustCompile(`^447700900\d{3}$`)
	seen := 0
	for _, f := range []struct{ file, q string }{
		{"ChatStorage.sqlite", `SELECT ZCONTACTJID FROM ZWACHATSESSION WHERE ZCONTACTJID LIKE '%@s.whatsapp.net'
			UNION SELECT ZMEMBERJID FROM ZWAGROUPMEMBER WHERE ZMEMBERJID LIKE '%@s.whatsapp.net'
			UNION SELECT ZFROMJID FROM ZWAMESSAGE WHERE ZFROMJID LIKE '%@s.whatsapp.net'`},
		{"ContactsV2.sqlite", `SELECT ZWHATSAPPID FROM ZWAADDRESSBOOKCONTACT`},
		{"LID.sqlite", `SELECT ZPHONENUMBER FROM ZWAZACCOUNT`},
	} {
		rows, err := open(t, filepath.Join(w.SnapshotDir, f.file)).Query(f.q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			seen++
			if num := strings.TrimSuffix(s, "@s.whatsapp.net"); !reserved.MatchString(num) {
				t.Errorf("%s holds %q, which is not in +44 7700 900xxx", f.file, s)
			}
		}
		rows.Close()
	}
	if seen < 40 {
		t.Errorf("only %d numbers checked", seen)
	}
	// The state file names the same people and no one else.
	st, err := drafts.Load(w.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range st.Drafts {
		if !reserved.MatchString(strings.TrimPrefix(d.Phone, "+")) {
			t.Errorf("draft #%d has the number %q", d.ID, d.Phone)
		}
	}
	for _, s := range st.Suggestions {
		if !reserved.MatchString(strings.TrimPrefix(s.Phone, "+")) {
			t.Errorf("suggestion #%d has the number %q", s.ID, s.Phone)
		}
	}
	for jid := range st.Done {
		if !reserved.MatchString(strings.TrimSuffix(jid, "@s.whatsapp.net")) {
			t.Errorf("a done mark for %q", jid)
		}
	}
}

// The addresses in the story are the reserved ones for examples, so a link
// that gets clicked on a video goes nowhere that exists.
func TestEveryLinkIsAnExampleAddress(t *testing.T) {
	w := build(t)
	db := open(t, filepath.Join(w.SnapshotDir, "ChatStorage.sqlite"))
	rows, err := db.Query(`SELECT ZTEXT FROM ZWAMESSAGE WHERE ZTEXT LIKE '%http%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	url := regexp.MustCompile(`https?://([^/\s]+)`)
	n := 0
	for rows.Next() {
		var s string
		rows.Scan(&s)
		for _, m := range url.FindAllStringSubmatch(s, -1) {
			n++
			if h := m[1]; !strings.HasSuffix(h, ".example") && h != "example.org" && h != "example.com" {
				t.Errorf("a link to %s is not a reserved example address", h)
			}
		}
	}
	if n < 3 {
		t.Errorf("%d links: the join requests need some to classify", n)
	}
}

func TestStateHasTheStory(t *testing.T) {
	w := build(t)
	st, err := drafts.Load(w.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	by := map[drafts.Status]int{}
	for _, d := range st.Drafts {
		by[d.Status]++
	}
	if by[drafts.StatusDraft] < 3 || by[drafts.StatusOpened] < 1 || by[drafts.StatusSent] < 3 {
		t.Errorf("drafts by status %v: the Drafts tab needs each", by)
	}
	if len(st.Campaigns) != 2 || len(st.Templates) != 2 {
		t.Errorf("%d campaigns, %d templates, want 2 and 2", len(st.Campaigns), len(st.Templates))
	}
	waiting := 0
	for _, s := range st.Suggestions {
		if s.Waiting() {
			waiting++
		}
	}
	if waiting != 1 {
		t.Errorf("%d waiting suggestions, want 1", waiting)
	}
	var snoozed bool
	for _, d := range st.Done {
		if d.Until != nil && d.Until.Before(testNow) && testNow.Sub(*d.Until) < 48*time.Hour {
			snoozed = true
		}
	}
	if !snoozed {
		t.Error("no snooze that ended in the last 48 hours")
	}
}

func TestNoRealDataIsNeeded(t *testing.T) {
	// Build must not look at the user's home or the real snapshot folder.
	t.Setenv("HOME", filepath.Join(t.TempDir(), "no-such-home"))
	t.Setenv("WA_SNAPSHOT_DIR", "/nonexistent/real")
	t.Setenv("WA_STATE_FILE", "/nonexistent/real/state.json")
	w := build(t)
	if strings.Contains(w.SnapshotDir+w.StateFile, "nonexistent") {
		t.Errorf("Build used the environment: %+v", w)
	}
}
