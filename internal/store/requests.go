package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// eventJoinRequest is the ZGROUPEVENTTYPE of the notice WhatsApp writes into
// a group when someone asks to join it and an admin has to let them in.
// Read from a real WhatsApp 26.45 database, not from documentation: a
// ZMESSAGETYPE 6 row with a fixed 100-character text that speaks of a
// request, ZGROUPMEMBER the person asking (an inactive member row, with no
// other event), and no one else named. It is the only event type whose text
// does. WhatsApp writes it only when the notice reaches this Mac: requests
// that came before it was linked, or while WhatsApp Desktop was closed for
// good, are on WhatsApp's servers and in the group's "Pending requests"
// screen, but not in the snapshot.
const eventJoinRequest = 38

// JoinRequest is someone who asked to join a group and, as far as the
// snapshot shows, has not been let in.
type JoinRequest struct {
	Time     *time.Time `json:"requested"` // their newest request
	Group    string     `json:"group"`
	GroupJID string     `json:"group_jid"`
	JID      string     `json:"jid"` // canonical: their number's JID when it is known
	Name     string     `json:"name,omitempty"`
	Phone    string     `json:"phone,omitempty"`
	// Asked is how many request notices came since their last other event
	// (a person who asks again after being turned away counts each time).
	Asked int `json:"asked"`
	// DirectMessages counts your direct messages with them ever, both ways.
	DirectMessages int64 `json:"direct_messages"`
	// SharedGroups is how many groups they are an active member of now.
	SharedGroups int64 `json:"shared_groups"`
}

// RequestFilter narrows JoinRequests.
type RequestFilter struct {
	ChatID int64     // 0 is every group
	Since  time.Time // requests from this time on
}

// JoinRequests lists the people who asked to join your groups and were not
// let in since, oldest request first. Someone is still waiting when their
// request is the last thing the group wrote about them (added, joined by
// link, left and removed end it) and they are not an active member now. A
// request somebody turned down leaves no trace, so it stays here until it
// falls out of Since: mark it with wa done.
func (s *Store) JoinRequests(ctx context.Context, f RequestFilter) ([]JoinRequest, error) {
	const t = "main.ZWAMESSAGE"
	if !s.has(t, "ZGROUPEVENTTYPE") || !s.has(t, "ZMESSAGETYPE") || !s.has(t, "ZGROUPMEMBER") || !s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") {
		return nil, errors.New("this snapshot has no group events (ZWAMESSAGE.ZGROUPEVENTTYPE)")
	}
	q := fmt.Sprintf(`SELECT m.ZMESSAGEDATE, m.ZCHATSESSION, cs.ZCONTACTJID, coalesce(%s, ''),
			coalesce(m.ZGROUPEVENTTYPE, 0), coalesce(gm.ZMEMBERJID, '')
		FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		LEFT JOIN ZWAGROUPMEMBER gm ON gm.Z_PK = m.ZGROUPMEMBER
		WHERE m.ZMESSAGETYPE = 6 AND cs.ZCONTACTJID LIKE '%%@g.us' AND m.ZGROUPEVENTTYPE IN (%d, 2, 3, 7, 15)
			AND m.ZMESSAGEDATE >= ?`, s.col("cs", "main.ZWACHATSESSION", "ZPARTNERNAME"), eventJoinRequest)
	args := []any{toApple(f.Since)}
	if f.ChatID != 0 {
		q += " AND m.ZCHATSESSION = ?"
		args = append(args, f.ChatID)
	}
	q += " ORDER BY m.ZMESSAGEDATE, m.Z_PK"
	rows, err := s.conn.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	type pending struct {
		when         *time.Time
		group, jid   string
		member       string
		asked        int
		stillWaiting bool
	}
	state := map[memberKey]*pending{}
	var order []memberKey
	for rows.Next() {
		var when sql.NullFloat64
		var chat, typ int64
		var gjid, gname, member string
		if err := rows.Scan(&when, &chat, &gjid, &gname, &typ, &member); err != nil {
			rows.Close()
			return nil, err
		}
		if member == "" {
			continue
		}
		k := memberKey{chat, s.Canon(ctx, member)}
		p := state[k]
		if p == nil {
			p = &pending{group: gname, jid: gjid, member: member}
			state[k] = p
			order = append(order, k)
		}
		if typ == eventJoinRequest {
			p.when, p.stillWaiting = fromApple(when), true
			p.asked++
		} else {
			p.stillWaiting, p.asked = false, 0 // let in, left or removed: the request is over
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	active, err := s.activeMembers(ctx)
	if err != nil {
		return nil, err
	}
	waiting := map[memberKey]bool{}
	jids := map[string]bool{}
	for _, k := range order {
		if p := state[k]; p.stillWaiting && !active[k] && !(s.me != "" && k.person == s.me) {
			waiting[k] = true
			jids[p.member], jids[k.person] = true, true
		}
	}
	names, err := s.namesOf(ctx, jids)
	if err != nil {
		return nil, err
	}
	direct, err := s.directByPerson(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	groups, err := s.groupsByPerson(ctx)
	if err != nil {
		return nil, err
	}
	var out []JoinRequest
	for _, k := range order {
		if !waiting[k] {
			continue
		}
		p := state[k]
		out = append(out, JoinRequest{Time: p.when, Group: p.group, GroupJID: p.jid, JID: k.person,
			Name: firstNonEmpty(names[p.member].name, names[k.person].name), Phone: Phone(k.person), Asked: p.asked,
			DirectMessages: direct[k.person].ever, SharedGroups: groups[k.person]})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Time, out[j].Time
		switch {
		case a == nil || b == nil:
			return a != nil
		}
		return a.Before(*b)
	})
	return out, nil
}

// memberKey is one person in one group: the group's chat session and the
// person's canonical JID.
type memberKey struct {
	chat   int64
	person string
}

// activeMembers is every (group, person) that is an active member now, a
// membership by number and one by @lid as the same person. Without the
// ZISACTIVE column nobody counts as active, and the last event decides.
func (s *Store) activeMembers(ctx context.Context) (map[memberKey]bool, error) {
	out := map[memberKey]bool{}
	if !s.has("main.ZWAGROUPMEMBER", "ZISACTIVE") || !s.has("main.ZWAGROUPMEMBER", "ZCHATSESSION") {
		return out, nil
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT DISTINCT gm.ZCHATSESSION, coalesce(a.canon, gm.ZMEMBERJID)
		FROM ZWAGROUPMEMBER gm LEFT JOIN alias a ON a.alias = gm.ZMEMBERJID
		WHERE gm.ZISACTIVE = 1 AND gm.ZMEMBERJID IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k memberKey
		if err := rows.Scan(&k.chat, &k.person); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// Exchange is what you and one person wrote to each other directly since a
// time: your first message, their first answer to it and the links in their
// answers.
type Exchange struct {
	YouWrote  *time.Time `json:"you_wrote,omitempty"`  // your first message since
	TheyWrote *time.Time `json:"they_wrote,omitempty"` // their first message after yours
	// Links are the web links in what they wrote after your first message,
	// oldest first.
	Links []string `json:"links,omitempty"`
	// TheirLast is their newest message since the time asked, whether or
	// not you wrote before it.
	TheirLast *time.Time `json:"their_last,omitempty"`
}

var linkRE = regexp.MustCompile(`(?i)\b(?:https?://|www\.)[^\s<>"']+`)

// ExchangeSince reads your direct chats with a person (under their number
// and their @lid) from a time on. Group events and system notices are not
// messages.
func (s *Store) ExchangeSince(ctx context.Context, jid string, since time.Time) (Exchange, error) {
	const tbl = "main.ZWAMESSAGE"
	var ex Exchange
	if !s.has(tbl, "ZISFROMME") || !s.has(tbl, "ZMESSAGEDATE") || !s.has(tbl, "ZTEXT") {
		return ex, errors.New("this snapshot does not say who wrote a message (ZWAMESSAGE.ZISFROMME)")
	}
	rows, err := s.conn.QueryContext(ctx, `WITH c AS (SELECT coalesce((SELECT canon FROM alias WHERE alias = ?1), ?1) AS canon),
			ids AS (SELECT ?1 AS jid UNION SELECT canon FROM c UNION SELECT alias FROM alias, c WHERE alias.canon = c.canon)
		SELECT m.ZMESSAGEDATE, coalesce(m.ZISFROMME, 0), coalesce(m.ZTEXT, '')
		FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		WHERE cs.ZCONTACTJID IN (SELECT jid FROM ids) AND m.ZMESSAGEDATE > ?2 AND `+s.written()+`
		ORDER BY m.ZMESSAGEDATE, m.Z_PK LIMIT 2000`, jid, toApple(since))
	if err != nil {
		return ex, err
	}
	defer rows.Close()
	for rows.Next() {
		var when sql.NullFloat64
		var mine int64
		var text string
		if err := rows.Scan(&when, &mine, &text); err != nil {
			return ex, err
		}
		at := fromApple(when)
		if mine == 0 {
			ex.TheirLast = at
		}
		switch {
		case mine != 0 && ex.YouWrote == nil:
			ex.YouWrote = at
		case mine == 0 && ex.YouWrote != nil:
			if ex.TheyWrote == nil {
				ex.TheyWrote = at
			}
			for _, l := range linkRE.FindAllString(text, -1) {
				ex.Links = append(ex.Links, strings.TrimRight(l, ".,;:!?)"))
			}
		}
	}
	return ex, rows.Err()
}
