package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Waiting is a conversation with one person in which one side wrote last:
// them, when you owe a reply, or you, when you wait for theirs.
type Waiting struct {
	Chat  Chat    `json:"chat"`
	Phone string  `json:"phone,omitempty"`
	Last  Message `json:"last_message"`
}

// WaitFilter narrows Waiting.
type WaitFilter struct {
	FromMe bool      // your message is the last one (false: theirs)
	Since  time.Time // the last message was sent on or after this
	Until  time.Time // and before this; zero is now
	Limit  int       // newest this many; 0 is all
}

// Waiting finds the direct chats whose last written message is yours (FromMe)
// or the other person's, newest first. Group events and system notices do not
// count as the last message; your chat with yourself is left out.
func (s *Store) Waiting(ctx context.Context, f WaitFilter) ([]Waiting, error) {
	const t = "main.ZWAMESSAGE"
	if !s.has(t, "ZISFROMME") || !s.has(t, "ZMESSAGEDATE") {
		return nil, errors.New("this snapshot does not say who wrote a message (ZWAMESSAGE.ZISFROMME)")
	}
	typ := "1 = 1"
	if s.has(t, "ZMESSAGETYPE") {
		typ = "coalesce(m.ZMESSAGETYPE, 0) NOT IN " + notWritten
	}
	gone := s.liveChat("cs")
	fromMe := 0
	if f.FromMe {
		fromMe = 1
	}
	q := fmt.Sprintf(`WITH last AS (
			SELECT m.Z_PK AS id, coalesce(m.ZISFROMME, 0) AS fromme, m.ZMESSAGEDATE AS d,
				row_number() OVER (PARTITION BY m.ZCHATSESSION ORDER BY m.ZMESSAGEDATE DESC, m.Z_PK DESC) AS rn
			FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
			WHERE (cs.ZCONTACTJID LIKE '%%@s.whatsapp.net' OR cs.ZCONTACTJID LIKE '%%@lid') %s
				AND coalesce((SELECT canon FROM alias WHERE alias = cs.ZCONTACTJID), cs.ZCONTACTJID) <> ?1
				AND %s AND m.ZMESSAGEDATE >= ?2)
		SELECT id FROM last WHERE rn = 1 AND fromme = ?3`, gone, typ)
	args := []any{s.me, toApple(f.Since), fromMe}
	if !f.Until.IsZero() {
		q += " AND d < ?4"
		args = append(args, toApple(f.Until))
	}
	q += " ORDER BY d DESC"
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	rows, err := s.conn.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return nil, err
	}

	ms, err := s.Messages(ctx, MessageFilter{IDs: ids})
	if err != nil {
		return nil, err
	}
	chats, err := s.Chats(ctx, ChatFilter{Kind: KindPerson})
	if err != nil {
		return nil, err
	}
	byJID := map[string]Chat{}
	jids := map[string]bool{}
	for _, c := range chats {
		byJID[c.JID] = c
		jids[c.JID] = true
	}
	names, err := s.namesOf(ctx, jids)
	if err != nil {
		return nil, err
	}
	out := make([]Waiting, 0, len(ms))
	for _, m := range ms {
		out = append(out, Waiting{Chat: byJID[m.ChatJID], Phone: Phone(names[m.ChatJID].canon), Last: m})
	}
	sort.SliceStable(out, func(i, j int) bool { return after(out[i].Last.Time, out[j].Last.Time) })
	return out, nil
}

// liveChat is an SQL condition, starting with AND, that leaves out the chat
// sessions WhatsApp marks removed or hidden; a is the alias of
// ZWACHATSESSION in the query.
func (s *Store) liveChat(a string) string {
	cond := ""
	for _, c := range []string{"ZREMOVED", "ZHIDDEN"} {
		if s.has("main.ZWACHATSESSION", c) {
			cond += " AND coalesce(" + a + "." + c + ", 0) = 0"
		}
	}
	return cond
}

func after(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a != nil
	}
	return a.After(*b)
}

// mentionRE is an @mention as WhatsApp writes it in a message's text: the
// digits of the person's number or of their @lid.
var mentionRE = regexp.MustCompile(`@([0-9]{5,})`)

// myIDs are the digits WhatsApp may write after @ to mention you: your
// number and your @lid.
func (s *Store) myIDs(ctx context.Context) ([]string, error) {
	if s.me == "" {
		return nil, errors.New("the snapshot does not show which member is you, so mentions of you cannot be told apart")
	}
	jids, err := s.strings(ctx, `SELECT ?1 UNION SELECT lid FROM lid2pn WHERE pn = ?1 UNION SELECT pn FROM lid2pn WHERE lid = ?1`, s.me)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, j := range jids {
		if d, _, ok := strings.Cut(j, "@"); ok && d != "" {
			out = append(out, d)
		}
	}
	return out, nil
}

// Mentions finds other people's messages that @mention you, newest last like
// Messages, with every @mention in their text turned into a name.
func (s *Store) Mentions(ctx context.Context, f MessageFilter) ([]Message, error) {
	const t = "main.ZWAMESSAGE"
	if !s.has(t, "ZTEXT") || !s.has(t, "ZISFROMME") {
		return nil, errors.New("this snapshot has no message text (ZWAMESSAGE.ZTEXT)")
	}
	mine, err := s.myIDs(ctx)
	if err != nil {
		return nil, err
	}
	q := "SELECT m.Z_PK, m.ZTEXT FROM ZWAMESSAGE m WHERE coalesce(m.ZISFROMME, 0) = 0 AND ("
	var args []any
	for i, d := range mine {
		if i > 0 {
			q += " OR "
		}
		q += `m.ZTEXT LIKE ? ESCAPE '\'`
		args = append(args, "%@"+strings.TrimPrefix(likeArg(d), "%"))
	}
	q += ")"
	if f.ChatID != 0 {
		q += " AND m.ZCHATSESSION = ?"
		args = append(args, f.ChatID)
	}
	if !f.Since.IsZero() {
		q += " AND m.ZMESSAGEDATE >= ?"
		args = append(args, toApple(f.Since))
	}
	q += " ORDER BY m.ZMESSAGEDATE DESC"
	rows, err := s.conn.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	isMine := map[string]bool{}
	for _, d := range mine {
		isMine[d] = true
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			rows.Close()
			return nil, err
		}
		// LIKE also matches a longer number that starts with yours.
		for _, sm := range mentionRE.FindAllStringSubmatch(text, -1) {
			if isMine[sm[1]] {
				ids = append(ids, id)
				break
			}
		}
		if f.Limit > 0 && len(ids) >= f.Limit {
			break
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return nil, err
	}
	ms, err := s.Messages(ctx, MessageFilter{IDs: ids})
	if err != nil {
		return nil, err
	}
	for i := range ms {
		if ms[i].Text, err = s.nameMentions(ctx, ms[i].Text, isMine); err != nil {
			return nil, err
		}
	}
	return ms, nil
}

// nameMentions writes @you for a mention of you, @Name for anyone whose name
// the snapshot knows and @+number for an @lid whose number it knows; other
// mentions stay digits.
func (s *Store) nameMentions(ctx context.Context, text string, mine map[string]bool) (string, error) {
	var err error
	out := mentionRE.ReplaceAllStringFunc(text, func(m string) string {
		d := m[1:]
		if mine[d] {
			return "@you"
		}
		number := ""
		for _, suffix := range []string{"@lid", "@s.whatsapp.net"} {
			ns, e := s.namesOf(ctx, map[string]bool{d + suffix: true})
			if e != nil {
				err = e
				return m
			}
			n := ns[d+suffix]
			if n.name != "" {
				return "@" + n.name
			}
			// An @lid the snapshot maps to a number; a bare number is
			// already shown as itself.
			if p := Phone(n.canon); p != "" && number == "" && n.canon != d+suffix {
				number = p
			}
		}
		if number != "" {
			return "@" + number
		}
		return m
	})
	return out, err
}
