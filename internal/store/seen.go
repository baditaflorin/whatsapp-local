package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// What WhatsApp recorded about a message you sent to one person.
const (
	StateRead      = "read"      // blue ticks: they opened it
	StateDelivered = "delivered" // two grey ticks: it reached their phone, no read recorded
	StateSent      = "sent"      // one tick: WhatsApp's server has it, their phone not yet
	StateUnknown   = "unknown"   // no receipt kept, as for a call or a message synced from history
)

// SeenChat is a direct chat whose last written message is yours, with what
// WhatsApp recorded about that message.
type SeenChat struct {
	Chat  Chat    `json:"chat"`
	Phone string  `json:"phone,omitempty"`
	Last  Message `json:"last_message"`
	State string  `json:"state"`
	// ReadAt and DeliveredAt are when, as far as the receipt says; a read
	// can be known without its time.
	ReadAt      *time.Time `json:"read_at,omitempty"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
}

// ReceiptCounts counts messages by State.
type ReceiptCounts struct {
	Read      int `json:"read"`
	Delivered int `json:"delivered"`
	Sent      int `json:"sent"`
	Unknown   int `json:"unknown"`
}

// Add counts one message in state.
func (c *ReceiptCounts) Add(state string) {
	switch state {
	case StateRead:
		c.Read++
	case StateDelivered:
		c.Delivered++
	case StateSent:
		c.Sent++
	default:
		c.Unknown++
	}
}

// Seen finds the direct chats whose last written message is yours, the same
// ones as Waiting with FromMe (f.FromMe is ignored), newest first, with what
// WhatsApp recorded about that message: read, delivered, sent or unknown.
func (s *Store) Seen(ctx context.Context, f WaitFilter) ([]SeenChat, error) {
	if err := s.hasReceipts(); err != nil {
		return nil, err
	}
	f.FromMe = true
	ws, err := s.Waiting(ctx, f)
	if err != nil || len(ws) == 0 {
		return nil, err
	}
	rs := map[int64]receipt{}
	for i := 0; i < len(ws); i += 500 {
		batch := ws[i:min(i+500, len(ws))]
		args := make([]any, len(batch))
		for j, w := range batch {
			args[j] = w.Last.ID
		}
		if err := s.receipts(ctx, rs, "m.Z_PK IN ("+strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")+")", args...); err != nil {
			return nil, err
		}
	}
	out := make([]SeenChat, 0, len(ws))
	for _, w := range ws {
		r, ok := rs[w.Last.ID]
		if !ok {
			r.state = StateUnknown
		}
		out = append(out, SeenChat{Chat: w.Chat, Phone: w.Phone, Last: w.Last, State: r.state, ReadAt: r.read, DeliveredAt: r.delivered})
	}
	return out, nil
}

// ReceiptCounts counts every message you wrote in direct chats from since
// until until (zero: now), your chat with yourself left out, by what WhatsApp
// recorded about it. Few reads among many deliveries most likely means your
// own read receipts are off: WhatsApp then shows you no one's in direct
// chats, while groups always have them.
func (s *Store) ReceiptCounts(ctx context.Context, since, until time.Time) (ReceiptCounts, error) {
	var c ReceiptCounts
	if err := s.hasReceipts(); err != nil {
		return c, err
	}
	const t = "main.ZWAMESSAGE"
	if !s.has(t, "ZISFROMME") || !s.has(t, "ZMESSAGEDATE") {
		return c, errors.New("this snapshot does not say who wrote a message (ZWAMESSAGE.ZISFROMME)")
	}
	where := `m.ZISFROMME = 1 AND (cs.ZCONTACTJID LIKE '%@s.whatsapp.net' OR cs.ZCONTACTJID LIKE '%@lid')
		AND coalesce((SELECT canon FROM alias WHERE alias = cs.ZCONTACTJID), cs.ZCONTACTJID) <> ? AND m.ZMESSAGEDATE >= ?`
	args := []any{s.me, toApple(since)}
	if s.has(t, "ZMESSAGETYPE") {
		where += " AND coalesce(m.ZMESSAGETYPE, 0) NOT IN " + notWritten
	}
	if !until.IsZero() {
		where += " AND m.ZMESSAGEDATE < ?"
		args = append(args, toApple(until))
	}
	rs := map[int64]receipt{}
	if err := s.receipts(ctx, rs, where, args...); err != nil {
		return c, err
	}
	for _, r := range rs {
		c.Add(r.state)
	}
	return c, nil
}

// hasReceipts says what is missing when the snapshot keeps neither kind of
// receipt; one of them is enough.
func (s *Store) hasReceipts() error {
	if !s.has("main.ZWAMESSAGE", "ZMESSAGESTATUS") && !s.hasReceiptInfo() {
		return errors.New("this snapshot keeps no delivery or read receipts (no ZWAMESSAGE.ZMESSAGESTATUS, no ZWAMESSAGEINFO.ZRECEIPTINFO)")
	}
	return nil
}

func (s *Store) hasReceiptInfo() bool {
	return s.has("main.ZWAMESSAGE", "ZMESSAGEINFO") && s.has("main.ZWAMESSAGEINFO", "ZRECEIPTINFO")
}

// receipt is what WhatsApp recorded about one message you sent.
type receipt struct {
	state           string
	read, delivered *time.Time
}

// receipts works out the receipt of each message matching where (on
// ZWAMESSAGE m joined to its chat session cs) and adds it to out.
func (s *Store) receipts(ctx context.Context, out map[int64]receipt, where string, args ...any) error {
	status, blob, join := s.col("m", "main.ZWAMESSAGE", "ZMESSAGESTATUS"), "NULL", ""
	if s.hasReceiptInfo() {
		blob, join = "i.ZRECEIPTINFO", "LEFT JOIN ZWAMESSAGEINFO i ON i.Z_PK = m.ZMESSAGEINFO"
	}
	rows, err := s.conn.QueryContext(ctx, fmt.Sprintf(`SELECT m.Z_PK, cs.ZCONTACTJID, m.ZMESSAGEDATE, %s, %s
		FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION %s WHERE %s`, status, blob, join, where), args...)
	if err != nil {
		return err
	}
	type row struct {
		id     int64
		chat   string
		date   sql.NullFloat64
		status sql.NullInt64
		blob   []byte
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.chat, &r.date, &r.status, &r.blob); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// The JIDs in receipts are looked up once each, after the rows are read:
	// the connection runs one query at a time.
	canon := map[string]string{}
	canonOf := func(jid string) string {
		c, ok := canon[jid]
		if !ok {
			c = s.Canon(ctx, jid)
			canon[jid] = c
		}
		return c
	}
	for _, r := range all {
		var them []receiptEntry
		if es, ok := receiptsOf(r.blob); ok {
			them = theirEntries(r.chat, s.me, es, canonOf)
		}
		status := int64(-1)
		if r.status.Valid {
			status = r.status.Int64
		}
		out[r.id] = stateOf(status, fromApple(r.date), them)
	}
	return nil
}

// stateOf combines ZMESSAGESTATUS with the other person's receipt entries.
// WhatsApp 26.45 sets ZMESSAGESTATUS on your messages to 1 when its server
// has one, 6 when it reached the phone of everyone it went to and 8 when
// they all read it; 0 on messages that keep no receipt, such as calls.
// Checked on a real copy, in groups, where reads are always kept: 512 of
// your 513 group messages at 8 had a read time for every member but one
// (you); at 6 most had reads from only some. A read beats a delivery, from
// either source; sent is the status alone.
func stateOf(status int64, date *time.Time, them []receiptEntry) receipt {
	var r receipt
	read, delivered := status == 8, status == 6
	for _, e := range them {
		if e.read >= 0 {
			read = true
			r.read = earliest(r.read, plusSeconds(date, e.read))
		}
		if e.delivered >= 0 {
			delivered = true
			r.delivered = earliest(r.delivered, plusSeconds(date, e.delivered))
		}
	}
	switch {
	case read:
		r.state = StateRead
	case delivered:
		r.state = StateDelivered
	case status == 1:
		r.state = StateSent
	default:
		r.state = StateUnknown
	}
	return r
}

// plusSeconds is date plus secs seconds; nil when date is unknown.
func plusSeconds(date *time.Time, secs int64) *time.Time {
	if date == nil {
		return nil
	}
	t := date.Add(time.Duration(secs) * time.Second)
	return &t
}

func earliest(a, b *time.Time) *time.Time {
	if a == nil || (b != nil && b.Before(*a)) {
		return b
	}
	return a
}

// theirEntries are the receipt entries of the person a direct chat is with:
// those whose JID is the chat's, or the other id of the same person (canon
// maps an @lid to its phone JID). When none is, because an @lid cannot be
// mapped, it is the one entry that is not you, if there is exactly one and
// you are known; else nothing. Your own entry is about your other devices.
func theirEntries(chatJID, me string, es []receiptEntry, canon func(string) string) []receiptEntry {
	chat := canon(chatJID)
	var them, notMe []receiptEntry
	for _, e := range es {
		if e.jid == "" {
			continue
		}
		c := canon(e.jid)
		if c == chat {
			them = append(them, e)
		} else if me != "" && c != me {
			notMe = append(notMe, e)
		}
	}
	if len(them) == 0 && len(notMe) == 1 {
		return notMe
	}
	return them
}

// receiptEntry is one person's part of a receipt.
type receiptEntry struct {
	jid string
	// delivered and read are seconds after the message's date (ZMESSAGEDATE)
	// at which it reached their phone and they read it; -1 when not recorded.
	delivered, read int64
}

// receiptsOf reads ZWAMESSAGEINFO.ZRECEIPTINFO, a protobuf message. In
// WhatsApp 26.45 field 2 repeats once per person the message went to, you
// included (for your other devices): 2.1 is their JID (see packedJID), 2.4
// the seconds from the message's date until it reached their phone and 2.5
// the seconds until they read it; 2.10 lists their devices. Field 3 is the
// send time in Unix seconds and field 7 holds reactions; neither is used.
// Checked on a real copy, in groups: in all 96,400 entries with both, 2.4
// was at most 2.5, and 99% of the members' next messages came after the
// message's date plus 2.5 seconds. ok is false when b does not parse.
func receiptsOf(b []byte) (es []receiptEntry, ok bool) {
	ok = pbFields(b, func(field, wire, _ uint64, data []byte) bool {
		if field != 2 || wire != 2 {
			return true
		}
		e := receiptEntry{delivered: -1, read: -1}
		ok := pbFields(data, func(field, wire, v uint64, data []byte) bool {
			switch {
			case field == 1 && wire == 2:
				e.jid = packedJID(data)
			case field == 4 && wire == 0:
				e.delivered = seconds(v)
			case field == 5 && wire == 0:
				e.read = seconds(v)
			}
			return true
		})
		es = append(es, e)
		return ok
	})
	if !ok {
		return nil, false
	}
	return es, true
}

// seconds is a delay from a receipt; -1 for a value no delay can have.
func seconds(v uint64) int64 {
	if v > 1<<31 {
		return -1
	}
	return int64(v)
}

// packedJID reads the JID of a receipt entry: a byte for the kind of id,
// 0x81 for a phone number (@s.whatsapp.net) and 0x8c for an @lid, then the
// digits two to a byte, the last half byte 0xF when their count is odd.
// Checked on a real copy: all 135,269 entries were one of the two kinds and
// decoded cleanly, and in direct chats each one to the chat's person or to
// you. "" when b is not such an id.
func packedJID(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	server := map[byte]string{0x81: "@s.whatsapp.net", 0x8c: "@lid"}[b[0]]
	if server == "" {
		return ""
	}
	digits := make([]byte, 0, 2*len(b))
	for i, x := range b[1:] {
		for j, n := range [2]byte{x >> 4, x & 15} {
			switch {
			case n <= 9:
				digits = append(digits, '0'+n)
			case n == 15 && i == len(b)-2 && j == 1:
				// padding, the very last half byte only
			default:
				return ""
			}
		}
	}
	return string(digits) + server
}

// pbFields calls fn with each field of a protobuf message: its number and
// wire type, and its value as a varint (wire type 0) or its bytes (wire
// type 2); fixed-size values are skipped. It is false when b is not a
// well-formed message or fn returns false.
func pbFields(b []byte, fn func(field, wire, v uint64, data []byte) bool) bool {
	for i := 0; i < len(b); {
		key, n := binary.Uvarint(b[i:])
		if n <= 0 {
			return false
		}
		i += n
		field, wire := key>>3, key&7
		if field == 0 {
			return false
		}
		switch wire {
		case 0:
			v, n := binary.Uvarint(b[i:])
			if n <= 0 {
				return false
			}
			i += n
			if !fn(field, wire, v, nil) {
				return false
			}
		case 1, 5:
			size := 8
			if wire == 5 {
				size = 4
			}
			if len(b)-i < size {
				return false
			}
			i += size
		case 2:
			l, n := binary.Uvarint(b[i:])
			if n <= 0 || l > uint64(len(b)-i-n) {
				return false
			}
			i += n
			if !fn(field, wire, 0, b[i:i+int(l)]) {
				return false
			}
			i += int(l)
		default:
			return false
		}
	}
	return true
}
