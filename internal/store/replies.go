package store

import (
	"context"
	"encoding/binary"
	"errors"
	"sort"
	"time"
)

// Thread is a message and the replies that quote it.
type Thread struct {
	Message Message   `json:"message"`
	Replies []Message `json:"replies"`
}

// ReplyFilter narrows Replies.
type ReplyFilter struct {
	ChatID int64     // only replies to messages of this chat; the replies may be elsewhere
	Mine   bool      // only replies to your own messages
	Since  time.Time // only messages sent since then
	Limit  int       // the newest this many threads; 0 is all
}

// Replies finds the messages people answered with WhatsApp's Reply, which
// quotes the message, newest last. A reply keeps what it quotes in its media
// item's metadata (see quoteOf). A private reply to a group message sits in
// the direct chat with its sender. An answer that quotes nothing is not found.
func (s *Store) Replies(ctx context.Context, f ReplyFilter) ([]Thread, error) {
	if !s.has("main.ZWAMESSAGE", "ZMEDIAITEM") || !s.has("main.ZWAMESSAGE", "ZSTANZAID") || !s.has("main.ZWAMEDIAITEM", "ZMETADATA") {
		return nil, errors.New("this snapshot has no quoted-message data (ZWAMEDIAITEM.ZMETADATA)")
	}
	since := toApple(f.Since)

	// Every reply since then, keyed by the chat and stanza id it quotes.
	rows, err := s.conn.QueryContext(ctx, `SELECT m.Z_PK, cs.ZCONTACTJID, mi.ZMETADATA
		FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		JOIN ZWAMEDIAITEM mi ON mi.Z_PK = m.ZMEDIAITEM
		WHERE mi.ZMETADATA IS NOT NULL AND m.ZMESSAGEDATE >= ?`, since)
	if err != nil {
		return nil, err
	}
	replies := map[quoteKey][]int64{}
	for rows.Next() {
		var pk int64
		var chat string
		var meta []byte
		if err := rows.Scan(&pk, &chat, &meta); err != nil {
			rows.Close()
			return nil, err
		}
		q, ok := quoteOf(meta)
		if !ok {
			continue
		}
		if q.chat == "" {
			q.chat = chat
		}
		k := quoteKey{q.chat, q.stanza}
		replies[k] = append(replies[k], pk)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(replies) == 0 {
		return nil, nil
	}

	// The quoted messages that pass the filter, newest first.
	q := `SELECT m.Z_PK, cs.ZCONTACTJID, m.ZSTANZAID FROM ZWAMESSAGE m
		JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		WHERE m.ZSTANZAID IS NOT NULL AND m.ZMESSAGEDATE >= ?`
	args := []any{since}
	if f.ChatID != 0 {
		q += " AND m.ZCHATSESSION = ?"
		args = append(args, f.ChatID)
	}
	if f.Mine {
		q += " AND m.ZISFROMME = 1"
	}
	rows, err = s.conn.QueryContext(ctx, q+" ORDER BY m.ZMESSAGEDATE DESC", args...)
	if err != nil {
		return nil, err
	}
	type hit struct {
		pk      int64
		replies []int64
	}
	var hits []hit
	for rows.Next() {
		var pk int64
		var k quoteKey
		if err := rows.Scan(&pk, &k.chat, &k.stanza); err != nil {
			rows.Close()
			return nil, err
		}
		if r := replies[k]; len(r) > 0 {
			hits = append(hits, hit{pk, r})
			if f.Limit > 0 && len(hits) >= f.Limit {
				break
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var ids []int64
	for _, h := range hits {
		ids = append(ids, h.pk)
		ids = append(ids, h.replies...)
	}
	msgs, err := s.messagesByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Thread, 0, len(hits))
	for i := len(hits) - 1; i >= 0; i-- {
		h := hits[i]
		t := Thread{Message: msgs[h.pk]}
		for _, r := range h.replies {
			t.Replies = append(t.Replies, msgs[r])
		}
		sort.SliceStable(t.Replies, func(i, j int) bool { return before(t.Replies[i], t.Replies[j]) })
		out = append(out, t)
	}
	return out, nil
}

type quoteKey struct{ chat, stanza string }

// messagesByID loads messages a few hundred at a time, to stay far below
// SQLite's limit on query parameters.
func (s *Store) messagesByID(ctx context.Context, ids []int64) (map[int64]Message, error) {
	out := map[int64]Message{}
	for len(ids) > 0 {
		n := min(len(ids), 500)
		ms, err := s.Messages(ctx, MessageFilter{IDs: ids[:n]})
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			out[m.ID] = m
		}
		ids = ids[n:]
	}
	return out, nil
}

func before(a, b Message) bool {
	switch {
	case a.Time == nil || b.Time == nil:
		return a.Time != nil
	case !a.Time.Equal(*b.Time):
		return a.Time.Before(*b.Time)
	}
	return a.ID < b.ID
}

// quote is what a reply's metadata says about the message it quotes.
type quote struct {
	stanza string // WhatsApp's id of the quoted message (ZWAMESSAGE.ZSTANZAID)
	chat   string // the quoted message's chat when it is not the reply's own
}

// quoteOf reads ZWAMEDIAITEM.ZMETADATA, a protobuf message. In WhatsApp
// 26.45 a reply has the quoted message's stanza id in field 5, its sender in
// field 6 and, only when the reply is in another chat (a private reply to a
// group message, a reply to a status), that chat's JID in field 7. Checked on
// a real copy: all 16,206 replies whose quoted message was in the copy
// matched it this way. ok is false when the blob quotes nothing or does not
// parse.
func quoteOf(b []byte) (q quote, ok bool) {
	for i := 0; i < len(b); {
		key, n := binary.Uvarint(b[i:])
		if n <= 0 {
			return quote{}, false
		}
		i += n
		field, wire := key>>3, key&7
		switch wire {
		case 0:
			if _, n = binary.Uvarint(b[i:]); n <= 0 {
				return quote{}, false
			}
			i += n
		case 1:
			i += 8
		case 5:
			i += 4
		case 2:
			l, n := binary.Uvarint(b[i:])
			if n <= 0 || l > uint64(len(b)-i-n) {
				return quote{}, false
			}
			i += n
			v := string(b[i : i+int(l)])
			i += int(l)
			switch field {
			case 5:
				q.stanza = v
			case 7:
				q.chat = v
			}
		default:
			return quote{}, false
		}
		if field == 0 || i > len(b) {
			return quote{}, false
		}
	}
	return q, q.stanza != ""
}
