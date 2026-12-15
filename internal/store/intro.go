package store

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"
)

// Connector is someone who shares a group with a person you want to meet.
type Connector struct {
	JID   string `json:"jid"`
	Name  string `json:"name"`
	Phone string `json:"phone,omitempty"`
	// Groups are the groups they share with the person, the most recently
	// active first.
	Groups []string `json:"groups"`
	// WritesIn is how many of those groups they wrote in during the last
	// 365 days.
	WritesIn int `json:"writes_in"`
	// DirectMessages are your direct messages with them in the last 365
	// days, both ways, under their number and their @lid together.
	DirectMessages int64      `json:"direct_messages_365d"`
	LastTalked     *time.Time `json:"last_talked,omitempty"` // your last direct message, either way
	Score          float64    `json:"score"`
}

// IntroScore ranks a connector:
//
//	(groups shared with the person + those of them the connector wrote in
//	during the last 365 days) × (1 + log2(1 + your direct messages with the
//	connector in the last 365 days))
//
// so a shared group counts once, twice when the connector writes there, and
// someone you talk to often counts several times over: 1 message doubles
// the weight, 7 make it 4×, 1000 about 11×.
func IntroScore(groups, writesIn int, direct int64) float64 {
	return float64(groups+writesIn) * (1 + math.Log2(1+float64(direct)))
}

// Intro lists the people who could introduce you to someone: the active
// members of the groups that person is in, without you and without them,
// best IntroScore first. Every group in the snapshot is one you are in.
func (s *Store) Intro(ctx context.Context, jid string, now time.Time) ([]Connector, error) {
	canon := s.Canon(ctx, jid)
	groups, err := s.GroupsOf(ctx, canon)
	if err != nil || len(groups) == 0 {
		return nil, err
	}
	yearAgo := now.AddDate(0, 0, -365)
	writers, err := s.writersIn(ctx, groups, yearAgo)
	if err != nil {
		return nil, err
	}
	talk, err := s.directByPerson(ctx, yearAgo)
	if err != nil {
		return nil, err
	}

	byKey := map[string]*Connector{}
	in := map[string]bool{} // connector key + "|" + group JID
	var order []string
	for _, g := range groups {
		ms, err := s.Members(ctx, g, false)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			k := canonOf(m)
			if m.Me || k == canon || (s.me != "" && k == s.me) || in[k+"|"+g.JID] {
				continue
			}
			in[k+"|"+g.JID] = true
			c := byKey[k]
			if c == nil {
				c = &Connector{JID: k, Phone: m.Phone}
				byKey[k] = c
				order = append(order, k)
			}
			if c.Name == "" {
				c.Name = m.Name
			}
			c.Groups = append(c.Groups, g.Name)
			if writers[g.ID][k] {
				c.WritesIn++
			}
		}
	}
	out := make([]Connector, 0, len(order))
	for _, k := range order {
		c := byKey[k]
		d := talk[k]
		c.DirectMessages, c.LastTalked = d.since, d.last
		c.Score = IntroScore(len(c.Groups), c.WritesIn, c.DirectMessages)
		out = append(out, *c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Score != b.Score:
			return a.Score > b.Score
		case a.DirectMessages != b.DirectMessages:
			return a.DirectMessages > b.DirectMessages
		case !sameTime(a.LastTalked, b.LastTalked):
			return after(a.LastTalked, b.LastTalked)
		}
		return nameLess(a.Name, b.Name)
	})
	return out, nil
}

// writersIn is, for each group, the people (canonical JIDs, you left out)
// who wrote there since a date.
func (s *Store) writersIn(ctx context.Context, groups []Chat, since time.Time) (map[int64]map[string]bool, error) {
	out := map[int64]map[string]bool{}
	if !s.has("main.ZWAMESSAGE", "ZGROUPMEMBER") || !s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") || len(groups) == 0 {
		return out, nil
	}
	args := []any{toApple(since)}
	for _, g := range groups {
		args = append(args, g.ID)
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT m.ZCHATSESSION, coalesce(a.canon, gm.ZMEMBERJID)
		FROM ZWAMESSAGE m
		JOIN ZWAGROUPMEMBER gm ON gm.Z_PK = m.ZGROUPMEMBER
		LEFT JOIN alias a ON a.alias = gm.ZMEMBERJID
		WHERE m.ZMESSAGEDATE >= ? AND `+s.writtenCond("m")+` AND `+s.col("m", "main.ZWAMESSAGE", "ZISFROMME")+` IS NOT 1
			AND m.ZCHATSESSION IN (`+strings.TrimSuffix(strings.Repeat("?,", len(groups)), ",")+`)
		GROUP BY 1, 2`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var chat int64
		var k string
		if err := rows.Scan(&chat, &k); err != nil {
			return nil, err
		}
		if out[chat] == nil {
			out[chat] = map[string]bool{}
		}
		out[chat][k] = true
	}
	return out, rows.Err()
}
