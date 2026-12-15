package store

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// signalFixture is inboxFixture with older direct messages with Ana (one
// from her 47 days ago, one of yours 214 days ago, one from her 426 days
// ago) and address-book names that carry tags: Ana and Dana are "retreat",
// Mihai is "retreat" and "familie", with a diacritic in his name.
func signalFixture(t *testing.T) string {
	t.Helper()
	dir := inboxFixture(t)
	at := func(y int, m time.Month, d int) string {
		return ftoa(float64(time.Date(y, m, d, 12, 0, 0, 0, time.UTC).Unix() - appleEpoch))
	}
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZFROMJID, ZTEXT, ZMESSAGETYPE) VALUES
			(200, 3, 0, `+at(2026, 10, 15)+`, '40711111111@s.whatsapp.net', 'Ce mai faci?', 0),
			(201, 3, 1, `+at(2026, 5, 1)+`, NULL, 'Salut', 0),
			(202, 3, 0, `+at(2025, 10, 1)+`, '40711111111@s.whatsapp.net', 'Hei', 0)`,
	)
	exec(t, filepath.Join(dir, "ContactsV2.sqlite"),
		`INSERT INTO ZWAADDRESSBOOKCONTACT VALUES (2, '40711111111@s.whatsapp.net', 'Ana Pop Retreat 2027', NULL),
			(3, NULL, 'Dana retreat hiker', '99999@lid'),
			(4, '40766666666@s.whatsapp.net', 'Mihai Ștefan familie retreat', NULL)`,
	)
	return dir
}

func signalLine(g Signal) string {
	tag := ""
	if g.TagMatch != nil {
		tag = fmt.Sprintf(" tag=%v", *g.TagMatch)
	}
	return fmt.Sprintf("%s g%d in%d/%d/%d out%d/%d/%d last=%s owes=%s r%d m%d%s",
		g.Name, g.SharedGroups, g.In30, g.In90, g.In365, g.Out30, g.Out90, g.Out365,
		g.WroteLast, g.Owes, g.Replies, g.Mentions, tag)
}

func TestSignals(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, signalFixture(t))
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	lines := func(f SignalFilter) string {
		t.Helper()
		f.Now = now
		gs, err := s.Signals(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, g := range gs {
			out = append(out, signalLine(g))
		}
		return strings.Join(out, "\n")
	}
	// Bogdan replied three times (twice in the group, once privately) and
	// mentioned you once; Ana's "@111112" is someone else. Mihai's last
	// message is a system notice, so you wrote last. Most recent contact
	// first; people you never wrote with by shared groups, then name.
	want := []string{
		"Bogdan Ionescu g2 in2/2/2 out2/2/2 last=them owes=you r3 m1",
		"Ana Pop Retreat 2027 g2 in2/3/3 out0/0/1 last=them owes=you r0 m1",
		"Gone g0 in1/1/1 out0/0/0 last=them owes=you r0 m0",
		"Mihai Ștefan familie retreat g0 in0/0/0 out1/1/1 last=you owes=them r0 m0",
		"Dana retreat hiker g1 in0/0/0 out0/0/0 last= owes=none r0 m0",
		"Elena V g1 in0/0/0 out0/0/0 last= owes=none r0 m0",
		"Cristi g0 in0/0/0 out0/0/0 last= owes=none r0 m0",
	}
	if got := lines(SignalFilter{}); got != strings.Join(want, "\n") {
		t.Fatalf("signals =\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}

	gs, _ := s.Signals(ctx, SignalFilter{Now: now})
	ana, bogdan := gs[1], gs[0]
	when := func(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, time.UTC) }
	for _, c := range []struct {
		name string
		got  *time.Time
		want time.Time
	}{
		{"Ana's first direct message", ana.FirstDirect, when(2025, 10, 1, 12)},
		{"Ana's last direct message", ana.LastDirect, when(2026, 11, 23, 12)},
		{"Ana's last mention", ana.LastMention, when(2026, 11, 23, 12)},
		{"Bogdan's last reply", bogdan.LastReply, when(2026, 11, 24, 12)},
		{"Bogdan's last mention", bogdan.LastMention, when(2026, 11, 21, 12)},
		{"Bogdan's last contact", bogdan.LastContact(), when(2026, 11, 24, 12)},
	} {
		if c.got == nil || !c.got.Equal(c.want) {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	if bogdan.JID != "40722222222@s.whatsapp.net" || bogdan.LID != "55555@lid" || bogdan.Phone != "+40722222222" || bogdan.TagMatch != nil {
		t.Errorf("Bogdan = %+v", bogdan)
	}
	if gs[4].LastReply != nil || gs[4].FirstDirect != nil || gs[4].LastContact() != nil {
		t.Errorf("Dana has no dates: %+v", gs[4])
	}

	re := regexp.MustCompile
	for _, c := range []struct {
		name string
		f    SignalFilter
		want string // the names, in order
	}{
		{"tag", SignalFilter{Tag: re("(?i)retreat")}, "Ana Pop Retreat 2027|Mihai Ștefan familie retreat|Dana retreat hiker"},
		{"tag but not", SignalFilter{Tag: re("(?i)retreat"), Not: re("(?i)familie")}, "Ana Pop Retreat 2027|Dana retreat hiker"},
		{"tag without diacritics", SignalFilter{Tag: re("(?i)stefan")}, "Mihai Ștefan familie retreat"},
		{"a name not in the address book", SignalFilter{Tag: re("(?i)gone")}, ""},
		{"since 22 Nov", SignalFilter{Since: when(2026, 11, 22, 0)}, "Bogdan Ionescu|Ana Pop Retreat 2027"},
		{"since after everything", SignalFilter{Since: when(2026, 11, 24, 13)}, ""},
	} {
		c.f.Now = now
		gs, err := s.Signals(ctx, c.f)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var names []string
		for _, g := range gs {
			names = append(names, g.Name)
			if (c.f.Tag != nil) != (g.TagMatch != nil && *g.TagMatch) {
				t.Errorf("%s: %s tag_match = %v", c.name, g.Name, g.TagMatch)
			}
		}
		if got := strings.Join(names, "|"); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	// Without media metadata or a known you: no replies or mentions, the
	// rest as usual.
	plain := openAt(t, fixture(t))
	gs, err := plain.Signals(ctx, SignalFilter{Now: now})
	if err != nil || len(gs) != 5 || signalLine(gs[0]) != "Ana Pop g2 in1/1/1 out0/0/0 last=them owes=you r0 m0" {
		t.Fatalf("plain signals = %+v, %v", gs, err)
	}
}

func TestSignalDirectTie(t *testing.T) {
	for _, c := range []struct {
		d         signalDM
		last, owe string
	}{
		{signalDM{}, "", ""},
		{signalDM{last: [2]float64{10, 0}}, SignalThem, SignalYou},
		{signalDM{last: [2]float64{0, 10}}, SignalYou, SignalThem},
		{signalDM{last: [2]float64{10, 10}, lastID: [2]int64{5, 4}}, SignalThem, SignalYou},
		{signalDM{last: [2]float64{10, 10}, lastID: [2]int64{4, 5}}, SignalYou, SignalThem},
	} {
		g := Signal{}
		c.d.fill(&g)
		if g.WroteLast != c.last || g.Owes != c.owe {
			t.Errorf("%+v: wrote last %q, owes %q; want %q, %q", c.d, g.WroteLast, g.Owes, c.last, c.owe)
		}
	}
}
