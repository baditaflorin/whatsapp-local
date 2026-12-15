package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pack is a JID as a receipt entry holds it: 0x81 for a phone number, 0x8c
// for an @lid, then the digits two to a byte, padded with 0xF.
func pack(jid string) string {
	user, server, _ := strings.Cut(jid, "@")
	b := []byte{0x81}
	if server == "lid" {
		b[0] = 0x8c
	}
	for i := 0; i < len(user); i += 2 {
		lo := byte(15)
		if i+1 < len(user) {
			lo = user[i+1] - '0'
		}
		b = append(b, (user[i]-'0')<<4|lo)
	}
	return string(b)
}

// entry is one person's part of a receipt: their packed JID, two devices,
// then fields such as 4 (delivered after N seconds) and 5 (read after N).
func entry(jid string, fields ...any) string {
	dev := string(pb(1, uint64(0), 2, uint64(0)))
	return string(pb(append([]any{1, pack(jid), 10, dev, 10, dev}, fields...)...))
}

// receipt is a ZRECEIPTINFO blob as a SQL literal: a send time, a reaction
// and the entries.
func receiptBlob(entries ...string) string {
	fields := []any{3, uint64(1795000000), 4, uint64(2), 7, string(pb(1, string(pb(1, "STANZA", 3, "+1"))))}
	for _, e := range entries {
		fields = append(fields, 2, e)
	}
	return fmt.Sprintf("X'%x'", pb(fields...))
}

func TestPackedJID(t *testing.T) {
	for _, c := range []struct {
		name string
		b    string
		want string
	}{
		{"phone, odd digit count", pack("40712340001@s.whatsapp.net"), "40712340001@s.whatsapp.net"},
		{"lid, even digit count", pack("12345678901234@lid"), "12345678901234@lid"},
		{"phone, even digit count", pack("407123400012@s.whatsapp.net"), "407123400012@s.whatsapp.net"},
		{"unknown kind of id", "\x82\x40\x7f", ""},
		{"padding before the end", "\x81\x4f\x07", ""},
		{"padding in the high half", "\x81\x40\xf7", ""},
		{"a half byte that is no digit", "\x81\x4a", ""},
		{"kind only", "\x81", ""},
		{"empty", "", ""},
	} {
		if got := packedJID([]byte(c.b)); got != c.want {
			t.Errorf("%s: packedJID = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestReceiptsOf(t *testing.T) {
	str := func(es []receiptEntry) string {
		var out []string
		for _, e := range es {
			out = append(out, fmt.Sprintf("%s/%d/%d", e.jid, e.delivered, e.read))
		}
		return strings.Join(out, " ")
	}
	fixed32 := []byte{0x1d, 1, 2, 3, 4} // field 3, wire type 5
	for _, c := range []struct {
		name string
		blob []byte
		want string
		ok   bool
	}{
		{"two entries among other fields", pb(3, uint64(1795000000), 2, entry("40700000000@s.whatsapp.net", 4, uint64(0)),
			7, string(pb(1, "r")), 2, entry("55555@lid", 4, uint64(2), 5, uint64(600)), 6, 1.5),
			"40700000000@s.whatsapp.net/0/-1 55555@lid/2/600", true},
		{"read at once is a read", pb(2, entry("1@lid", 4, uint64(0), 5, uint64(0))), "1@lid/0/0", true},
		{"no delivery yet", pb(2, entry("1@lid")), "1@lid/-1/-1", true},
		{"a delay no delay can have", pb(2, entry("1@lid", 5, uint64(1)<<40)), "1@lid/-1/-1", true},
		{"fixed-size fields are skipped", append(fixed32, pb(2, entry("1@lid", 4, uint64(9)))...), "1@lid/9/-1", true},
		{"field 2 that is a number", pb(2, uint64(7)), "", true},
		{"empty", nil, "", true},
		{"length past the end", append(pb(2, entry("1@lid")), 0x12, 0x40, 1), "", false},
		{"length one past the end", []byte{0x12, 0x02, 0x01}, "", false},
		{"broken entry", pb(2, "\x0a\x40"), "", false},
		{"group wire type", []byte{0x13}, "", false},
		{"fixed64 cut short", []byte{0x19, 1, 2}, "", false},
		{"field number 0", []byte{0x00, 0x01}, "", false},
	} {
		es, ok := receiptsOf(c.blob)
		if got := str(es); got != c.want || ok != c.ok {
			t.Errorf("%s: receiptsOf = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestStateOf(t *testing.T) {
	sent := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	at := func(r receipt) string {
		f := func(t *time.Time) string {
			if t == nil {
				return "-"
			}
			return t.Format("15:04:05")
		}
		return r.state + " " + f(r.read) + " " + f(r.delivered)
	}
	e := func(delivered, read int64) receiptEntry {
		return receiptEntry{jid: "1@lid", delivered: delivered, read: read}
	}
	for _, c := range []struct {
		name   string
		status int64
		date   *time.Time
		them   []receiptEntry
		want   string
	}{
		{"read by status, no time", 8, &sent, nil, "read - -"},
		{"read in the receipt, status behind", 6, &sent, []receiptEntry{e(2, 600)}, "read 12:10:00 12:00:02"},
		{"read the same second", 6, &sent, []receiptEntry{e(0, 0)}, "read 12:00:00 12:00:00"},
		{"the earlier of two ids", 6, &sent, []receiptEntry{e(5, 900), e(1, 300)}, "read 12:05:00 12:00:01"},
		{"delivered by status", 6, &sent, nil, "delivered - -"},
		{"delivered in the receipt, status behind", 1, &sent, []receiptEntry{e(60, -1)}, "delivered - 12:01:00"},
		{"no status column", -1, &sent, []receiptEntry{e(60, -1)}, "delivered - 12:01:00"},
		{"sent", 1, &sent, []receiptEntry{e(-1, -1)}, "sent - -"},
		{"no receipt", 0, &sent, nil, "unknown - -"},
		{"a status not known here", 13, &sent, nil, "unknown - -"},
		{"read without a date", -1, nil, []receiptEntry{e(1, 2)}, "read - -"},
	} {
		if got := at(stateOf(c.status, c.date, c.them)); got != c.want {
			t.Errorf("%s: stateOf = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTheirEntries(t *testing.T) {
	canon := func(j string) string {
		if j == "55555@lid" {
			return "40722222222@s.whatsapp.net"
		}
		return j
	}
	me, ana := receiptEntry{jid: "40700000000@s.whatsapp.net"}, receiptEntry{jid: "40711111111@s.whatsapp.net", read: 1}
	lid, other := receiptEntry{jid: "55555@lid", read: 2}, receiptEntry{jid: "77777@lid", read: 3}
	jids := func(es []receiptEntry) string {
		var out []string
		for _, e := range es {
			out = append(out, e.jid)
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		name, chat, me string
		es             []receiptEntry
		want           string
	}{
		{"the chat's JID", "40711111111@s.whatsapp.net", me.jid, []receiptEntry{me, ana}, ana.jid},
		{"the other id of the chat's person", "40722222222@s.whatsapp.net", me.jid, []receiptEntry{lid, me}, lid.jid},
		{"an @lid chat, a phone entry", "55555@lid", me.jid, []receiptEntry{me, {jid: "40722222222@s.whatsapp.net"}}, "40722222222@s.whatsapp.net"},
		{"unmapped: the one entry not you", "40733333333@s.whatsapp.net", me.jid, []receiptEntry{me, other}, other.jid},
		{"unmapped, two candidates", "40733333333@s.whatsapp.net", me.jid, []receiptEntry{me, other, ana}, ""},
		{"unmapped, you unknown", "40733333333@s.whatsapp.net", "", []receiptEntry{me, other}, ""},
		{"only you", "40733333333@s.whatsapp.net", me.jid, []receiptEntry{me}, ""},
		{"an id that did not decode", "40733333333@s.whatsapp.net", me.jid, []receiptEntry{me, {}}, ""},
	} {
		if got := jids(theirEntries(c.chat, c.me, c.es, canon)); got != c.want {
			t.Errorf("%s: theirEntries = %q, want %q", c.name, got, c.want)
		}
	}
}

// seenFixture adds receipts to attentionFixture. Your last messages: Bogdan
// read yours (his entry is under his @lid), Mihai's status says read, Ioana
// only got it (your own entry says read, for your other devices), Radu's
// phone has not, Sorin's chat has no receipt, Tudor (an @lid chat) read it,
// Vlad read it under an @lid the snapshot cannot map, and Xenia's receipt
// is broken. Wanda answered; your chat with yourself and a removed chat are
// left out though read.
func seenFixture(t *testing.T) string {
	t.Helper()
	dir := attentionFixture(t)
	me := "40700000000@s.whatsapp.net"
	at := func(d int, secs int) string { return ftoa(day(d) + float64(secs)) }
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZMESSAGESTATUS INTEGER`,
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZMESSAGEINFO INTEGER`,
		`CREATE TABLE ZWAMESSAGEINFO (Z_PK INTEGER PRIMARY KEY, ZMESSAGE INTEGER, ZRECEIPTINFO BLOB)`,
		`UPDATE ZWAMESSAGE SET ZMESSAGESTATUS = 6, ZMESSAGEINFO = 1 WHERE Z_PK = 32`,
		`UPDATE ZWAMESSAGE SET ZMESSAGESTATUS = 8 WHERE Z_PK IN (33, 35)`,
		`INSERT INTO ZWACHATSESSION (Z_PK, ZCONTACTJID, ZPARTNERNAME, ZLASTMESSAGEDATE, ZARCHIVED, ZREMOVED) VALUES
			(11, '40712340001@s.whatsapp.net', 'Ioana', `+at(16, 0)+`, 0, 0),
			(12, '40712340002@s.whatsapp.net', 'Radu', `+at(17, 0)+`, 0, 0),
			(13, '40712340003@s.whatsapp.net', 'Sorin', `+at(18, 0)+`, 0, 0),
			(14, '12345678901234@lid', 'Tudor', `+at(19, 0)+`, 0, 0),
			(15, '40712340005@s.whatsapp.net', 'Vlad', `+at(20, 0)+`, 0, 0),
			(16, '40712340006@s.whatsapp.net', 'Wanda', `+at(17, 0)+`, 0, 0),
			(17, '40712340007@s.whatsapp.net', 'Removed', `+at(19, 0)+`, 0, 1),
			(18, '40712340008@s.whatsapp.net', 'Xenia', `+at(21, 0)+`, 0, 0)`,
		`INSERT INTO ZWAMESSAGEINFO VALUES
			(1, 32, `+receiptBlob(entry(me, 4, uint64(0)), entry("55555@lid", 4, uint64(2), 5, uint64(600)))+`),
			(2, 50, `+receiptBlob(entry(me, 4, uint64(0), 5, uint64(5)), entry("40712340001@s.whatsapp.net", 4, uint64(60)))+`),
			(3, 51, `+receiptBlob(entry(me, 4, uint64(0)), string(pb(1, pack("40712340002@s.whatsapp.net"))))+`),
			(4, 53, `+receiptBlob(entry("12345678901234@lid", 4, uint64(1), 5, uint64(7200)))+`),
			(5, 54, `+receiptBlob(entry(me, 4, uint64(0)), entry("777000111@lid", 5, uint64(30)))+`),
			(6, 58, X'2affff')`,
		`INSERT INTO ZWAMESSAGE VALUES
			(50, 11, 1, `+at(16, 0)+`, NULL, 'Vii la drumetie?', 0, NULL, 6, 2),
			(51, 12, 1, `+at(17, 0)+`, NULL, 'Ai vazut traseul?', 0, NULL, 1, 3),
			(52, 13, 1, `+at(18, 0)+`, NULL, 'Ai vazut?', 0, NULL, 0, NULL),
			(53, 14, 1, `+at(19, 0)+`, NULL, 'Ne vedem in mai', 0, NULL, 6, 4),
			(54, 15, 1, `+at(20, 0)+`, NULL, 'Confirmi?', 0, NULL, 6, 5),
			(55, 16, 1, `+at(16, -21600)+`, NULL, 'Mergem?', 0, NULL, 8, NULL),
			(56, 16, 0, `+at(17, 0)+`, '40712340006@s.whatsapp.net', 'Da', 0, NULL, 6, NULL),
			(57, 17, 1, `+at(19, 0)+`, NULL, 'Salut', 0, NULL, 8, NULL),
			(58, 18, 1, `+at(21, 0)+`, NULL, 'Te astept', 0, NULL, 6, 6)`,
	)
	return dir
}

func TestSeen(t *testing.T) {
	s := openAt(t, seenFixture(t))
	ctx := context.Background()
	if s.Me() != "40700000000@s.whatsapp.net" {
		t.Fatalf("the fixture needs to know you: Me() = %q", s.Me())
	}
	show := func(cs []SeenChat) string {
		f := func(t *time.Time) string {
			if t == nil {
				return "-"
			}
			return t.UTC().Format("02 15:04:05")
		}
		var out []string
		for _, c := range cs {
			out = append(out, fmt.Sprintf("%s:%s:%s:%s", c.Chat.Name, c.State, f(c.ReadAt), f(c.DeliveredAt)))
		}
		return strings.Join(out, " | ")
	}
	all, err := s.Seen(ctx, WaitFilter{})
	if err != nil {
		t.Fatal(err)
	}
	want := "Xenia:delivered:-:- | Vlad:read:20 12:00:30:- | Tudor:read:19 14:00:00:19 12:00:01 | " +
		"Sorin:unknown:-:- | Radu:sent:-:- | Ioana:delivered:-:16 12:01:00 | Mihai:read:-:- | " +
		"Bogdan Ionescu:read:14 12:10:00:14 12:00:02"
	if got := show(all); got != want {
		t.Fatalf("Seen =\n  %s\nwant\n  %s", got, want)
	}
	if c := all[1]; c.Phone != "+40712340005" || c.Last.Text != "Confirmi?" || !c.Last.FromMe {
		t.Fatalf("Vlad = %+v", c)
	}
	// The window is the sending time of your last message.
	from, to := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	if got := show(mustSeen(t, s, WaitFilter{Since: from, Until: to})); got != "Tudor:read:19 14:00:00:19 12:00:01 | Sorin:unknown:-:- | Radu:sent:-:-" {
		t.Fatalf("Seen 17 to 20 Nov = %s", got)
	}
	// FromMe is always on: Ana wrote last and is not here.
	if got := show(mustSeen(t, s, WaitFilter{FromMe: false, Since: time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)})); got != "" {
		t.Fatalf("Seen since 22 Nov = %s, want nothing (Ana wrote last)", got)
	}
}

func mustSeen(t *testing.T, s *Store, f WaitFilter) []SeenChat {
	t.Helper()
	cs, err := s.Seen(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func TestReceiptCounts(t *testing.T) {
	s := openAt(t, seenFixture(t))
	ctx := context.Background()
	// Every message you wrote in a direct chat, not only the last ones: your
	// first to Bogdan has no receipt, Wanda's was read, so was the one in the
	// removed chat; your chat with yourself is left out.
	c, err := s.ReceiptCounts(ctx, time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if c != (ReceiptCounts{Read: 6, Delivered: 2, Sent: 1, Unknown: 2}) {
		t.Fatalf("ReceiptCounts = %+v", c)
	}
	c, err = s.ReceiptCounts(ctx, time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if c != (ReceiptCounts{Read: 4, Delivered: 1, Sent: 1, Unknown: 1}) {
		t.Fatalf("ReceiptCounts 16 to 21 Nov = %+v", c)
	}
}

func TestSeenWithoutReceipts(t *testing.T) {
	ctx := context.Background()
	// No status column and no receipt table: say what is missing.
	s := openAt(t, attentionFixture(t))
	if _, err := s.Seen(ctx, WaitFilter{}); err == nil || !strings.Contains(err.Error(), "ZMESSAGESTATUS") {
		t.Fatalf("Seen without receipts: err = %v", err)
	}
	if _, err := s.ReceiptCounts(ctx, time.Time{}, time.Time{}); err == nil || !strings.Contains(err.Error(), "ZRECEIPTINFO") {
		t.Fatalf("ReceiptCounts without receipts: err = %v", err)
	}
	// The status alone is enough.
	dir := attentionFixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZMESSAGESTATUS INTEGER`,
		`UPDATE ZWAMESSAGE SET ZMESSAGESTATUS = 8 WHERE Z_PK = 32`,
		`UPDATE ZWAMESSAGE SET ZMESSAGESTATUS = 1 WHERE Z_PK = 33`)
	cs, err := openAt(t, dir).Seen(ctx, WaitFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].State != StateSent || cs[1].State != StateRead || cs[1].ReadAt != nil {
		t.Fatalf("Seen by status only = %+v", cs)
	}
	// A receipt table no message points to, and no status: nothing to go on.
	dir = attentionFixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`CREATE TABLE ZWAMESSAGEINFO (Z_PK INTEGER PRIMARY KEY, ZRECEIPTINFO BLOB)`)
	if _, err := openAt(t, dir).Seen(ctx, WaitFilter{}); err == nil || !strings.Contains(err.Error(), "keeps no delivery or read receipts") {
		t.Fatalf("Seen with an unlinked receipt table: err = %v", err)
	}
}
