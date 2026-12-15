package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Who owes the next message in a direct chat (Timeline.Owe).
const (
	OweYou  = "you"  // they wrote last: you owe them an answer
	OweThem = "them" // you wrote last: they owe you one
)

// Tally is how many times something happened and when it last did.
type Tally struct {
	Count int64      `json:"count"`
	Last  *time.Time `json:"last,omitempty"`
}

// MonthCount is one month of a direct chat.
type MonthCount struct {
	Month  string `json:"month"` // 2026-11
	Mine   int64  `json:"mine"`
	Theirs int64  `json:"theirs"`
}

// SharedGroup is a group someone is in with you, and how they write there.
type SharedGroup struct {
	Group    Chat       `json:"group"` // LastMessage is the group's last activity
	Messages int64      `json:"their_messages"`
	Last     *time.Time `json:"their_last,omitempty"`
	MyLast   *time.Time `json:"my_last,omitempty"`
}

// Timeline is one page about you and one person.
type Timeline struct {
	JID   string `json:"jid"`
	LID   string `json:"lid,omitempty"`
	Name  string `json:"name"`
	Phone string `json:"phone,omitempty"`

	// The direct chat, under their number and their @lid together. Only
	// written messages count, not system notices.
	FirstDirect  *time.Time `json:"first_direct,omitempty"`
	LastDirect   *time.Time `json:"last_direct,omitempty"`
	DirectMine   int64      `json:"direct_mine"`
	DirectTheirs int64      `json:"direct_theirs"`
	LastMine     *Message   `json:"last_mine,omitempty"`
	LastTheirs   *Message   `json:"last_theirs,omitempty"`
	Owe          string     `json:"owe,omitempty"` // OweYou, OweThem, or "" without a direct message
	// Median reply times in the direct chat, in seconds, over MyReplies and
	// TheirReplies answers: each time the writer changes, the time since the
	// other side's last message is the new writer's reply time.
	MyMedianReply    int64        `json:"my_median_reply_seconds,omitempty"`
	TheirMedianReply int64        `json:"their_median_reply_seconds,omitempty"`
	MyReplies        int          `json:"my_replies"`
	TheirReplies     int          `json:"their_replies"`
	Months           []MonthCount `json:"months"` // the last 12 months, oldest first

	// FirstTogether and LastTogether are the first and the last day you
	// both wrote in the same group, one you both are or were in.
	FirstTogether *time.Time    `json:"first_together,omitempty"`
	LastTogether  *time.Time    `json:"last_together,omitempty"`
	Groups        []SharedGroup `json:"groups"` // groups they are in now, their latest first

	// Quoted Replies between you, in any chat; nil when the snapshot has no
	// quote data. Mentions are their @mentions of you; nil when the
	// snapshot does not show which member is you.
	RepliesToThem   *Tally `json:"replies_to_them,omitempty"`
	RepliesFromThem *Tally `json:"replies_from_them,omitempty"`
	Mentions        *Tally `json:"mentions_of_you,omitempty"`
}

// Timeline gathers everything between you and one person: the direct chat,
// the groups you share, Replies and @mentions. jid is their number JID or
// @lid; both ids count as them. now sets the last 12 months.
func (s *Store) Timeline(ctx context.Context, jid string, now time.Time) (Timeline, error) {
	canon := s.Canon(ctx, jid)
	tl := Timeline{JID: canon, Name: s.NameOf(ctx, canon), Phone: Phone(canon), Months: lastMonths(now, 12)}
	if lids, err := s.strings(ctx, "SELECT lid FROM lid2pn WHERE pn = ? ORDER BY lid LIMIT 1", canon); err == nil && len(lids) > 0 {
		tl.LID = lids[0]
	}
	if KindOf(canon) == KindPerson && strings.HasSuffix(canon, "@lid") {
		tl.LID = canon
	}
	ids, err := s.strings(ctx, "SELECT ?1 UNION SELECT alias FROM alias WHERE canon = ?1", canon)
	if err != nil {
		return tl, err
	}
	them := map[string]bool{}
	for _, id := range ids {
		them[id] = true
	}
	if err := s.timelineDirect(ctx, &tl, them, now); err != nil {
		return tl, err
	}
	if err := s.timelineTogether(ctx, &tl, ids, now); err != nil {
		return tl, err
	}
	if err := s.timelineGroups(ctx, &tl, them); err != nil {
		return tl, err
	}

	if s.has("main.ZWAMESSAGE", "ZMEDIAITEM") && s.has("main.ZWAMESSAGE", "ZSTANZAID") && s.has("main.ZWAMEDIAITEM", "ZMETADATA") {
		ts, err := s.Replies(ctx, ReplyFilter{})
		if err != nil {
			return tl, err
		}
		tl.RepliesToThem, tl.RepliesFromThem = &Tally{}, &Tally{}
		for _, t := range ts {
			for _, r := range t.Replies {
				switch {
				case t.Message.FromMe && !r.FromMe && them[r.SenderJID]:
					tl.RepliesFromThem.add(r.Time)
				case !t.Message.FromMe && them[t.Message.SenderJID] && r.FromMe:
					tl.RepliesToThem.add(r.Time)
				}
			}
		}
	}
	if s.me != "" && s.has("main.ZWAMESSAGE", "ZTEXT") && s.has("main.ZWAMESSAGE", "ZISFROMME") {
		ms, err := s.Mentions(ctx, MessageFilter{})
		if err != nil {
			return tl, err
		}
		tl.Mentions = &Tally{}
		for _, m := range ms {
			if them[m.SenderJID] {
				tl.Mentions.add(m.Time)
			}
		}
	}
	return tl, nil
}

func (t *Tally) add(when *time.Time) {
	t.Count++
	if after(when, t.Last) {
		t.Last = when
	}
}

// lastMonths is n empty months that end with now's month, oldest first.
func lastMonths(now time.Time, n int) []MonthCount {
	start := time.Date(now.Year(), now.Month()-time.Month(n-1), 1, 0, 0, 0, 0, now.Location())
	out := make([]MonthCount, n)
	for i := range out {
		out[i].Month = start.AddDate(0, i, 0).Format("2006-01")
	}
	return out
}

// timelineDirect reads the direct chats with them, under every id they have.
func (s *Store) timelineDirect(ctx context.Context, tl *Timeline, them map[string]bool, now time.Time) error {
	if !s.has("main.ZWAMESSAGE", "ZISFROMME") || !s.has("main.ZWAMESSAGE", "ZMESSAGEDATE") {
		return nil
	}
	var chats []any
	all, err := s.Chats(ctx, ChatFilter{Kind: KindPerson})
	if err != nil {
		return err
	}
	for _, c := range all {
		if them[c.JID] {
			chats = append(chats, c.ID)
		}
	}
	if len(chats) == 0 {
		return nil
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT m.Z_PK, m.ZMESSAGEDATE, coalesce(m.ZISFROMME, 0) FROM ZWAMESSAGE m
		WHERE m.ZCHATSESSION IN (`+strings.TrimSuffix(strings.Repeat("?,", len(chats)), ",")+`) AND m.ZMESSAGEDATE IS NOT NULL AND `+s.writtenCond("m")+`
		ORDER BY m.ZMESSAGEDATE, m.Z_PK`, chats...)
	if err != nil {
		return err
	}
	type said struct {
		id     int64
		at     time.Time
		fromMe bool
	}
	var ms []said
	for rows.Next() {
		var m said
		var when sql.NullFloat64
		var fromMe int64
		if err := rows.Scan(&m.id, &when, &fromMe); err != nil {
			rows.Close()
			return err
		}
		t := fromApple(when)
		if t == nil {
			continue
		}
		m.at, m.fromMe = *t, fromMe != 0
		ms = append(ms, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ms) == 0 {
		return err
	}

	first, last := ms[0].at, ms[len(ms)-1].at
	tl.FirstDirect, tl.LastDirect = &first, &last
	tl.Owe = OweYou
	if ms[len(ms)-1].fromMe {
		tl.Owe = OweThem
	}
	month := map[string]int{}
	for i, m := range tl.Months {
		month[m.Month] = i
	}
	var mine, theirs []time.Duration
	var lastMine, lastTheirs int64
	for i, m := range ms {
		if m.fromMe {
			tl.DirectMine++
			lastMine = m.id
		} else {
			tl.DirectTheirs++
			lastTheirs = m.id
		}
		if j, ok := month[m.at.In(now.Location()).Format("2006-01")]; ok {
			if m.fromMe {
				tl.Months[j].Mine++
			} else {
				tl.Months[j].Theirs++
			}
		}
		if i > 0 && m.fromMe != ms[i-1].fromMe {
			gap := m.at.Sub(ms[i-1].at)
			if m.fromMe {
				mine = append(mine, gap)
			} else {
				theirs = append(theirs, gap)
			}
		}
	}
	tl.MyReplies, tl.TheirReplies = len(mine), len(theirs)
	tl.MyMedianReply, tl.TheirMedianReply = int64(medianDuration(mine)/time.Second), int64(medianDuration(theirs)/time.Second)
	var want []int64
	for _, id := range []int64{lastMine, lastTheirs} {
		if id != 0 {
			want = append(want, id)
		}
	}
	got, err := s.messagesByID(ctx, want)
	if err != nil {
		return err
	}
	if m, ok := got[lastMine]; ok && lastMine != 0 {
		tl.LastMine = &m
	}
	if m, ok := got[lastTheirs]; ok && lastTheirs != 0 {
		tl.LastTheirs = &m
	}
	return nil
}

// medianDuration is the middle duration, the mean of the two middle ones for an even
// count, and 0 for none.
func medianDuration(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// timelineTogether finds the first and the last day on which you and they
// both wrote in the same group, in any group they have a member row in.
func (s *Store) timelineTogether(ctx context.Context, tl *Timeline, ids []string, now time.Time) error {
	if !s.has("main.ZWAMESSAGE", "ZGROUPMEMBER") || !s.has("main.ZWAMESSAGE", "ZISFROMME") || !s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") || len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.conn.QueryContext(ctx, fmt.Sprintf(`WITH gm AS (SELECT Z_PK, ZCHATSESSION FROM ZWAGROUPMEMBER WHERE ZMEMBERJID IN (%s))
		SELECT m.ZCHATSESSION, m.ZMESSAGEDATE, coalesce(m.ZISFROMME, 0) FROM ZWAMESSAGE m
		WHERE m.ZCHATSESSION IN (SELECT ZCHATSESSION FROM gm) AND m.ZMESSAGEDATE IS NOT NULL AND %s
			AND (m.ZISFROMME = 1 OR m.ZGROUPMEMBER IN (SELECT Z_PK FROM gm))`,
		strings.TrimSuffix(strings.Repeat("?,", len(ids)), ","), s.writtenCond("m")), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	type day struct {
		chat int64
		date string
	}
	type seen struct {
		mine, theirs bool
		first, last  time.Time
	}
	days := map[day]*seen{}
	for rows.Next() {
		var chat, fromMe int64
		var when sql.NullFloat64
		if err := rows.Scan(&chat, &when, &fromMe); err != nil {
			return err
		}
		t := fromApple(when)
		if t == nil {
			continue
		}
		k := day{chat, t.In(now.Location()).Format("2006-01-02")}
		d := days[k]
		if d == nil {
			d = &seen{first: *t, last: *t}
			days[k] = d
		}
		if fromMe != 0 {
			d.mine = true
		} else {
			d.theirs = true
		}
		if t.Before(d.first) {
			d.first = *t
		}
		if t.After(d.last) {
			d.last = *t
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range days {
		if !d.mine || !d.theirs {
			continue
		}
		if tl.FirstTogether == nil || d.first.Before(*tl.FirstTogether) {
			f := d.first
			tl.FirstTogether = &f
		}
		if tl.LastTogether == nil || d.last.After(*tl.LastTogether) {
			l := d.last
			tl.LastTogether = &l
		}
	}
	return nil
}

// timelineGroups lists the groups they are an active member of, with their
// and your messages there.
func (s *Store) timelineGroups(ctx context.Context, tl *Timeline, them map[string]bool) error {
	gs, err := s.GroupsOf(ctx, tl.JID)
	if err != nil {
		return err
	}
	tl.Groups = []SharedGroup{}
	for _, g := range gs {
		sg := SharedGroup{Group: g}
		if as, err := s.Activity(ctx, g, time.Time{}); err == nil {
			for _, a := range as {
				switch {
				case a.Me:
					sg.MyLast = a.Last
				case them[a.JID] || (a.Phone != "" && a.Phone == tl.Phone):
					sg.Messages += a.Messages
					if after(a.Last, sg.Last) {
						sg.Last = a.Last
					}
				}
			}
		}
		tl.Groups = append(tl.Groups, sg)
	}
	sort.SliceStable(tl.Groups, func(i, j int) bool {
		a, b := tl.Groups[i], tl.Groups[j]
		if !sameTime(a.Last, b.Last) {
			return after(a.Last, b.Last)
		}
		return after(a.Group.LastMessage, b.Group.LastMessage)
	})
	return nil
}
