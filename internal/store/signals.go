package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Signal is what the snapshot shows about you and one person, as counts and
// times only, never message text: evidence for a CRM of your own.
type Signal struct {
	JID          string `json:"jid"` // the number JID when known, else the @lid
	LID          string `json:"lid,omitempty"`
	Phone        string `json:"phone,omitempty"`
	Name         string `json:"name"`
	TagMatch     *bool  `json:"tag_match,omitempty"` // set when a tag was asked for
	SharedGroups int64  `json:"shared_groups"`       // groups you are both active members of
	// Direct messages (group events and system notices left out) they sent
	// you (in) and you sent them (out) in the last 30, 90 and 365 days.
	In30        int64      `json:"direct_in_30d"`
	Out30       int64      `json:"direct_out_30d"`
	In90        int64      `json:"direct_in_90d"`
	Out90       int64      `json:"direct_out_90d"`
	In365       int64      `json:"direct_in_365d"`
	Out365      int64      `json:"direct_out_365d"`
	FirstDirect *time.Time `json:"first_direct,omitempty"`
	LastDirect  *time.Time `json:"last_direct,omitempty"`
	WroteLast   string     `json:"wrote_last,omitempty"` // "you" or "them", in your direct chat
	Owes        string     `json:"owes"`                 // who owes an answer: "you", "them" or "none"
	Replies     int64      `json:"replies_to_you"`       // their messages that quote yours with Reply
	LastReply   *time.Time `json:"last_reply,omitempty"`
	Mentions    int64      `json:"mentions_of_you"` // their messages that @mention you
	LastMention *time.Time `json:"last_mention,omitempty"`
}

// The values of Signal.Owes and Signal.WroteLast.
const (
	SignalYou  = "you"
	SignalThem = "them"
	SignalNone = "none"
)

// LastContact is the newest of the last direct message, Reply and @mention.
func (g Signal) LastContact() *time.Time {
	last := g.LastDirect
	for _, t := range []*time.Time{g.LastReply, g.LastMention} {
		if after(t, last) {
			last = t
		}
	}
	return last
}

// SignalFilter narrows Signals.
type SignalFilter struct {
	Tag   *regexp.Regexp // only people with an address-book name that matches
	Not   *regexp.Regexp // leave out people with an address-book name that matches
	Since time.Time      // only people with a direct message, a Reply or an @mention since then
	Now   time.Time      // the 30, 90 and 365 days end here; zero is now
}

// signalCount is how many messages, and when the last one was (Apple time).
type signalCount struct {
	n    int64
	last float64
}

func (c signalCount) lastTime() *time.Time {
	return fromApple(sql.NullFloat64{Float64: c.last, Valid: c.n > 0})
}

// Signals lists everyone People lists (or those whose address-book name
// matches Tag and not Not), with what the snapshot shows about you and
// them, most recent contact first. Replies and @mentions count over the
// whole snapshot; @mentions only when it shows who you are.
func (s *Store) Signals(ctx context.Context, f SignalFilter) ([]Signal, error) {
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	ps, err := s.People(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	book, err := s.signalBookNames(ctx)
	if err != nil {
		return nil, fmt.Errorf("address book: %w", err)
	}
	direct, err := s.signalDirect(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("direct messages: %w", err)
	}
	replies, err := s.signalReplies(ctx)
	if err != nil {
		return nil, fmt.Errorf("replies: %w", err)
	}
	mentions, err := s.signalMentions(ctx)
	if err != nil {
		return nil, fmt.Errorf("mentions: %w", err)
	}
	out := make([]Signal, 0, len(ps))
	for _, p := range ps {
		names := book[p.JID]
		if f.Tag != nil && !signalNameMatches(f.Tag, names) {
			continue
		}
		if f.Not != nil && signalNameMatches(f.Not, names) {
			continue
		}
		g := Signal{JID: p.JID, LID: p.LID, Phone: p.Phone, Name: p.Name, SharedGroups: p.CommonGroups, Owes: SignalNone}
		if f.Tag != nil {
			yes := true
			g.TagMatch = &yes
		}
		if d := direct[p.JID]; d != nil {
			d.fill(&g)
		}
		r, m := replies[p.JID], mentions[p.JID]
		g.Replies, g.LastReply = r.n, r.lastTime()
		g.Mentions, g.LastMention = m.n, m.lastTime()
		if !f.Since.IsZero() {
			if last := g.LastContact(); last == nil || last.Before(f.Since) {
				continue
			}
		}
		out = append(out, g)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch la, lb := a.LastContact(), b.LastContact(); {
		case !sameTime(la, lb):
			return after(la, lb)
		case a.SharedGroups != b.SharedGroups:
			return a.SharedGroups > b.SharedGroups
		case !strings.EqualFold(a.Name, b.Name):
			return nameLess(a.Name, b.Name)
		}
		return a.JID < b.JID
	})
	return out, nil
}

// signalNameMatches says whether re matches one of the names, as written or
// without diacritics, so that "stefan" finds "Ștefan".
func signalNameMatches(re *regexp.Regexp, names []string) bool {
	for _, n := range names {
		if re.MatchString(n) || re.MatchString(phraseFoldText(n)) {
			return true
		}
	}
	return false
}

// signalBookNames is every address-book name by the canonical JID of the
// person it names: an entry may give their number, their @lid or both.
func (s *Store) signalBookNames(ctx context.Context) (map[string][]string, error) {
	const t = "c.ZWAADDRESSBOOKCONTACT"
	out := map[string][]string{}
	if !s.has(t, "ZFULLNAME") || (!s.has(t, "ZWHATSAPPID") && !s.has(t, "ZLID")) {
		return out, nil
	}
	pn, lid := s.col("b", t, "ZWHATSAPPID"), s.col("b", t, "ZLID")
	rows, err := s.conn.QueryContext(ctx, fmt.Sprintf(`SELECT coalesce((SELECT canon FROM alias WHERE alias = %[1]s),
			(SELECT canon FROM alias WHERE alias = %[2]s), %[1]s, %[2]s), b.ZFULLNAME
		FROM c.ZWAADDRESSBOOKCONTACT b WHERE b.ZFULLNAME IS NOT NULL AND trim(b.ZFULLNAME) <> ''`, pn, lid))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var jid sql.NullString
		var name string
		if err := rows.Scan(&jid, &name); err != nil {
			return nil, err
		}
		if jid.String != "" {
			out[jid.String] = append(out[jid.String], name)
		}
	}
	return out, rows.Err()
}

// signalDM is one person's direct messages: per direction (0 theirs, 1
// yours) the counts in the 30, 90 and 365 days, and the first and last
// message with the newest row id, to break a tie between the two sides.
type signalDM struct {
	n           [2][3]int64
	first, last [2]float64 // 0: none
	lastID      [2]int64
}

func (d *signalDM) fill(g *Signal) {
	g.In30, g.In90, g.In365 = d.n[0][0], d.n[0][1], d.n[0][2]
	g.Out30, g.Out90, g.Out365 = d.n[1][0], d.n[1][1], d.n[1][2]
	first, last := 0.0, 0.0
	for side := range 2 {
		if f := d.first[side]; f != 0 && (first == 0 || f < first) {
			first = f
		}
		last = max(last, d.last[side])
	}
	g.FirstDirect = fromApple(sql.NullFloat64{Float64: first, Valid: first != 0})
	g.LastDirect = fromApple(sql.NullFloat64{Float64: last, Valid: last != 0})
	switch theirs, yours := d.last[0], d.last[1]; {
	case theirs == 0 && yours == 0:
	case theirs > yours || theirs == yours && d.lastID[0] > d.lastID[1]:
		g.WroteLast, g.Owes = SignalThem, SignalYou
	default:
		g.WroteLast, g.Owes = SignalYou, SignalThem
	}
}

// signalDirect counts the direct messages with each person, by canonical
// JID, so their chats under a number and an @lid add up.
func (s *Store) signalDirect(ctx context.Context, now time.Time) (map[string]*signalDM, error) {
	const t = "main.ZWAMESSAGE"
	out := map[string]*signalDM{}
	if !s.has(t, "ZISFROMME") || !s.has(t, "ZMESSAGEDATE") {
		return out, nil
	}
	typ := "1 = 1"
	if s.has(t, "ZMESSAGETYPE") {
		typ = "coalesce(m.ZMESSAGETYPE, 0) NOT IN " + notWritten
	}
	rows, err := s.conn.QueryContext(ctx, `WITH per AS (
			SELECT cs.ZCONTACTJID AS jid, coalesce(m.ZISFROMME, 0) AS mine,
				sum(m.ZMESSAGEDATE >= ?1) AS n30, sum(m.ZMESSAGEDATE >= ?2) AS n90, sum(m.ZMESSAGEDATE >= ?3) AS n365,
				min(m.ZMESSAGEDATE) AS first, max(m.ZMESSAGEDATE) AS last, max(m.Z_PK) AS id
			FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
			WHERE (cs.ZCONTACTJID LIKE '%@s.whatsapp.net' OR cs.ZCONTACTJID LIKE '%@lid')
				AND m.ZMESSAGEDATE IS NOT NULL AND `+typ+`
			GROUP BY 1, 2)
		SELECT coalesce(a.canon, per.jid), per.mine, n30, n90, n365, first, last, id
		FROM per LEFT JOIN alias a ON a.alias = per.jid`,
		toApple(now.AddDate(0, 0, -30)), toApple(now.AddDate(0, 0, -90)), toApple(now.AddDate(0, 0, -365)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var jid string
		var mine, n30, n90, n365, id int64
		var first, last float64
		if err := rows.Scan(&jid, &mine, &n30, &n90, &n365, &first, &last, &id); err != nil {
			return nil, err
		}
		d := out[jid]
		if d == nil {
			d = &signalDM{}
			out[jid] = d
		}
		side := 0
		if mine != 0 {
			side = 1
		}
		d.n[side][0] += n30
		d.n[side][1] += n90
		d.n[side][2] += n365
		if d.first[side] == 0 || first < d.first[side] {
			d.first[side] = first
		}
		if last > d.last[side] || last == d.last[side] && id > d.lastID[side] {
			d.last[side], d.lastID[side] = last, id
		}
	}
	return out, rows.Err()
}

// signalSender is the SQL for who wrote a message of someone else's, as
// their canonical JID: the member in a group, the other person in a direct
// chat. join is what it needs after the join of the chat session cs.
func (s *Store) signalSender() (expr, join string) {
	member := "NULL"
	if s.has("main.ZWAMESSAGE", "ZGROUPMEMBER") && s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") {
		member, join = "gm.ZMEMBERJID", "LEFT JOIN ZWAGROUPMEMBER gm ON gm.Z_PK = m.ZGROUPMEMBER"
	}
	raw := fmt.Sprintf("CASE WHEN cs.ZCONTACTJID LIKE '%%@g.us' THEN %s ELSE cs.ZCONTACTJID END", member)
	return fmt.Sprintf("coalesce((SELECT canon FROM alias WHERE alias = %[1]s), %[1]s)", raw), join
}

// signalReplies counts, by who sent them, the messages that quote one of
// yours with WhatsApp's Reply (see quoteOf), in any chat. A reply whose
// quoted message is older than the snapshot does not count.
func (s *Store) signalReplies(ctx context.Context) (map[string]signalCount, error) {
	out := map[string]signalCount{}
	if !s.has("main.ZWAMESSAGE", "ZMEDIAITEM") || !s.has("main.ZWAMESSAGE", "ZSTANZAID") ||
		!s.has("main.ZWAMEDIAITEM", "ZMETADATA") || !s.has("main.ZWAMESSAGE", "ZISFROMME") {
		return out, nil
	}
	sender, join := s.signalSender()
	rows, err := s.conn.QueryContext(ctx, fmt.Sprintf(`SELECT cs.ZCONTACTJID, %s, m.ZMESSAGEDATE, mi.ZMETADATA
		FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		JOIN ZWAMEDIAITEM mi ON mi.Z_PK = m.ZMEDIAITEM %s
		WHERE mi.ZMETADATA IS NOT NULL AND coalesce(m.ZISFROMME, 0) = 0`, sender, join))
	if err != nil {
		return nil, err
	}
	type reply struct {
		who string
		d   float64
	}
	quoted := map[quoteKey][]reply{}
	for rows.Next() {
		var chat string
		var who sql.NullString
		var d sql.NullFloat64
		var meta []byte
		if err := rows.Scan(&chat, &who, &d, &meta); err != nil {
			rows.Close()
			return nil, err
		}
		q, ok := quoteOf(meta)
		if !ok || who.String == "" {
			continue
		}
		if q.chat == "" {
			q.chat = chat
		}
		k := quoteKey{q.chat, q.stanza}
		quoted[k] = append(quoted[k], reply{who.String, d.Float64})
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(quoted) == 0 {
		return out, err
	}
	rows, err = s.conn.QueryContext(ctx, `SELECT cs.ZCONTACTJID, m.ZSTANZAID FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION WHERE m.ZISFROMME = 1 AND m.ZSTANZAID IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k quoteKey
		if err := rows.Scan(&k.chat, &k.stanza); err != nil {
			return nil, err
		}
		rs := quoted[k]
		delete(quoted, k) // a message seen twice still counts its replies once
		for _, r := range rs {
			c := out[r.who]
			c.n++
			c.last = max(c.last, r.d)
			out[r.who] = c
		}
	}
	return out, rows.Err()
}

// signalMentions counts, by who sent them, the messages that @mention you
// (see Mentions). Nothing when the snapshot does not show who you are.
func (s *Store) signalMentions(ctx context.Context) (map[string]signalCount, error) {
	out := map[string]signalCount{}
	if s.me == "" || !s.has("main.ZWAMESSAGE", "ZTEXT") || !s.has("main.ZWAMESSAGE", "ZISFROMME") {
		return out, nil
	}
	mine, err := s.myIDs(ctx)
	if err != nil || len(mine) == 0 {
		return out, err
	}
	sender, join := s.signalSender()
	q := fmt.Sprintf(`SELECT m.ZTEXT, m.ZMESSAGEDATE, %s FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION %s
		WHERE coalesce(m.ZISFROMME, 0) = 0 AND (`, sender, join)
	var args []any
	isMine := map[string]bool{}
	for i, d := range mine {
		if i > 0 {
			q += " OR "
		}
		q += `m.ZTEXT LIKE ? ESCAPE '\'`
		args = append(args, "%@"+strings.TrimPrefix(likeArg(d), "%"))
		isMine[d] = true
	}
	rows, err := s.conn.QueryContext(ctx, q+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		var d sql.NullFloat64
		var who sql.NullString
		if err := rows.Scan(&text, &d, &who); err != nil {
			return nil, err
		}
		if who.String == "" {
			continue
		}
		// LIKE also matches a longer number that starts with yours.
		for _, sm := range mentionRE.FindAllStringSubmatch(text, -1) {
			if isMine[sm[1]] {
				c := out[who.String]
				c.n++
				c.last = max(c.last, d.Float64)
				out[who.String] = c
				break
			}
		}
	}
	return out, rows.Err()
}
