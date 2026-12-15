package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestLastMonths(t *testing.T) {
	for _, c := range []struct {
		now         time.Time
		first, last string
	}{
		{time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC), "2026-01", "2026-12"},
		{time.Date(2026, 2, 28, 23, 0, 0, 0, time.UTC), "2025-03", "2026-02"},
		{time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), "2026-02", "2027-01"},
	} {
		ms := lastMonths(c.now, 12)
		if len(ms) != 12 || ms[0].Month != c.first || ms[11].Month != c.last {
			t.Errorf("lastMonths(%s) = %+v, want %s..%s", c.now.Format("2006-01-02"), ms, c.first, c.last)
		}
		for i := 1; i < len(ms); i++ {
			if ms[i].Month <= ms[i-1].Month {
				t.Errorf("lastMonths(%s) not in order: %+v", c.now.Format("2006-01-02"), ms)
			}
		}
	}
}

func TestMedianDuration(t *testing.T) {
	h := time.Hour
	for _, c := range []struct {
		in   []time.Duration
		want time.Duration
	}{
		{nil, 0},
		{[]time.Duration{5 * h}, 5 * h},
		{[]time.Duration{48 * h, 24 * h}, 36 * h},
		{[]time.Duration{9 * h, 1 * h, 3 * h}, 3 * h},
	} {
		if got := medianDuration(c.in); got != c.want {
			t.Errorf("medianDuration(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestTimeline(t *testing.T) {
	s := openAt(t, graphFixture(t))
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	at := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, time.UTC) }
	is := func(what string, got *time.Time, want time.Time) {
		t.Helper()
		if got == nil || !got.Equal(want) {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}
	// Bogdan by @lid is Bogdan by number.
	for _, jid := range []string{"40722222222@s.whatsapp.net", "55555@lid"} {
		tl, err := s.Timeline(ctx, jid, now)
		if err != nil {
			t.Fatal(err)
		}
		if tl.JID != "40722222222@s.whatsapp.net" || tl.LID != "55555@lid" || tl.Name != "Bogdan Ionescu" || tl.Phone != "+40722222222" {
			t.Fatalf("%s: who = %+v", jid, tl)
		}
		// His @lid chat counts with his number chat.
		is("first direct", tl.FirstDirect, time.Date(2025, 12, 20, 12, 0, 0, 0, time.UTC))
		is("last direct", tl.LastDirect, at(24, 12))
		if tl.DirectMine != 3 || tl.DirectTheirs != 3 || tl.Owe != OweYou {
			t.Errorf("direct = %d mine, %d theirs, owe %q", tl.DirectMine, tl.DirectTheirs, tl.Owe)
		}
		// You answered his 13 Nov message in a day; he answered yours in a
		// day and in two (from his @lid chat): median a day and a half.
		if tl.MyMedianReply != 86400 || tl.MyReplies != 1 || tl.TheirMedianReply != 129600 || tl.TheirReplies != 2 {
			t.Errorf("reply times = mine %d over %d, theirs %d over %d", tl.MyMedianReply, tl.MyReplies, tl.TheirMedianReply, tl.TheirReplies)
		}
		if tl.LastMine == nil || tl.LastMine.Text != "Spune-mi pana vineri" || tl.LastTheirs == nil || tl.LastTheirs.Text != "Bine, vin" {
			t.Errorf("last each way = %+v / %+v", tl.LastMine, tl.LastTheirs)
		}
		// December 2025 is 13 months ago: outside the months.
		var sum int64
		for _, m := range tl.Months {
			sum += m.Mine + m.Theirs
		}
		if len(tl.Months) != 12 || tl.Months[0].Month != "2026-01" || tl.Months[11] != (MonthCount{"2026-12", 0, 0}) ||
			tl.Months[10] != (MonthCount{"2026-11", 2, 3}) || sum != 5 {
			t.Errorf("months = %+v", tl.Months)
		}
		is("first together", tl.FirstTogether, at(21, 12))
		is("last together", tl.LastTogether, at(22, 15))
		if len(tl.Groups) != 2 {
			t.Fatalf("groups = %+v", tl.Groups)
		}
		g := tl.Groups[0]
		if g.Group.Name != "Survival Week 2027" || g.Messages != 5 || tl.Groups[1].Group.Name != "Forbes Family" || tl.Groups[1].Messages != 0 || tl.Groups[1].Last != nil {
			t.Errorf("groups = %+v", tl.Groups)
		}
		is("his last in Survival", g.Last, at(23, 13))
		is("your last in Survival", g.MyLast, at(22, 15))
		is("your last in Forbes", tl.Groups[1].MyLast, at(9, 12))
		// He quoted you twice in Survival and once in private; you quoted him once.
		if r := tl.RepliesFromThem; r == nil || r.Count != 3 || !r.Last.Equal(at(24, 12)) {
			t.Errorf("replies from him = %+v", r)
		}
		if r := tl.RepliesToThem; r == nil || r.Count != 1 || !r.Last.Equal(at(22, 15)) {
			t.Errorf("replies to him = %+v", r)
		}
		if m := tl.Mentions; m == nil || m.Count != 1 || !m.Last.Equal(at(21, 12)) {
			t.Errorf("mentions = %+v", m)
		}
	}

	// Dana: no direct chat; by @lid in one group and by number in the other.
	tl, err := s.Timeline(ctx, "99999@lid", now)
	if err != nil {
		t.Fatal(err)
	}
	if tl.JID != "40744444444@s.whatsapp.net" || tl.LID != "99999@lid" || tl.FirstDirect != nil || tl.Owe != "" ||
		len(tl.Months) != 12 || len(tl.Groups) != 2 || tl.Groups[0].Messages != 1 || tl.RepliesFromThem == nil || tl.RepliesFromThem.Count != 0 {
		t.Fatalf("Dana = %+v", tl)
	}

	// The plain fixture: no quotes, no you; still a page.
	plain := open(t)
	tl, err = plain.Timeline(ctx, "40711111111@s.whatsapp.net", now)
	if err != nil {
		t.Fatal(err)
	}
	if tl.Name != "Ana Pop" || tl.DirectTheirs != 1 || tl.Owe != OweYou || tl.RepliesFromThem != nil || tl.Mentions != nil || len(tl.Groups) != 2 {
		t.Fatalf("plain Ana = %+v", tl)
	}
	if !strings.HasPrefix(tl.LastTheirs.Text, "Vin cu copiii") {
		t.Fatalf("plain Ana last = %+v", tl.LastTheirs)
	}
}
