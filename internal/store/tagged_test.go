package store

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// tagFixture is attentionFixture with tags in the address book: Ana and
// Zoe carry "Retreat 2025", Mihai "retreat 2024", you too (left out), a
// contact known only by an @lid (left out) and one whose name has a ∙ in
// it, which the name table skips. Bogdan also writes to you under his @lid,
// after your last message to his number.
func tagFixture(t *testing.T) string {
	t.Helper()
	dir := attentionFixture(t)
	exec(t, filepath.Join(dir, "ContactsV2.sqlite"),
		`INSERT INTO ZWAADDRESSBOOKCONTACT VALUES
			(2, '40711111111@s.whatsapp.net', 'Ana Pop Retreat 2025', NULL),
			(3, '40766666666@s.whatsapp.net', 'Mihai retreat 2024', NULL),
			(4, '40799999999@s.whatsapp.net', 'Zoe RETREAT 2025 staff', NULL),
			(5, '40700000000@s.whatsapp.net', 'Me Retreat 2025', NULL),
			(6, '777@lid', 'Lidonly Retreat 2025', NULL),
			(7, '40755500000@s.whatsapp.net', 'Ion ∙ retreat', NULL),
			(8, '40711111111@s.whatsapp.net', 'Ana from work', NULL)`,
	)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`INSERT INTO ZWACHATSESSION (Z_PK, ZCONTACTJID, ZPARTNERNAME, ZLASTMESSAGEDATE, ZARCHIVED, ZREMOVED) VALUES
			(11, '55555@lid', NULL, `+ftoa(day(16))+`, 0, 0)`,
		`INSERT INTO ZWAMESSAGE VALUES (60, 11, 0, `+ftoa(day(16))+`, '55555@lid', 'Salut', 0, NULL)`,
	)
	return dir
}

func TestTagged(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, tagFixture(t))
	names := func(ps []Person) string {
		var out []string
		for _, p := range ps {
			out = append(out, p.Name+"|"+p.Phone)
		}
		return strings.Join(out, ", ")
	}
	for _, c := range []struct {
		re, not, want string
	}{
		{"(?i)retreat", "",
			"Ana Pop Retreat 2025|+40711111111, Ion ∙ retreat|+40755500000, Mihai retreat 2024|+40766666666, Zoe RETREAT 2025 staff|+40799999999"},
		{"(?i)retreat", "(?i)staff|2024",
			"Ana Pop Retreat 2025|+40711111111, Ion ∙ retreat|+40755500000"},
		{"2025", "", "Ana Pop Retreat 2025|+40711111111, Zoe RETREAT 2025 staff|+40799999999"},
		// One of Ana's two contacts matches: she is in, under the name that
		// matched; --not on either name leaves her out.
		{"work", "", "Ana from work|+40711111111"},
		{"(?i)retreat", "work", "Ion ∙ retreat|+40755500000, Mihai retreat 2024|+40766666666, Zoe RETREAT 2025 staff|+40799999999"},
		{"Retreat", "", "Ana Pop Retreat 2025|+40711111111"}, // case counts unless (?i)
		{"nobody", "", ""},
	} {
		var not *regexp.Regexp
		if c.not != "" {
			not = regexp.MustCompile(c.not)
		}
		ps, err := s.Tagged(ctx, regexp.MustCompile(c.re), not)
		if err != nil {
			t.Fatalf("Tagged(%s, %s): %v", c.re, c.not, err)
		}
		if got := names(ps); got != c.want {
			t.Errorf("Tagged(%s, not %s) =\n%s\nwant\n%s", c.re, c.not, got, c.want)
		}
	}
	ps, _ := s.Tagged(ctx, regexp.MustCompile("Ana Pop"), nil)
	if len(ps) != 1 || ps[0].JID != "40711111111@s.whatsapp.net" || ps[0].CommonGroups != 2 {
		t.Fatalf("Ana = %+v, want her number JID and her 2 groups", ps)
	}
	// Without an address book there is nothing to match against.
	dir := attentionFixture(t)
	exec(t, filepath.Join(dir, "ContactsV2.sqlite"), `DROP TABLE ZWAADDRESSBOOKCONTACT`)
	if _, err := openAt(t, dir).Tagged(ctx, regexp.MustCompile("x"), nil); err == nil {
		t.Fatal("Tagged without an address book should fail")
	}
}

func TestDirectsAndFirstFrom(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, tagFixture(t))
	ds, err := s.Directs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d := func(n int) *time.Time { t := time.Date(2026, 11, n, 12, 0, 0, 0, time.UTC); return &t }
	show := func(t *time.Time) string {
		if t == nil {
			return "-"
		}
		return t.Format("02")
	}
	for _, c := range []struct {
		jid, want string // mine theirs last-is-theirs
	}{
		{"40711111111@s.whatsapp.net", "- 23 true"},  // Ana wrote, you never did
		{"40722222222@s.whatsapp.net", "14 16 true"}, // Bogdan, his @lid chat merged in
		{"40766666666@s.whatsapp.net", "15 - false"}, // Mihai's only message is a system notice
		{"40788888888@s.whatsapp.net", "- 18 true"},  // a removed chat still was a chat
		{"40744444444@s.whatsapp.net", "- - false"},  // Dana: no direct chat
	} {
		x := ds[c.jid]
		last, theirs := x.Last()
		got := show(x.Mine) + " " + show(x.Theirs) + " " + map[bool]string{true: "true", false: "false"}[theirs]
		if got != c.want {
			t.Errorf("Directs[%s] = %s, want %s", c.jid, got, c.want)
		}
		if want := map[bool]*time.Time{true: x.Theirs, false: x.Mine}[theirs]; last != want {
			t.Errorf("Directs[%s].Last() = %v, want the %v one", c.jid, last, theirs)
		}
	}
	if _, ok := ds["55555@lid"]; ok {
		t.Error("a lid with a known number must be counted under the number")
	}

	for _, c := range []struct {
		jid   string
		after time.Time
		want  string
	}{
		{"40711111111@s.whatsapp.net", d(10).Add(0), "15"},
		{"40711111111@s.whatsapp.net", *d(15), "23"}, // strictly after
		{"40711111111@s.whatsapp.net", d(23).Add(time.Hour), "-"},
		{"40722222222@s.whatsapp.net", *d(12), "13"},
		{"40722222222@s.whatsapp.net", *d(14), "16"}, // his answer came under his @lid
		{"55555@lid", *d(14), "16"},
		{"40766666666@s.whatsapp.net", *d(15), "-"}, // a system notice is no answer
		{"40799999999@s.whatsapp.net", *d(1), "-"},
	} {
		got, err := s.FirstFrom(ctx, c.jid, c.after)
		if err != nil {
			t.Fatal(err)
		}
		if show(got) != c.want {
			t.Errorf("FirstFrom(%s, %s) = %s, want %s", c.jid, c.after.Format("02 15h"), show(got), c.want)
		}
	}
}
