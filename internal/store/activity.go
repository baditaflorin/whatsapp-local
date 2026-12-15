package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"
)

// Shared is a person who is in several of the groups asked about.
type Shared struct {
	Name   string   `json:"name"`
	Phone  string   `json:"phone,omitempty"`
	JID    string   `json:"jid"`
	Groups []string `json:"groups"` // the names of their groups, in the order asked
}

// Overlap lists the people other than you who are active members of at least
// atLeast of the groups (all of them when atLeast is 0), most groups first. A
// person counts once whether a group knows them by number or by @lid.
func (s *Store) Overlap(ctx context.Context, groups []Chat, atLeast int) ([]Shared, error) {
	var unique []Chat
	seen := map[string]bool{}
	for _, g := range groups {
		if !seen[g.JID] {
			seen[g.JID] = true
			unique = append(unique, g)
		}
	}
	if atLeast <= 0 || atLeast > len(unique) {
		atLeast = len(unique)
	}
	byKey := map[string]*Shared{}
	var order []string
	for _, g := range unique {
		ms, err := s.Members(ctx, g, false)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			if m.Me {
				continue
			}
			k := canonOf(m)
			p := byKey[k]
			if p == nil {
				p = &Shared{Phone: m.Phone, JID: k}
				byKey[k] = p
				order = append(order, k)
			}
			if p.Name == "" {
				p.Name = m.Name
			}
			p.Groups = append(p.Groups, g.Name)
		}
	}
	var out []Shared
	for _, k := range order {
		if p := byKey[k]; len(p.Groups) >= atLeast {
			out = append(out, *p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if len(out[i].Groups) != len(out[j].Groups) {
			return len(out[i].Groups) > len(out[j].Groups)
		}
		return nameLess(out[i].Name, out[j].Name)
	})
	return out, nil
}

// nameLess orders names alphabetically, people without a name last.
func nameLess(a, b string) bool {
	if (a == "") != (b == "") {
		return a != ""
	}
	return strings.ToLower(a) < strings.ToLower(b)
}

// canonOf is a member's phone JID when the number is known, else their JID.
func canonOf(m Member) string {
	if m.Phone != "" {
		return strings.TrimPrefix(m.Phone, "+") + "@s.whatsapp.net"
	}
	return m.JID
}

// Activity is how much one person wrote in a group.
type Activity struct {
	Name     string     `json:"name"`
	Phone    string     `json:"phone,omitempty"`
	JID      string     `json:"jid,omitempty"`
	Messages int64      `json:"messages"`               // since the date asked, or ever
	Last     *time.Time `json:"last_message,omitempty"` // their last message ever
	Member   bool       `json:"member"`                 // still in the group
	Admin    bool       `json:"admin,omitempty"`
	Me       bool       `json:"me,omitempty"`
}

// notWritten are message types nobody typed: 6 is a group event (joined,
// left, subject changed), 10 a system notice, 59 an entry in the call log.
// In WhatsApp 26.45 types 6 and 10 are a sizeable share of a busy group's
// rows and carry the member they are about. Type 59 has no text, sits in
// direct chats (all but a handful of rows there), in both directions, and its
// event type takes two values: a call, answered or missed, not a message. Without
// it a missed call made the caller "the one who wrote last".
const notWritten = "(6, 10, 59)"

// Activity counts each member's messages in a group since a date (ever, when
// since is zero) and finds their last message. Current members who did not
// write are listed with zero; people who left only when they wrote since
// then. Most messages first.
func (s *Store) Activity(ctx context.Context, chat Chat, since time.Time) ([]Activity, error) {
	if !s.has("main.ZWAMESSAGE", "ZGROUPMEMBER") || !s.has("main.ZWAMESSAGE", "ZISFROMME") {
		return nil, errors.New("this snapshot does not say who wrote a group message (ZWAMESSAGE.ZGROUPMEMBER)")
	}
	typ := "1 = 1"
	if s.has("main.ZWAMESSAGE", "ZMESSAGETYPE") {
		typ = "coalesce(m.ZMESSAGETYPE, 0) NOT IN " + notWritten
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT CASE WHEN m.ZISFROMME = 1 THEN '' ELSE coalesce(a.canon, gm.ZMEMBERJID) END,
			sum(CASE WHEN m.ZMESSAGEDATE >= ?1 THEN 1 ELSE 0 END), max(m.ZMESSAGEDATE)
		FROM ZWAMESSAGE m
		LEFT JOIN ZWAGROUPMEMBER gm ON gm.Z_PK = m.ZGROUPMEMBER
		LEFT JOIN alias a ON a.alias = gm.ZMEMBERJID
		WHERE m.ZCHATSESSION = ?2 AND `+typ+` AND (m.ZISFROMME = 1 OR gm.ZMEMBERJID IS NOT NULL)
		GROUP BY 1`, toApple(since), chat.ID)
	if err != nil {
		return nil, err
	}
	type count struct {
		n    int64
		last *time.Time
	}
	counts := map[string]count{} // "" is you
	for rows.Next() {
		var k string
		var c count
		var last sql.NullFloat64
		if err := rows.Scan(&k, &c.n, &last); err != nil {
			rows.Close()
			return nil, err
		}
		c.last = fromApple(last)
		counts[k] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	members, err := s.Members(ctx, chat, true)
	if err != nil {
		return nil, err
	}
	var out []Activity
	done := map[string]bool{}
	for _, m := range members {
		k := canonOf(m)
		if m.Me {
			k = ""
		}
		c := counts[k]
		if done[k] || (!m.Active && c.n == 0) {
			continue
		}
		done[k] = true
		out = append(out, Activity{Name: m.Name, Phone: m.Phone, JID: m.JID, Messages: c.n, Last: c.last,
			Member: m.Active, Admin: m.Admin, Me: m.Me})
	}
	// Writers no member row names: you, when the snapshot cannot tell which
	// member you are, and anyone whose member row WhatsApp dropped.
	missing := map[string]bool{}
	for k := range counts {
		if !done[k] && k != "" {
			missing[k] = true
		}
	}
	names, err := s.namesOf(ctx, missing)
	if err != nil {
		return nil, err
	}
	for k, c := range counts {
		if done[k] || (k != "" && c.n == 0) {
			continue
		}
		a := Activity{Messages: c.n, Last: c.last}
		if k == "" {
			a.Name, a.Me, a.Member, a.JID, a.Phone = "me", true, true, s.me, Phone(s.me)
		} else {
			n := names[k]
			a.Name, a.JID, a.Phone = firstNonEmpty(n.name, Phone(n.canon), k), k, Phone(n.canon)
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Messages != b.Messages:
			return a.Messages > b.Messages
		case (a.Last == nil) != (b.Last == nil):
			return a.Last != nil
		case a.Last != nil && !a.Last.Equal(*b.Last):
			return a.Last.After(*b.Last)
		}
		return nameLess(a.Name, b.Name)
	})
	return out, nil
}
