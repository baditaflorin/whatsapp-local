package store

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestIntroScore(t *testing.T) {
	for _, c := range []struct {
		groups, writes int
		direct         int64
		want           float64
	}{
		{1, 0, 0, 1}, {2, 1, 0, 3}, {1, 0, 1, 2}, {1, 1, 7, 8}, {3, 0, 3, 9},
	} {
		if got := IntroScore(c.groups, c.writes, c.direct); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("IntroScore(%d, %d, %d) = %v, want %v", c.groups, c.writes, c.direct, got, c.want)
		}
	}
}

func TestIntro(t *testing.T) {
	s := openAt(t, graphFixture(t))
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	summary := func(cs []Connector) string {
		var out []string
		for _, c := range cs {
			out = append(out, fmt.Sprintf("%s %s [%s] w=%d d=%d score=%.2f", c.Name, c.Phone, strings.Join(c.Groups, ", "), c.WritesIn, c.DirectMessages, c.Score))
		}
		return strings.Join(out, "\n")
	}
	// Bogdan is in Survival Week 2027 by number and in Forbes Family by
	// @lid; neither he nor you is a connector, nor anyone who left.
	// Ana writes in Forbes and talks to you twice; Elena writes nowhere but
	// talks to you three times, by @lid and by number; Dana is in Survival by
	// @lid and in Forbes by number, one person, and writes in Survival.
	want := strings.Join([]string{
		"Ana Pop +40711111111 [Survival Week 2027, Forbes Family] w=1 d=2 score=7.75",
		"Elena V +40755555555 [Survival Week 2027, Forbes Family] w=0 d=3 score=6.00",
		"Dana ~ hiker +40744444444 [Survival Week 2027, Forbes Family] w=1 d=0 score=3.00",
	}, "\n")
	for _, jid := range []string{"40722222222@s.whatsapp.net", "55555@lid"} {
		cs, err := s.Intro(ctx, jid, now)
		if err != nil {
			t.Fatal(err)
		}
		if got := summary(cs); got != want {
			t.Fatalf("Intro(%s) =\n%s\nwant\n%s", jid, got, want)
		}
		if cs[0].JID != "40711111111@s.whatsapp.net" || cs[0].LastTalked == nil || !cs[0].LastTalked.Equal(time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)) {
			t.Fatalf("Ana = %+v", cs[0])
		}
	}
	// A year later the direct messages and the writing are too old: groups only.
	cs, err := s.Intro(ctx, "40722222222@s.whatsapp.net", now.AddDate(1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Score != 2 || c.DirectMessages != 0 || c.WritesIn != 0 {
			t.Fatalf("a year later = %s", summary(cs))
		}
	}
	// Ties go to whom you talked to last, ever.
	if len(cs) != 3 || cs[0].Name != "Ana Pop" || cs[1].Name != "Elena V" || cs[2].LastTalked != nil {
		t.Fatalf("a year later = %s", summary(cs))
	}
	// Mihai is in no group any more: nobody to ask.
	if cs, err := s.Intro(ctx, "40766666666@s.whatsapp.net", now); err != nil || len(cs) != 0 {
		t.Fatalf("Intro(Mihai) = %s, %v", summary(cs), err)
	}
}
