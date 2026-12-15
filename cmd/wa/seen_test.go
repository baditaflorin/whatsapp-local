package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// receiptFor is a made-up ZRECEIPTINFO blob with one entry for a phone
// number: field 2 holds the packed number (0x81, then two digits a byte,
// 0xF padding), then field 4 (delivered after N s) and, if read >= 0,
// field 5 (read after N s).
func receiptFor(number string, delivered, read uint64, isRead bool) string {
	id := []byte{0x81}
	for i := 0; i < len(number); i += 2 {
		lo := byte(15)
		if i+1 < len(number) {
			lo = number[i+1] - '0'
		}
		id = append(id, (number[i]-'0')<<4|lo)
	}
	var e []byte
	e = append(e, 0x0a, byte(len(id)))
	e = append(e, id...)
	e = binary.AppendUvarint(append(e, 0x20), delivered)
	if isRead {
		e = binary.AppendUvarint(append(e, 0x28), read)
	}
	blob := append([]byte{0x12, byte(len(e))}, e...)
	return fmt.Sprintf("X'%x'", blob)
}

// seenStore writes a made-up snapshot: Ana Pop read your last message an
// hour after it was sent, Ana Popescu only got it, Dana's phone has not,
// Bogdan read his (no time kept) and Cristi answered his. Many older
// messages to Ana Popescu were only delivered, as when your own read
// receipts are off.
func seenStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "ChatStorage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	older := []string{}
	for i := 0; i < 60; i++ {
		older = append(older, fmt.Sprintf("(%d, 2, 1, %s, NULL, 'older %d', 0, 6, NULL)", 100+i, nov(2, 0), i))
	}
	for _, q := range []string{
		`CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZCONTACTJID TEXT, ZPARTNERNAME TEXT, ZLASTMESSAGEDATE REAL)`,
		`CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZISFROMME INTEGER, ZMESSAGEDATE REAL,
			ZFROMJID TEXT, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZMESSAGESTATUS INTEGER, ZMESSAGEINFO INTEGER)`,
		`CREATE TABLE ZWAMESSAGEINFO (Z_PK INTEGER PRIMARY KEY, ZRECEIPTINFO BLOB)`,
		`INSERT INTO ZWACHATSESSION VALUES
			(1, '40711111111@s.whatsapp.net', 'Ana Pop', ` + nov(19, 12) + `),
			(2, '40712222222@s.whatsapp.net', 'Ana Popescu', ` + nov(18, 12) + `),
			(3, '99999@lid', 'Dana', ` + nov(17, 12) + `),
			(4, '40713333333@s.whatsapp.net', 'Bogdan', ` + nov(16, 12) + `),
			(5, '40714444444@s.whatsapp.net', 'Cristi', ` + nov(15, 13) + `)`,
		`INSERT INTO ZWAMESSAGEINFO VALUES (1, ` + receiptFor("40711111111", 1, 3600, true) + `),
			(2, ` + receiptFor("40712222222", 5, 0, false) + `)`,
		`INSERT INTO ZWAMESSAGE VALUES
			(1, 1, 1, ` + nov(19, 12) + `, NULL, 'Vii in mai?', 0, 6, 1),
			(2, 2, 1, ` + nov(18, 12) + `, NULL, 'Ai primit pretul?', 0, 6, 2),
			(3, 3, 1, ` + nov(17, 12) + `, NULL, 'Salut', 0, 1, NULL),
			(4, 4, 1, ` + nov(16, 12) + `, NULL, 'Mergem?', 0, 8, NULL),
			(5, 5, 1, ` + nov(15, 12) + `, NULL, 'Vii?', 0, 8, NULL),
			(6, 5, 0, ` + nov(15, 13) + `, '40714444444@s.whatsapp.net', 'Da', 0, 6, NULL),` +
			strings.Join(older, ",\n"),
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	s, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func seen(t *testing.T, s *store.Store, o opts, pos ...string) (string, error) {
	t.Helper()
	if o.since == "" {
		o.since = "2026-11-01"
	}
	since, err := parseWhen(o.since)
	if err != nil {
		t.Fatal(err)
	}
	until, err := parseWhen(o.until)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	err = runSeen(context.Background(), &b, s, "", pos, o, since, until)
	return b.String(), err
}

func TestSeenCommand(t *testing.T) {
	s := seenStore(t)
	out, err := seen(t, s, opts{})
	if err != nil {
		t.Fatal(err)
	}
	read := time.Date(2026, 11, 19, 13, 0, 0, 0, time.UTC)
	wants(t, "wa seen", out,
		"2 people read your last message and have not answered (sent since 2026-11-01); "+
			"not answered either: 1 only delivered, 1 not delivered yet (--all shows them)\n",
		"Note: WhatsApp recorded a read for only 3 of the 64 messages",
		"SENT", "READ", "YOUR MESSAGE",
		datetime(&read), "Ana Pop ", "+40711111111", "Vii in mai?",
		"read ", "Bogdan", "Mergem?")
	for _, gone := range []string{"Ana Popescu", "Dana", "Cristi", "delivered  "} {
		if strings.Contains(out, gone+" ") || strings.Contains(out, gone+"\t") {
			t.Fatalf("wa seen shows %q, which is not a read without an answer:\n%s", gone, out)
		}
	}
	if strings.Index(out, "Ana Pop ") > strings.Index(out, "Bogdan") {
		t.Fatalf("newest first:\n%s", out)
	}

	out, err = seen(t, s, opts{all: true})
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "wa seen --all", out, "not answered either: 1 only delivered, 1 not delivered yet\n",
		"delivered", "Ana Popescu", "not delivered", "Dana")
	if strings.Contains(out, "--all shows them") || strings.Contains(out, "Cristi") {
		t.Fatalf("wa seen --all:\n%s", out)
	}

	out, err = seen(t, s, opts{limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "wa seen --limit 1", out, "2 people read", "; newest 1 shown", "Ana Pop ")
	if strings.Contains(out, "Bogdan") {
		t.Fatalf("wa seen --limit 1:\n%s", out)
	}

	out, err = seen(t, s, opts{since: "2026-11-17", until: "2026-11-19"})
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "wa seen between", out, "0 people read your last message and have not answered (sent between 2026-11-17 and 2026-11-19); "+
		"not answered either: 1 only delivered, 1 not delivered yet")

	out, err = seen(t, s, opts{json: true, all: true})
	if err != nil {
		t.Fatal(err)
	}
	var j struct {
		Unanswered store.ReceiptCounts `json:"unanswered"`
		Direct     store.ReceiptCounts `json:"all_direct_messages"`
		Note       string              `json:"note"`
		Chats      []store.SeenChat    `json:"chats"`
	}
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if j.Unanswered != (store.ReceiptCounts{Read: 2, Delivered: 1, Sent: 1}) || j.Direct != (store.ReceiptCounts{Read: 3, Delivered: 61, Sent: 1}) ||
		j.Note == "" || len(j.Chats) != 4 || j.Chats[0].State != store.StateRead || j.Chats[0].ReadAt == nil || !j.Chats[0].ReadAt.Equal(read) {
		t.Fatalf("wa seen --json --all = %s", out)
	}
	out, err = seen(t, s, opts{json: true, since: "2026-11-20"})
	if err != nil || !strings.Contains(out, `"chats": []`) {
		t.Fatalf("no chats should be an empty list: %v\n%s", err, out)
	}

	if _, err := seen(t, s, opts{}, "Ana"); !errors.Is(err, errUsage) {
		t.Fatalf("wa seen Ana: err = %v, want a usage error", err)
	}
	if !strings.Contains(helpText(), "  wa seen    [--since D]") {
		t.Fatal("wa help does not list wa seen")
	}
}

func TestSeenSince(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	given := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if got := seenSince(opts{}, time.Time{}, now); !got.Equal(time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("default since = %v, want 30 days before now", got)
	}
	if got := seenSince(opts{since: "2026-11-01"}, given, now); !got.Equal(given) {
		t.Errorf("since = %v, want the one given", got)
	}
}

func TestReceiptNote(t *testing.T) {
	for _, c := range []struct {
		c    store.ReceiptCounts
		note bool
	}{
		{store.ReceiptCounts{Read: 0, Delivered: 20}, true},
		{store.ReceiptCounts{Read: 0, Delivered: 19, Sent: 50, Unknown: 50}, false}, // too few to tell
		{store.ReceiptCounts{Read: 1, Delivered: 20}, true},                         // 1 in 21
		{store.ReceiptCounts{Read: 2, Delivered: 38}, false},                        // 1 in 20
		{store.ReceiptCounts{Read: 30, Delivered: 10}, false},
	} {
		if got := receiptNote(c.c); (got != "") != c.note {
			t.Errorf("receiptNote(%+v) = %q, want a note: %v", c.c, got, c.note)
		}
	}
	if got := receiptNote(store.ReceiptCounts{Read: 1, Delivered: 30}); !strings.Contains(got, "only 1 of the 31 messages") {
		t.Errorf("receiptNote = %q", got)
	}
}

func TestReadCell(t *testing.T) {
	at := time.Date(2026, 11, 19, 13, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		c    store.SeenChat
		want string
	}{
		{store.SeenChat{State: store.StateRead, ReadAt: &at}, datetime(&at)},
		{store.SeenChat{State: store.StateRead}, "read"},
		{store.SeenChat{State: store.StateDelivered, DeliveredAt: &at}, "delivered"},
		{store.SeenChat{State: store.StateSent}, "not delivered"},
		{store.SeenChat{State: store.StateUnknown}, "no receipt"},
	} {
		if got := readCell(c.c); got != c.want {
			t.Errorf("readCell(%s) = %q, want %q", c.c.State, got, c.want)
		}
	}
	h := seenHeader(store.ReceiptCounts{Read: 1, Unknown: 2}, at, time.Time{}, 1, 1, false)
	if want := "1 person read your last message and has not answered (sent since 2026-11-19); not answered either: 2 with no receipt (--all shows them)"; h != want {
		t.Errorf("seenHeader = %q\nwant %q", h, want)
	}
}
