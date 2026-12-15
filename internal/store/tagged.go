package store

// Tags are words you put in the names of your address book, like the
// "Retreat 2025" after the names of the people you met there. Tagged finds
// those people; Directs and FirstFrom say what your direct chats with them
// hold, for outreach rounds.

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Tagged lists the people whose address-book name (ZFULLNAME) matches re,
// leaving out anyone with a name that matches not (nil leaves nobody out),
// by name. Only contacts with a phone JID count, and a person is their
// phone JID, with their @lid when the snapshot knows it. Name is the
// address-book name that matched (someone saved twice has two). You are
// left out.
func (s *Store) Tagged(ctx context.Context, re, not *regexp.Regexp) ([]Person, error) {
	const t = "c.ZWAADDRESSBOOKCONTACT"
	if !s.has(t, "ZFULLNAME") || !s.has(t, "ZWHATSAPPID") {
		return nil, errors.New("this snapshot has no address book (ContactsV2.sqlite, ZWAADDRESSBOOKCONTACT.ZFULLNAME)")
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT ZWHATSAPPID, ZFULLNAME FROM c.ZWAADDRESSBOOKCONTACT
		WHERE ZWHATSAPPID LIKE '%@s.whatsapp.net' AND ZFULLNAME IS NOT NULL ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	match := map[string]string{} // JID -> the name that matched
	left := map[string]bool{}
	for rows.Next() {
		var jid, name string
		if err := rows.Scan(&jid, &name); err != nil {
			rows.Close()
			return nil, err
		}
		if re.MatchString(name) {
			if _, ok := match[jid]; !ok {
				match[jid] = strings.TrimSpace(name)
			}
		}
		if not != nil && not.MatchString(name) {
			left[jid] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for jid := range left {
		delete(match, jid)
	}
	delete(match, s.me)
	if len(match) == 0 {
		return nil, nil
	}
	ps, err := s.People(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	var out []Person
	for _, p := range ps {
		if name, ok := match[p.JID]; ok {
			p.Name = name
			out = append(out, p)
			delete(match, p.JID)
		}
	}
	// People skips a name it cannot show (a masked number has a ∙ in it);
	// the contact still carries the tag.
	for jid, name := range match {
		out = append(out, Person{JID: jid, Name: name, Phone: Phone(jid)})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].JID < out[j].JID
	})
	return out, nil
}

// Direct is when you and a person last wrote in your direct chats, under
// their number and their @lid together. Group events and system notices do
// not count; a photo or a sticker does.
type Direct struct {
	Mine   *time.Time `json:"mine,omitempty"`
	Theirs *time.Time `json:"theirs,omitempty"`
}

// Last is the newer of the two and whether it is theirs; nil when nobody
// ever wrote.
func (d Direct) Last() (*time.Time, bool) {
	if after(d.Theirs, d.Mine) {
		return d.Theirs, true
	}
	return d.Mine, false
}

// Directs is Direct for everyone you have a direct chat with, by canonical
// JID (a person's number JID when it is known).
func (s *Store) Directs(ctx context.Context) (map[string]Direct, error) {
	const t = "main.ZWAMESSAGE"
	if !s.has(t, "ZISFROMME") || !s.has(t, "ZMESSAGEDATE") {
		return nil, errors.New("this snapshot does not say who wrote a message (ZWAMESSAGE.ZISFROMME)")
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT coalesce(a.canon, cs.ZCONTACTJID),
			max(CASE WHEN m.ZISFROMME = 1 THEN m.ZMESSAGEDATE END),
			max(CASE WHEN coalesce(m.ZISFROMME, 0) = 0 THEN m.ZMESSAGEDATE END)
		FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		LEFT JOIN alias a ON a.alias = cs.ZCONTACTJID
		WHERE (cs.ZCONTACTJID LIKE '%@s.whatsapp.net' OR cs.ZCONTACTJID LIKE '%@lid') AND `+s.written()+`
		GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Direct{}
	for rows.Next() {
		var jid string
		var mine, theirs sql.NullFloat64
		if err := rows.Scan(&jid, &mine, &theirs); err != nil {
			return nil, err
		}
		out[jid] = Direct{Mine: fromApple(mine), Theirs: fromApple(theirs)}
	}
	return out, rows.Err()
}

// FirstFrom is the first message a person wrote you in a direct chat, under
// their number or their @lid, after t; nil when they have not written since.
// Group events and system notices do not count.
func (s *Store) FirstFrom(ctx context.Context, jid string, t time.Time) (*time.Time, error) {
	const tbl = "main.ZWAMESSAGE"
	if !s.has(tbl, "ZISFROMME") || !s.has(tbl, "ZMESSAGEDATE") {
		return nil, errors.New("this snapshot does not say who wrote a message (ZWAMESSAGE.ZISFROMME)")
	}
	var first sql.NullFloat64
	err := s.conn.QueryRowContext(ctx, `WITH c AS (SELECT coalesce((SELECT canon FROM alias WHERE alias = ?1), ?1) AS canon),
			ids AS (SELECT ?1 AS jid UNION SELECT canon FROM c UNION SELECT alias FROM alias, c WHERE alias.canon = c.canon)
		SELECT min(m.ZMESSAGEDATE) FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		WHERE cs.ZCONTACTJID IN (SELECT jid FROM ids) AND coalesce(m.ZISFROMME, 0) = 0
			AND m.ZMESSAGEDATE > ?2 AND `+s.written(), jid, toApple(t)).Scan(&first)
	if err != nil {
		return nil, err
	}
	return fromApple(first), nil
}

// written is the condition that a message m is one somebody wrote, not a
// group event or a system notice.
func (s *Store) written() string {
	if s.has("main.ZWAMESSAGE", "ZMESSAGETYPE") {
		return "coalesce(m.ZMESSAGETYPE, 0) NOT IN " + notWritten
	}
	return "1 = 1"
}
