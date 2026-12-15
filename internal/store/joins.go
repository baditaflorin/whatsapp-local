package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// What a group event did to a member, as GroupEvents names it.
const (
	EventJoinedLink    = "joined by link"
	EventAdded         = "added"
	EventLeft          = "left"
	EventRemoved       = "removed"
	EventNumberChanged = "changed number"
)

// eventAddedYou is the event type of "someone added you": its ZTOJID is you.
const eventAddedYou = 12

// eventKind names a group event (ZWAMESSAGE row with ZMESSAGETYPE 6) by its
// ZGROUPEVENTTYPE, or "" for a type wa does not decode. Read from WhatsApp
// 26.45, where ZGROUPMEMBER is always the member the event is about and ZTEXT
// may name a second person:
//
//	 2 added: ZTEXT is who added them (an admin, mostly), or empty
//	 3 left: the member is inactive afterwards
//	 7 removed: ZTEXT is the admin who removed them
//	 9 changed number: ZGROUPMEMBER is the old id, ZTEXT the new one, a
//	   different number; the event is in every group the person is in
//	15 joined by link: they write only after it
//
// Ordinary messages carry ZGROUPEVENTTYPE 2 too, so the type means nothing
// without ZMESSAGETYPE 6. Type 12 is about you (see eventAddedYou); 1 and 4
// look like subject and photo changes; the rest are rare and not decoded.
func eventKind(typ int64) string {
	switch typ {
	case 2:
		return EventAdded
	case 3:
		return EventLeft
	case 7:
		return EventRemoved
	case 9:
		return EventNumberChanged
	case 15:
		return EventJoinedLink
	}
	return ""
}

// GroupEvent is one change to a group's members.
type GroupEvent struct {
	Time     *time.Time `json:"time"`
	Group    string     `json:"group"`
	GroupJID string     `json:"group_jid"`
	What     string     `json:"what"` // one of the Event* names, or "other (type N)"
	Type     int64      `json:"type"` // ZGROUPEVENTTYPE
	JID      string     `json:"jid,omitempty"`
	Name     string     `json:"name,omitempty"`
	Phone    string     `json:"phone,omitempty"`
	By       string     `json:"by,omitempty"` // who added or removed them ("you" for you)
	ByJID    string     `json:"by_jid,omitempty"`
	OldPhone string     `json:"old_phone,omitempty"` // their number before a number change
	// DirectMessages counts your direct messages with them ever, both ways,
	// under their number and their @lid; 0 means you never talked directly.
	DirectMessages int64 `json:"direct_messages"`
	// SharedGroups is how many groups they are an active member of now.
	SharedGroups int64 `json:"shared_groups"`
}

// EventFilter narrows GroupEvents.
type EventFilter struct {
	ChatID int64     // 0 is every group
	Since  time.Time // from this time on
	Until  time.Time // before this time; zero is now
	Other  bool      // also list the events wa does not decode, as "other (type N)"
}

// Joins is what GroupEvents found.
type Joins struct {
	Events []GroupEvent `json:"events"` // newest first
	// NotDecoded counts the events in the window whose type wa does not
	// decode, by type; they are in Events only when EventFilter.Other is set.
	NotDecoded map[int64]int `json:"not_decoded,omitempty"`
	// AboutYou counts the events about you, never listed: someone added you,
	// or you joined or left.
	AboutYou int `json:"about_you,omitempty"`
}

// GroupEvents lists who joined, was added, left, was removed or changed
// number in your groups, newest first, with how much you talk to each person.
func (s *Store) GroupEvents(ctx context.Context, f EventFilter) (Joins, error) {
	const t = "main.ZWAMESSAGE"
	if !s.has(t, "ZGROUPEVENTTYPE") || !s.has(t, "ZMESSAGETYPE") || !s.has(t, "ZGROUPMEMBER") || !s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") {
		return Joins{}, errors.New("this snapshot has no group events (ZWAMESSAGE.ZGROUPEVENTTYPE)")
	}
	q := fmt.Sprintf(`SELECT m.ZMESSAGEDATE, cs.ZCONTACTJID, coalesce(%s, ''), coalesce(m.ZGROUPEVENTTYPE, 0),
			coalesce(gm.ZMEMBERJID, ''), coalesce(%s, '')
		FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		LEFT JOIN ZWAGROUPMEMBER gm ON gm.Z_PK = m.ZGROUPMEMBER
		WHERE m.ZMESSAGETYPE = 6 AND cs.ZCONTACTJID LIKE '%%@g.us' AND m.ZMESSAGEDATE >= ?`,
		s.col("cs", "main.ZWACHATSESSION", "ZPARTNERNAME"), s.col("m", t, "ZTEXT"))
	args := []any{toApple(f.Since)}
	if !f.Until.IsZero() {
		q += " AND m.ZMESSAGEDATE < ?"
		args = append(args, toApple(f.Until))
	}
	if f.ChatID != 0 {
		q += " AND m.ZCHATSESSION = ?"
		args = append(args, f.ChatID)
	}
	q += " ORDER BY m.ZMESSAGEDATE DESC, m.Z_PK DESC"
	rows, err := s.conn.QueryContext(ctx, q, args...)
	if err != nil {
		return Joins{}, err
	}
	type raw struct {
		when                      *time.Time
		group, name, member, text string
		typ                       int64
	}
	var raws []raw
	jids := map[string]bool{}
	for rows.Next() {
		var r raw
		var when sql.NullFloat64
		if err := rows.Scan(&when, &r.group, &r.name, &r.typ, &r.member, &r.text); err != nil {
			rows.Close()
			return Joins{}, err
		}
		r.when = fromApple(when)
		// ZTEXT is read only when it is one person's JID; a subject or any
		// other text is dropped here.
		if KindOf(r.text) != KindPerson || strings.ContainsAny(r.text, " ,\n") {
			r.text = ""
		}
		jids[r.member], jids[r.text] = true, true
		raws = append(raws, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Joins{}, err
	}
	names, err := s.namesOf(ctx, jids)
	if err != nil {
		return Joins{}, err
	}
	direct, err := s.directByPerson(ctx, time.Time{})
	if err != nil {
		return Joins{}, err
	}
	groups, err := s.groupsByPerson(ctx)
	if err != nil {
		return Joins{}, err
	}

	out := Joins{NotDecoded: map[int64]int{}}
	for _, r := range raws {
		what := eventKind(r.typ)
		person, other := r.member, r.text
		if what == EventNumberChanged {
			person, other = r.text, r.member
		}
		canon := names[person].canon
		if r.typ == eventAddedYou || (s.me != "" && canon == s.me) {
			out.AboutYou++
			continue
		}
		if what == "" {
			out.NotDecoded[r.typ]++
			if !f.Other {
				continue
			}
			what = fmt.Sprintf("other (type %d)", r.typ)
		}
		e := GroupEvent{Time: r.when, Group: r.name, GroupJID: r.group, What: what, Type: r.typ,
			JID: canon, Name: names[person].name, Phone: Phone(canon),
			DirectMessages: direct[canon].ever, SharedGroups: groups[canon]}
		switch {
		case other == "":
		case what == EventNumberChanged:
			e.OldPhone = Phone(names[other].canon)
		default:
			e.ByJID = names[other].canon
			e.By = firstNonEmpty(names[other].name, Phone(e.ByJID), e.ByJID)
			if s.me != "" && e.ByJID == s.me {
				e.By = "you"
			}
		}
		out.Events = append(out.Events, e)
	}
	if len(out.NotDecoded) == 0 {
		out.NotDecoded = nil
	}
	return out, nil
}

// directTally is what your direct chats with one person hold: written messages
// both ways, group events and system notices left out.
type directTally struct {
	since int64      // messages since the date asked
	ever  int64      // messages ever
	last  *time.Time // the newest message
}

// directByPerson sums your direct chats by person, a chat under their @lid
// and one under their number together, keyed by canonical JID.
func (s *Store) directByPerson(ctx context.Context, since time.Time) (map[string]directTally, error) {
	out := map[string]directTally{}
	if !s.has("main.ZWAMESSAGE", "ZMESSAGEDATE") {
		return out, nil
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT coalesce(a.canon, cs.ZCONTACTJID),
			sum(CASE WHEN m.ZMESSAGEDATE >= ? THEN 1 ELSE 0 END), count(*), max(m.ZMESSAGEDATE)
		FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		LEFT JOIN alias a ON a.alias = cs.ZCONTACTJID
		WHERE (cs.ZCONTACTJID LIKE '%@s.whatsapp.net' OR cs.ZCONTACTJID LIKE '%@lid') AND `+s.writtenCond("m")+`
		GROUP BY 1`, toApple(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var d directTally
		var last sql.NullFloat64
		if err := rows.Scan(&k, &d.since, &d.ever, &last); err != nil {
			return nil, err
		}
		d.last = fromApple(last)
		out[k] = d
	}
	return out, rows.Err()
}

// groupsByPerson counts the groups each person is an active member of, a
// membership by number and one by @lid as the same person.
func (s *Store) groupsByPerson(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{}
	if !s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") || !s.has("main.ZWAGROUPMEMBER", "ZCHATSESSION") {
		return out, nil
	}
	active := ""
	if s.has("main.ZWAGROUPMEMBER", "ZISACTIVE") {
		active = "WHERE gm.ZISACTIVE = 1"
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT coalesce(a.canon, gm.ZMEMBERJID), count(DISTINCT gm.ZCHATSESSION)
		FROM ZWAGROUPMEMBER gm LEFT JOIN alias a ON a.alias = gm.ZMEMBERJID `+active+` GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// writtenCond is an SQL condition on the message alias a: a message someone
// wrote, not a group event or a system notice.
func (s *Store) writtenCond(a string) string {
	if !s.has("main.ZWAMESSAGE", "ZMESSAGETYPE") {
		return "1 = 1"
	}
	return "coalesce(" + a + ".ZMESSAGETYPE, 0) NOT IN " + notWritten
}
