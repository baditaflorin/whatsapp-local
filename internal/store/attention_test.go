package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// attentionFixture adds to meFixture what unread, owe, followup and mentions
// read. Ana wrote last to you; Bogdan answered you and you wrote again;
// Mihai got your message and then only a system notice; your chat with
// yourself and a removed chat must not show. Bogdan mentions you by @lid in
// Survival Week 2027, Ana by number in her chat, and Ana's "@111112" is
// someone else whose number starts with yours.
func attentionFixture(t *testing.T) string {
	t.Helper()
	dir := meFixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`ALTER TABLE ZWACHATSESSION ADD COLUMN ZUNREADCOUNT INTEGER`,
		`ALTER TABLE ZWACHATSESSION ADD COLUMN ZLASTMESSAGETEXT TEXT`,
		`ALTER TABLE ZWACHATSESSION ADD COLUMN ZREMOVED INTEGER`,
		`UPDATE ZWACHATSESSION SET ZUNREADCOUNT = 3 WHERE Z_PK = 1`,
		`UPDATE ZWACHATSESSION SET ZUNREADCOUNT = 1, ZLASTMESSAGETEXT = 'Vin cu copiii la family week' WHERE Z_PK = 3`,
		`UPDATE ZWACHATSESSION SET ZUNREADCOUNT = -1 WHERE Z_PK = 2`,
		`INSERT INTO ZWACHATSESSION (Z_PK, ZCONTACTJID, ZPARTNERNAME, ZLASTMESSAGEDATE, ZARCHIVED, ZREMOVED) VALUES
			(7, '40722222222@s.whatsapp.net', NULL, `+ftoa(day(14))+`, 0, 0),
			(8, '40766666666@s.whatsapp.net', 'Mihai', `+ftoa(day(17))+`, 0, 0),
			(9, '40700000000@s.whatsapp.net', 'Florin', `+ftoa(day(18))+`, 0, 0),
			(10, '40788888888@s.whatsapp.net', 'Gone', `+ftoa(day(18))+`, 0, 1)`,
		`INSERT INTO ZWAMESSAGE VALUES
			(30, 7, 1, `+ftoa(day(12))+`, NULL, 'Vii in mai?', 0, NULL),
			(31, 7, 0, `+ftoa(day(13))+`, '40722222222@s.whatsapp.net', 'Poate', 0, NULL),
			(32, 7, 1, `+ftoa(day(14))+`, NULL, 'Spune-mi pana vineri', 0, NULL),
			(33, 8, 1, `+ftoa(day(15))+`, NULL, 'Ai primit pretul?', 0, NULL),
			(34, 8, 0, `+ftoa(day(17))+`, '40766666666@s.whatsapp.net', 'Security code changed', 10, NULL),
			(35, 9, 1, `+ftoa(day(18))+`, NULL, 'note to self', 0, NULL),
			(36, 10, 0, `+ftoa(day(18))+`, '40788888888@s.whatsapp.net', 'hello?', 0, NULL),
			(40, 1, 0, `+ftoa(day(21))+`, '111@g.us', '@11111 vii si tu? cu @99999, @77777, @88888, @40799999999 si @12345', 0, 2),
			(41, 2, 0, `+ftoa(day(22))+`, '222@g.us', '@111112 nu tu', 0, 5),
			(42, 1, 1, `+ftoa(day(22))+`, NULL, '@11111 test', 0, NULL),
			(43, 3, 0, `+ftoa(day(23))+`, '40711111111@s.whatsapp.net', 'salut @40700000000', 0, NULL)`,
	)
	exec(t, filepath.Join(dir, "LID.sqlite"), `INSERT INTO ZWAZACCOUNT VALUES (10, '88888@lid', '40712121212', '+40∙∙∙∙∙∙∙12', NULL)`)
	return dir
}

func openAt(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestUnreadChats(t *testing.T) {
	s := openAt(t, attentionFixture(t))
	cs, err := s.Chats(context.Background(), ChatFilter{Unread: true})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cs {
		got = append(got, c.Name+"="+ftoa(float64(c.Unread)))
	}
	if strings.Join(got, " ") != "Survival Week 2027=3 Ana Pop=1 Forbes Family=-1" {
		t.Fatalf("unread = %v", got)
	}
	if cs[1].LastText != "Vin cu copiii la family week" {
		t.Fatalf("Ana's preview = %q", cs[1].LastText)
	}
	if _, err := open(t).Chats(context.Background(), ChatFilter{Unread: true}); err == nil {
		t.Fatal("a snapshot without ZUNREADCOUNT should say so, not list nothing")
	}
}

func TestWaiting(t *testing.T) {
	s := openAt(t, attentionFixture(t))
	ctx := context.Background()
	names := func(ws []Waiting) string {
		var out []string
		for _, w := range ws {
			out = append(out, w.Chat.Name+":"+w.Last.Text)
		}
		return strings.Join(out, " | ")
	}

	owe, err := s.Waiting(ctx, WaitFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(owe); got != "Ana Pop:salut @40700000000" {
		t.Fatalf("owe = %s (the removed chat must not show)", got)
	}
	if owe[0].Phone != "+40711111111" || owe[0].Chat.Unread != 1 {
		t.Fatalf("owe[0] = %+v", owe[0])
	}

	// Mihai's last row is a system notice, so your message is the last one;
	// your chat with yourself is left out.
	fu, err := s.Waiting(ctx, WaitFilter{FromMe: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(fu); got != "Mihai:Ai primit pretul? | Bogdan Ionescu:Spune-mi pana vineri" {
		t.Fatalf("followup = %s", got)
	}
	mid := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	if fu, _ := s.Waiting(ctx, WaitFilter{FromMe: true, Until: mid}); names(fu) != "Bogdan Ionescu:Spune-mi pana vineri" {
		t.Fatalf("followup until 15 Nov = %s", names(fu))
	}
	if fu, _ := s.Waiting(ctx, WaitFilter{FromMe: true, Since: mid}); names(fu) != "Mihai:Ai primit pretul?" {
		t.Fatalf("followup since 15 Nov = %s", names(fu))
	}
	if fu, _ := s.Waiting(ctx, WaitFilter{FromMe: true, Limit: 1}); len(fu) != 1 || fu[0].Chat.Name != "Mihai" {
		t.Fatalf("followup limit 1 = %s", names(fu))
	}
}

func TestMentions(t *testing.T) {
	s := openAt(t, attentionFixture(t))
	ctx := context.Background()
	texts := func(ms []Message) string {
		var out []string
		for _, m := range ms {
			out = append(out, m.Sender+": "+m.Text)
		}
		return strings.Join(out, " | ")
	}
	ms, err := s.Mentions(ctx, MessageFilter{})
	if err != nil {
		t.Fatal(err)
	}
	// Dana and Elena have names; @lid 88888 has only a number; a bare
	// number and an unknown id stay digits.
	want := "Bogdan Ionescu: @you vii si tu? cu @Dana ~ hiker, @Elena V, @+40712121212, @40799999999 si @12345 | Ana Pop: salut @you"
	if got := texts(ms); got != want {
		t.Fatalf("mentions = %s\nwant       %s", got, want)
	}
	c, _ := s.FindChat(ctx, "Survival", KindGroup)
	if ms, _ := s.Mentions(ctx, MessageFilter{ChatID: c.ID}); len(ms) != 1 || ms[0].Sender != "Bogdan Ionescu" {
		t.Fatalf("mentions in Survival = %s", texts(ms))
	}
	if ms, _ := s.Mentions(ctx, MessageFilter{Limit: 1}); len(ms) != 1 || ms[0].Sender != "Ana Pop" {
		t.Fatalf("newest mention = %s", texts(ms))
	}
	if _, err := open(t).Mentions(ctx, MessageFilter{}); err == nil {
		t.Fatal("without knowing who you are, Mentions should say so")
	}
}

func TestStatusIsNotAChat(t *testing.T) {
	for _, jid := range []string{"40711111111@status", "99999@lid.status"} {
		if KindOf(jid) != KindStatus {
			t.Errorf("KindOf(%q) = %s, want status", jid, KindOf(jid))
		}
	}
}
