package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// WrittenCounts on the attention fixture, plus a second chat of Bogdan's
// under his @lid (55555@lid is his number 40722222222 in the address book)
// with a message each way and a call entry.
func TestWrittenCounts(t *testing.T) {
	dir := attentionFixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`INSERT INTO ZWACHATSESSION (Z_PK, ZCONTACTJID, ZPARTNERNAME, ZLASTMESSAGEDATE, ZARCHIVED, ZREMOVED) VALUES
			(11, '55555@lid', NULL, `+ftoa(day(21))+`, 0, 0)`,
		`INSERT INTO ZWAMESSAGE VALUES
			(50, 11, 1, `+ftoa(day(20))+`, NULL, 'a', 0, NULL),
			(51, 11, 0, `+ftoa(day(21))+`, '55555@lid', 'b', 0, NULL),
			(52, 11, 0, `+ftoa(day(21))+`, '55555@lid', 'call', 59, NULL)`)
	s := openAt(t, dir)
	ctx := context.Background()
	const ana, bogdan, mihai = "40711111111@s.whatsapp.net", "40722222222@s.whatsapp.net", "40766666666@s.whatsapp.net"

	all, err := s.WrittenCounts(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	// Groups, the removed chat, the system notice (Mihai, type 10) and the
	// call entry (type 59) do not count; Bogdan's two chats count together.
	for jid, want := range map[string]Written{ana: {0, 2}, bogdan: {3, 2}, mihai: {1, 0}} {
		if all[jid] != want {
			t.Errorf("%s: %+v, want %+v", jid, all[jid], want)
		}
	}
	for _, jid := range []string{"40788888888@s.whatsapp.net", "111@g.us", "222@g.us", "55555@lid"} {
		if w, ok := all[jid]; ok {
			t.Errorf("%s should have no entry, got %+v", jid, w)
		}
	}

	// Since is inclusive: Bogdan's message at noon on the 14th counts from
	// noon on the 14th, and not a second later.
	noon14 := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	got, err := s.WrittenCounts(ctx, noon14)
	if err != nil {
		t.Fatal(err)
	}
	for jid, want := range map[string]Written{ana: {0, 2}, bogdan: {2, 1}, mihai: {1, 0}} {
		if got[jid] != want {
			t.Errorf("since the 14th, %s: %+v, want %+v", jid, got[jid], want)
		}
	}
	got, _ = s.WrittenCounts(ctx, noon14.Add(time.Second))
	if got[bogdan] != (Written{1, 1}) {
		t.Errorf("a second after noon on the 14th, Bogdan: %+v, want {1 1}", got[bogdan])
	}
	if got, _ = s.WrittenCounts(ctx, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)); len(got) != 0 {
		t.Errorf("nothing was written in December: %+v", got)
	}
}
