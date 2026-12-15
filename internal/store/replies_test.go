package store

import (
	"context"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// pb builds protobuf bytes from fields: a string is a length-delimited
// field, a uint64 a varint, a float64 a fixed 64-bit value.
func pb(fields ...any) []byte {
	var b []byte
	for i := 0; i < len(fields); i += 2 {
		f := uint64(fields[i].(int))
		switch v := fields[i+1].(type) {
		case string:
			b = binary.AppendUvarint(b, f<<3|2)
			b = binary.AppendUvarint(b, uint64(len(v)))
			b = append(b, v...)
		case uint64:
			b = binary.AppendUvarint(b, f<<3)
			b = binary.AppendUvarint(b, v)
		case float64:
			b = binary.AppendUvarint(b, f<<3|1)
			b = binary.LittleEndian.AppendUint64(b, uint64(v))
		}
	}
	return b
}

func TestQuoteOf(t *testing.T) {
	for _, c := range []struct {
		name  string
		blob  []byte
		want  quote
		quoth bool
	}{
		{"reply in the same chat", pb(19, "x", 211, uint64(1), 33, 2.5, 5, "AB12", 6, "1@lid"), quote{stanza: "AB12"}, true},
		{"private reply names the chat", pb(5, "AB12", 6, "1@lid", 7, "111@g.us"), quote{"AB12", "111@g.us"}, true},
		{"no quote", pb(19, "x", 68, "y"), quote{}, false},
		{"field 5 only inside another field", pb(19, string(pb(5, "AB12"))), quote{}, false},
		{"length past the end", append(pb(5, "AB12"), 0x3a, 0x40, 'x'), quote{}, false},
		{"group wire type", []byte{0x2b}, quote{}, false},
		{"empty", nil, quote{}, false},
	} {
		got, ok := quoteOf(c.blob)
		if got != c.want || ok != c.quoth {
			t.Errorf("%s: quoteOf = %+v, %v; want %+v, %v", c.name, got, ok, c.want, c.quoth)
		}
	}
}

// replyFixture adds what replies need to the plain fixture: stanza ids, a
// media table with metadata, and replies. Message 2 is yours, in Survival
// Week 2027; Ana answers it there and privately, and someone in Forbes
// Family quotes a message with the same stanza id that is not in that chat.
func replyFixture(t *testing.T) string {
	t.Helper()
	dir := fixture(t)
	hour := func(d, h int) string { return ftoa(day(d) + float64(h*3600)) }
	blob := func(fields ...any) string { return fmt.Sprintf("X'%x'", pb(fields...)) }
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZMEDIAITEM INTEGER`,
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZSTANZAID TEXT`,
		`CREATE TABLE ZWAMEDIAITEM (Z_PK INTEGER PRIMARY KEY, ZTITLE TEXT, ZMETADATA BLOB)`,
		`UPDATE ZWAMESSAGE SET ZSTANZAID = 'S' || Z_PK`,
		`INSERT INTO ZWAMEDIAITEM VALUES
			(10, NULL, `+blob(5, "S2", 6, "1@lid")+`),
			(11, NULL, `+blob(5, "S2", 6, "1@lid", 7, "111@g.us")+`),
			(12, NULL, `+blob(19, "x", 5, "S1", 6, "2@lid")+`),
			(13, NULL, `+blob(5, "S2", 6, "1@lid")+`),
			(14, NULL, `+blob(5, "GONE", 6, "1@lid")+`),
			(15, NULL, X'2affff'),
			(16, 'A link title', `+blob(68, "y")+`)`,
		`INSERT INTO ZWAMESSAGE VALUES
			(10, 1, 0, `+hour(19, 1)+`, '111@g.us', 'Count me in', 0, 1, 10, 'S10'),
			(11, 3, 0, `+hour(19, 2)+`, '40711111111@s.whatsapp.net', 'I can bring a tent', 0, NULL, 11, 'S11'),
			(12, 1, 0, `+hour(20, 1)+`, '111@g.us', 'Agreed', 0, 3, 12, 'S12'),
			(13, 2, 0, `+hour(19, 3)+`, '222@g.us', 'Not about your message', 0, 6, 13, 'S13'),
			(14, 1, 0, `+hour(19, 4)+`, '111@g.us', 'Quotes something older', 0, 2, 14, 'S14'),
			(15, 1, 0, `+hour(19, 5)+`, '111@g.us', 'Broken metadata', 0, 2, 15, 'S15'),
			(16, 1, 0, `+hour(19, 6)+`, '111@g.us', 'Just a link', 7, 2, 16, 'S16')`,
	)
	return dir
}

func TestReplies(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, replyFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	summary := func(ts []Thread) string {
		var parts []string
		for _, th := range ts {
			p := fmt.Sprintf("%d:", th.Message.ID)
			for _, r := range th.Replies {
				p += fmt.Sprintf(" %d/%s/%s", r.ID, r.Sender, r.Chat)
			}
			parts = append(parts, p)
		}
		return strings.Join(parts, " | ")
	}
	for _, c := range []struct {
		name string
		f    ReplyFilter
		want string
	}{
		{"all", ReplyFilter{}, "1: 12/Dana ~ hiker/Survival Week 2027 | 2: 10/Ana Pop/Survival Week 2027 11/Ana Pop/Ana Pop"},
		{"mine", ReplyFilter{Mine: true}, "2: 10/Ana Pop/Survival Week 2027 11/Ana Pop/Ana Pop"},
		{"newest one", ReplyFilter{Limit: 1}, "2: 10/Ana Pop/Survival Week 2027 11/Ana Pop/Ana Pop"},
		{"since after message 1", ReplyFilter{Since: time.Date(2026, 11, 18, 13, 0, 0, 0, time.UTC)}, "2: 10/Ana Pop/Survival Week 2027 11/Ana Pop/Ana Pop"},
		{"a chat whose messages nobody quoted", ReplyFilter{ChatID: 2}, ""},
		{"since after every message", ReplyFilter{Since: time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)}, ""},
	} {
		ts, err := s.Replies(ctx, c.f)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := summary(ts); got != c.want {
			t.Errorf("%s: replies = %q, want %q", c.name, got, c.want)
		}
	}
	ts, _ := s.Replies(ctx, ReplyFilter{Mine: true})
	if m := ts[0].Message; m.Sender != "me" || m.Text != "Eu organizez, data in mai" || ts[0].Replies[1].ChatJID != "40711111111@s.whatsapp.net" {
		t.Fatalf("thread = %+v", ts[0])
	}
	if _, err := open(t).Replies(ctx, ReplyFilter{}); err == nil {
		t.Fatal("a snapshot without media metadata should say so")
	}
}

func TestOverlap(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	survival, _ := s.FindChat(ctx, "Survival", KindGroup)
	family, _ := s.FindChat(ctx, "Forbes Family", KindGroup)
	names := func(ps []Shared) string {
		var out []string
		for _, p := range ps {
			out = append(out, fmt.Sprintf("%s/%d", p.Name, len(p.Groups)))
		}
		return strings.Join(out, " ")
	}
	both, err := s.Overlap(ctx, []Chat{survival, family}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Bogdan is in one group by number and in the other by @lid.
	if got := names(both); got != "Ana Pop/2 Bogdan Ionescu/2" {
		t.Fatalf("in both = %q", got)
	}
	if b := both[1]; b.Phone != "+40722222222" || b.JID != "40722222222@s.whatsapp.net" || strings.Join(b.Groups, ",") != "Survival Week 2027,Forbes Family" {
		t.Fatalf("Bogdan = %+v", b)
	}
	// Cristi left Survival Week 2027, so he is in neither.
	any1, _ := s.Overlap(ctx, []Chat{survival, family}, 1)
	if got := names(any1); got != "Ana Pop/2 Bogdan Ionescu/2 Dana ~ hiker/1 Elena V/1" {
		t.Fatalf("in at least one = %q", got)
	}
	if same, _ := s.Overlap(ctx, []Chat{survival, survival}, 0); len(same) != 3 {
		t.Fatalf("one group named twice = %q, want its 3 members", names(same))
	}
}

func TestNameLess(t *testing.T) {
	names := []string{"", "bogdan", "", "Ana"}
	sort.SliceStable(names, func(i, j int) bool { return nameLess(names[i], names[j]) })
	if got := strings.Join(names, ","); got != "Ana,bogdan,," {
		t.Fatalf("sorted = %q, want named people first", got)
	}
}

func TestActivity(t *testing.T) {
	dir := fixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		// A group event about Ana, and an old message from Cristi, who left.
		`INSERT INTO ZWAMESSAGE VALUES (30, 1, 0, `+ftoa(day(20))+`, '111@g.us', 'joined', 6, 1),
			(31, 1, 0, `+ftoa(day(10))+`, '111@g.us', 'Old news', 0, 4)`,
	)
	ctx := context.Background()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, _ := s.FindChat(ctx, "Survival", KindGroup)
	rows := func(since time.Time) string {
		as, err := s.Activity(ctx, c, since)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range as {
			last := "-"
			if a.Last != nil {
				last = a.Last.Format("02")
			}
			r := fmt.Sprintf("%s=%d@%s", a.Name, a.Messages, last)
			if !a.Member {
				r += "(left)"
			}
			out = append(out, r)
		}
		return strings.Join(out, " ")
	}
	// The plain fixture cannot tell which member you are: you are "me".
	if got, want := rows(time.Time{}), "Dana ~ hiker=1@20 me=1@19 Bogdan Ionescu=1@18 Cristi=1@10(left) Ana Pop=0@-"; got != want {
		t.Fatalf("ever = %q, want %q", got, want)
	}
	if got, want := rows(time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)), "Dana ~ hiker=1@20 me=1@19 Bogdan Ionescu=0@18 Ana Pop=0@-"; got != want {
		t.Fatalf("since 19 Nov = %q, want %q", got, want)
	}
}
