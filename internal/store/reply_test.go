package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// inboxFixture is attentionFixture with quoted replies: Bogdan answers in
// Survival Week 2027 to your message 2, once before you wrote there again
// (50) and once after (51), and privately to your message 32 (52).
func inboxFixture(t *testing.T) string {
	t.Helper()
	dir := attentionFixture(t)
	at := func(d, h int) string { return ftoa(day(d) + float64(h*3600)) }
	blob := func(fields ...any) string { return fmt.Sprintf("X'%x'", pb(fields...)) }
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZMEDIAITEM INTEGER`,
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZSTANZAID TEXT`,
		`CREATE TABLE ZWAMEDIAITEM (Z_PK INTEGER PRIMARY KEY, ZTITLE TEXT, ZMETADATA BLOB)`,
		`UPDATE ZWAMESSAGE SET ZSTANZAID = 'S' || Z_PK`,
		`INSERT INTO ZWAMEDIAITEM VALUES
			(50, NULL, `+blob(5, "S2", 6, "11111@lid")+`),
			(51, NULL, `+blob(5, "S2", 6, "11111@lid")+`),
			(52, NULL, `+blob(5, "S32", 6, "40700000000@s.whatsapp.net")+`)`,
		`INSERT INTO ZWAMESSAGE VALUES
			(50, 1, 0, `+at(21, 1)+`, '111@g.us', 'Raspuns vechi', 0, 2, 50, 'S50'),
			(51, 1, 0, `+at(23, 1)+`, '111@g.us', 'Da, vin', 0, 2, 51, 'S51'),
			(52, 7, 0, `+at(24, 0)+`, '40722222222@s.whatsapp.net', 'Bine, vin', 0, NULL, 52, 'S52')`,
	)
	return dir
}

func TestThread(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, inboxFixture(t))
	c, err := s.FindChat(ctx, "Survival Week 2027", "")
	if err != nil {
		t.Fatal(err)
	}
	ms, err := s.Thread(ctx, c, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		g := fmt.Sprintf("%d %s: %s", m.ID, m.Sender, m.Text)
		if m.Quote != nil {
			g += fmt.Sprintf(" <%d %s>", m.Quote.ID, m.Quote.Sender)
		}
		got = append(got, g)
	}
	want := []string{
		"1 Bogdan Ionescu: Cine vine la survival week? 100% eu",
		"2 me: Eu organizez, data in mai",
		"3 Dana ~ hiker: ",
		"40 Bogdan Ionescu: @you vii si tu? cu @Dana ~ hiker, @Elena V, @+40712121212, @40799999999 si @12345",
		"50 Bogdan Ionescu: Raspuns vechi <2 me>",
		"42 me: @you test",
		"51 Bogdan Ionescu: Da, vin <2 me>",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("thread =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if ms[4].Quote.Text != "Eu organizez, data in mai" {
		t.Fatalf("quote = %+v", ms[4].Quote)
	}
	if ms, _ := s.Thread(ctx, c, 2); len(ms) != 2 || ms[0].ID != 42 || ms[1].ID != 51 {
		t.Fatalf("last 2 = %+v", ms)
	}
	// A copy without media metadata still reads, without quotes.
	plain := open(t)
	c, _ = plain.FindChat(ctx, "Survival Week 2027", "")
	if ms, err := plain.Thread(ctx, c, 10); err != nil || len(ms) != 3 || ms[1].Quote != nil {
		t.Fatalf("plain thread = %+v, %v", ms, err)
	}
}

func TestInbox(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, inboxFixture(t))
	summary := func(as []Ask) string {
		var parts []string
		for _, a := range as {
			parts = append(parts, fmt.Sprintf("%s[%s]%d%s", a.Chat.Name, strings.Join(a.Why, ","), a.Last.ID, a.Phone))
		}
		return strings.Join(parts, " | ")
	}
	for _, c := range []struct {
		name  string
		since time.Time
		want  string
	}{
		{"everything", time.Time{},
			"Bogdan Ionescu[wrote last,replied to you]52+40722222222 | Survival Week 2027[replied to you]51 | " +
				"Ana Pop[wrote last,mentioned you]43+40711111111 | Forbes Family[marked unread]0"},
		// After Ana's message: her chat drops out; a chat you marked unread
		// stays whenever you marked it.
		{"since 23 Nov 12:30", time.Date(2026, 11, 23, 12, 30, 0, 0, time.UTC),
			"Bogdan Ionescu[wrote last,replied to you]52+40722222222 | Survival Week 2027[replied to you]51 | Forbes Family[marked unread]0"},
		// After Bogdan's reply in the group: it is older than --since.
		{"since 23 Nov 13:30", time.Date(2026, 11, 23, 13, 30, 0, 0, time.UTC),
			"Bogdan Ionescu[wrote last,replied to you]52+40722222222 | Forbes Family[marked unread]0"},
	} {
		as, err := s.Inbox(ctx, c.since)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := summary(as); got != c.want {
			t.Errorf("%s: inbox =\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
	// Without media metadata, unread marks or a known you, the inbox is
	// only who wrote last.
	as, err := open(t).Inbox(ctx, time.Time{})
	if err != nil || summary(as) != "Ana Pop[wrote last]4+40711111111" {
		t.Fatalf("plain inbox = %q, %v", summary(as), err)
	}
}

func TestCanonPhoneChatsWith(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, inboxFixture(t))
	if got := s.Canon(ctx, "55555@lid"); got != "40722222222@s.whatsapp.net" {
		t.Fatalf("Canon(lid) = %q", got)
	}
	if got := s.Canon(ctx, "111@g.us"); got != "111@g.us" {
		t.Fatalf("Canon(group) = %q", got)
	}
	if got := s.PhoneOf(ctx, "55555@lid"); got != "+40722222222" {
		t.Fatalf("PhoneOf(lid) = %q", got)
	}
	if got := s.PhoneOf(ctx, "12345@lid"); got != "" {
		t.Fatalf("PhoneOf(unknown lid) = %q", got)
	}
	if got := s.NameOf(ctx, "40722222222@s.whatsapp.net"); got != "Bogdan Ionescu" {
		t.Fatalf("NameOf = %q", got)
	}
	cs, err := s.ChatsWith(ctx, "55555@lid")
	if err != nil || len(cs) != 1 || cs[0].ID != 7 {
		t.Fatalf("ChatsWith(lid) = %+v, %v", cs, err)
	}
	if _, err := s.ChatsWith(ctx, "40799999999@s.whatsapp.net"); err == nil {
		t.Fatal("ChatsWith(a number with no chat) should fail")
	}
}
