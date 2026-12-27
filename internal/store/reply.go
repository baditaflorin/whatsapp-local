package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Said is a message in a thread, with the message it quotes when it is a
// Reply that WhatsApp's copy still has.
type Said struct {
	Message
	Quote *Message `json:"quote,omitempty"`
}

// Thread is the last limit messages of a chat, oldest first, with every
// @mention named (see nameMentions) and every Reply with what it quotes.
func (s *Store) Thread(ctx context.Context, chat Chat, limit int) ([]Said, error) {
	ms, err := s.Messages(ctx, MessageFilter{ChatID: chat.ID, Limit: limit})
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	if ids, err := s.myIDs(ctx); err == nil {
		for _, d := range ids {
			mine[d] = true
		}
	}
	quotes := map[int64]quote{}
	if len(ms) > 0 && s.has("main.ZWAMESSAGE", "ZMEDIAITEM") && s.has("main.ZWAMESSAGE", "ZSTANZAID") && s.has("main.ZWAMEDIAITEM", "ZMETADATA") {
		args := make([]any, len(ms))
		for i, m := range ms {
			args[i] = m.ID
		}
		rows, err := s.conn.QueryContext(ctx, `SELECT m.Z_PK, mi.ZMETADATA FROM ZWAMESSAGE m
			JOIN ZWAMEDIAITEM mi ON mi.Z_PK = m.ZMEDIAITEM
			WHERE mi.ZMETADATA IS NOT NULL AND m.Z_PK IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ms)), ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var pk int64
			var meta []byte
			if err := rows.Scan(&pk, &meta); err != nil {
				rows.Close()
				return nil, err
			}
			if q, ok := quoteOf(meta); ok {
				quotes[pk] = q
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	out := make([]Said, len(ms))
	for i, m := range ms {
		if m.Text, err = s.nameMentions(ctx, m.Text, mine); err != nil {
			return nil, err
		}
		out[i].Message = m
		q, ok := quotes[m.ID]
		if !ok {
			continue
		}
		if q.chat == "" {
			q.chat = chat.JID
		}
		var pk int64
		err := s.conn.QueryRowContext(ctx, `SELECT m.Z_PK FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
			WHERE cs.ZCONTACTJID = ? AND m.ZSTANZAID = ? LIMIT 1`, q.chat, q.stanza).Scan(&pk)
		if errors.Is(err, sql.ErrNoRows) {
			continue // the quoted message is older than this copy
		}
		if err != nil {
			return nil, err
		}
		qm, err := s.messagesByID(ctx, []int64{pk})
		if err != nil {
			return nil, err
		}
		if m, ok := qm[pk]; ok {
			if m.Text, err = s.nameMentions(ctx, m.Text, mine); err != nil {
				return nil, err
			}
			out[i].Quote = &m
		}
	}
	return out, nil
}

// Ask is a conversation that waits for you, and why.
type Ask struct {
	Chat  Chat     `json:"chat"`
	Phone string   `json:"phone,omitempty"`
	Why   []string `json:"why"`          // wrote last, replied to you, mentioned you, marked unread
	Last  Message  `json:"last_message"` // the newest message that asks
}

// The reasons Inbox gives.
const (
	WhyWroteLast  = "wrote last"
	WhyReplied    = "replied to you"
	WhyMentioned  = "mentioned you"
	WhyMarkedRead = "marked unread"
)

// Inbox gathers the conversations that wait for you since a date, one per
// chat, newest first: direct chats where the other person wrote last, Replies
// to your messages and @mentions of you that you have not written after, and
// chats you marked unread (whenever you did). Parts the snapshot cannot tell
// (who you are, quoted replies, unread marks) are left out quietly.
func (s *Store) Inbox(ctx context.Context, since time.Time) ([]Ask, error) {
	chats, err := s.Chats(ctx, ChatFilter{})
	if err != nil {
		return nil, err
	}
	byJID := map[string]Chat{}
	for _, c := range chats {
		byJID[c.JID] = c
	}
	myLast, err := s.myLastByChat(ctx)
	if err != nil {
		return nil, err
	}
	answered := func(m Message) bool {
		t, ok := myLast[m.ChatJID]
		return ok && m.Time != nil && t.After(*m.Time)
	}
	asks := map[string]*Ask{}
	add := func(c Chat, why string, m Message) {
		if c.JID == "" {
			return
		}
		a := asks[c.JID]
		if a == nil {
			a = &Ask{Chat: c, Last: m}
			asks[c.JID] = a
		}
		if !slices.Contains(a.Why, why) {
			a.Why = append(a.Why, why)
		}
		if after(m.Time, a.Last.Time) {
			a.Last = m
		}
	}

	ws, err := s.Waiting(ctx, WaitFilter{Since: since})
	if err != nil {
		return nil, err
	}
	for _, w := range ws {
		add(w.Chat, WhyWroteLast, w.Last)
	}
	if s.has("main.ZWAMESSAGE", "ZMEDIAITEM") && s.has("main.ZWAMESSAGE", "ZSTANZAID") && s.has("main.ZWAMEDIAITEM", "ZMETADATA") {
		// A reply in the window may quote a message of yours from long before.
		quoted := since
		if !since.IsZero() {
			quoted = since.AddDate(-1, 0, 0)
		}
		ts, err := s.Replies(ctx, ReplyFilter{Mine: true, Since: quoted})
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			for _, r := range t.Replies {
				if !r.FromMe && !answered(r) && !beforeTime(r.Time, since) {
					add(byJID[r.ChatJID], WhyReplied, r)
				}
			}
		}
	}
	if s.me != "" {
		ms, err := s.Mentions(ctx, MessageFilter{Since: since})
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			if !answered(m) {
				add(byJID[m.ChatJID], WhyMentioned, m)
			}
		}
	}
	if s.has("main.ZWACHATSESSION", "ZUNREADCOUNT") {
		for _, c := range chats {
			if c.Unread < 0 && c.Kind != KindStatus {
				add(c, WhyMarkedRead, Message{Time: c.LastMessage, Chat: c.Name, ChatJID: c.JID, Text: c.LastText})
			}
		}
	}

	out := make([]Ask, 0, len(asks))
	for _, a := range asks {
		if a.Chat.Kind == KindPerson {
			a.Phone = s.PhoneOf(ctx, a.Chat.JID)
		}
		out = append(out, *a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !sameTime(out[i].Last.Time, out[j].Last.Time) {
			return after(out[i].Last.Time, out[j].Last.Time)
		}
		return out[i].Chat.JID < out[j].Chat.JID
	})
	return out, nil
}

func beforeTime(t *time.Time, since time.Time) bool {
	return !since.IsZero() && (t == nil || t.Before(since))
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// myLastByChat is when you last wrote in each chat, by chat JID.
func (s *Store) myLastByChat(ctx context.Context) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	if !s.has("main.ZWAMESSAGE", "ZISFROMME") {
		return out, nil
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT cs.ZCONTACTJID, max(m.ZMESSAGEDATE) FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION WHERE m.ZISFROMME = 1 GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var jid string
		var last sql.NullFloat64
		if err := rows.Scan(&jid, &last); err != nil {
			return nil, err
		}
		if t := fromApple(last); t != nil {
			out[jid] = *t
		}
	}
	return out, rows.Err()
}

// PhoneOf is the number of a person's JID, through their @lid when needed,
// or "".
func (s *Store) PhoneOf(ctx context.Context, jid string) string {
	ns, err := s.namesOf(ctx, map[string]bool{jid: true})
	if err != nil {
		return ""
	}
	return Phone(ns[jid].canon)
}

// NameOf is the best name the snapshot has for a JID, or "".
func (s *Store) NameOf(ctx context.Context, jid string) string {
	ns, err := s.namesOf(ctx, map[string]bool{jid: true})
	if err != nil {
		return ""
	}
	return ns[jid].name
}

// ChatsWith lists the chats with a JID: a group's own, or a person's under
// their number and under their @lid.
func (s *Store) ChatsWith(ctx context.Context, jid string) ([]Chat, error) {
	out, err := s.samePersonChats(ctx, jid)
	if err == nil && len(out) == 0 {
		return nil, fmt.Errorf("no chat with %s in the snapshot yet", jid)
	}
	return out, err
}

// samePersonChats is ChatsWith without an error for nobody, newest first.
func (s *Store) samePersonChats(ctx context.Context, jid string) ([]Chat, error) {
	ids, err := s.strings(ctx, `WITH c AS (SELECT coalesce((SELECT canon FROM alias WHERE alias = ?1), ?1) AS canon)
		SELECT ?1 UNION SELECT canon FROM c UNION SELECT alias FROM alias, c WHERE alias.canon = c.canon`, jid)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	all, err := s.Chats(ctx, ChatFilter{})
	if err != nil {
		return nil, err
	}
	var out []Chat
	for _, c := range all {
		if want[c.JID] {
			out = append(out, c)
		}
	}
	return out, nil
}

// Canon is the one JID wa keeps for a chat: a person's number JID when it is
// known (also for their @lid), else the JID as given.
func (s *Store) Canon(ctx context.Context, jid string) string {
	ns, err := s.namesOf(ctx, map[string]bool{jid: true})
	if err != nil || ns[jid].canon == "" {
		return jid
	}
	return ns[jid].canon
}
