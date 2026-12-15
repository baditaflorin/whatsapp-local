package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPromiseIn(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"Îți trimit mâine oferta.", "îți trimit"},
		{"Iti trimit maine oferta", "îți trimit"}, // no diacritics
		{"ÎȚI TRIMIT MÂINE", "îți trimit"},
		{"Îţi trimit diseară", "îți trimit"}, // ţ with a cedilla
		{"O să-ți trimit poza", "o să-ți trimit"},
		{"o sa-ti trimit poza", "o să-ți trimit"},
		{"Ți-l trimit acum", "ți-l trimit"},
		{"Le trimit mâine", "trimit mâine"},
		{"Mâine.\nÎți trimit\n", "îți trimit"},
		{"Revin cu detalii", "revin cu"},
		{"Ok. Revin!", "revin"},
		{"Verific și revin", "revin"}, // the first phrase of the list names it
		{"Te anunț până vineri", "te anunț"},
		{"Mă uit diseară peste el", "mă uit"},
		{"Nu, îți trimit eu", "îți trimit"},       // the negation is another clause
		{"Îți trimit mâine, bine?", "îți trimit"}, // a tag question
		{"I'll send the photos tonight", "I'll send"},
		{"I’ll send it", "I'll send"},
		{"Ill send it", "I'll send"},
		{"I will send it tomorrow", "I will send"},
		{"We will send the invoice", "will send"},
		{"Will get back to you soon", "will get back to you"},
		{"Let me check and I'll let you know", "let me check"},

		// Not promises.
		{"", ""},
		{"Revine mâine", ""},             // a longer word
		{"Previn asta", ""},              // a word that ends in one
		{"Trimite-mi te rog adresa", ""}, // they are to send
		{"Îmi trimiți?", ""},
		{"Îți trimit mâine?", ""}, // a question
		{"I'll send it?", ""},
		{"Nu te sun azi", ""}, // a negation
		{"N-o să-ți trimit nimic", ""},
		{"Nu știu dacă îți trimit", ""},
		{"Îmi revin greu după drum", ""}, // I recover
		{"Revin acasă pe 20", ""},
		{"Te anunț că nu vin", ""}, // I let you know that
		{"Mă uit la film", ""},
		{"They will send it", ""},
		{"I'll get back home late", ""},
		{"I won't send it", ""},
		{"Did you send it?", ""},
	} {
		if got := promiseIn(c.text); got != c.want {
			t.Errorf("promiseIn(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

// Every phrase of the list finds itself, so none hides behind another.
func TestPromisePhrasesFindThemselves(t *testing.T) {
	for _, p := range promisePhrases {
		if got := promiseIn(p.text); got != p.text {
			t.Errorf("promiseIn(%q) = %q", p.text, got)
		}
		if len(p.words) == 0 {
			t.Errorf("%q has no words", p.text)
		}
	}
}

func TestFollowUpKind(t *testing.T) {
	for _, c := range []struct {
		typ  int64
		text string
		want string
	}{
		{0, "Uite", "text"},
		{0, "Uite: https://example.org/x", "link"},
		{0, "pe www.example.org", "link"},
		{1, "", "photo"},
		{2, "", "video"},
		{3, "", "voice"},
		{4, "", "contact"},
		{5, "", "location"},
		{7, "https://example.org", "link"},
		{8, "oferta.pdf", "file"},
		{15, "", "sticker"},
		{46, "", "poll"},
		{14, "", ""},
		{59, "", ""},
	} {
		if got := followUpKind(c.typ, c.text); got != c.want {
			t.Errorf("followUpKind(%d, %q) = %q, want %q", c.typ, c.text, got, c.want)
		}
	}
}

// promiseFixture is meFixture (you are 40700000000) with promises of yours:
// to Ana, kept with a file and a link (100) and still open (103); to
// Bogdan in his @lid chat, kept with a photo in his number chat (110); in
// Survival Week 2027, followed by your message 2 (120); in Forbes Family,
// open (121: after it only a row of a type wa does not know); and in a photo's caption in Retreat 2027, followed by a link
// whose preview title promises too (160, 161). Not counted: Ana's own
// promise, a note to yourself, a broadcast list, a group event and the
// messages in Davos that only look like promises.
func promiseFixture(t *testing.T) string {
	t.Helper()
	dir := meFixture(t)
	at := func(d, sec int) string { return ftoa(day(d) + float64(sec)) }
	cols := "(Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZFROMJID, ZTEXT, ZMESSAGETYPE, ZGROUPMEMBER, ZMEDIAITEM)"
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZMEDIAITEM INTEGER`,
		`CREATE TABLE ZWAMEDIAITEM (Z_PK INTEGER PRIMARY KEY, ZTITLE TEXT)`,
		`INSERT INTO ZWAMEDIAITEM VALUES (1, 'Îți trimit și restul diseară'), (2, 'I will send you a postcard')`,
		`INSERT INTO ZWACHATSESSION VALUES (11, '55555@lid', NULL, `+at(14, 0)+`, 0, NULL),
			(12, '40722222222@s.whatsapp.net', 'Bogdan Ionescu', `+at(15, 0)+`, 0, NULL),
			(13, '40700000000@s.whatsapp.net', 'Florin', `+at(18, 0)+`, 0, NULL)`,
		`INSERT INTO ZWAMESSAGE `+cols+` VALUES
			(100, 3, 1, `+at(10, 0)+`, NULL, 'Îți trimit mâine oferta.', 0, NULL, NULL),
			(101, 3, 1, `+at(11, 0)+`, NULL, NULL, 8, NULL, NULL),
			(102, 3, 1, `+at(11, 60)+`, NULL, 'Uite si linkul: https://example.org/oferta', 0, NULL, NULL),
			(103, 3, 1, `+at(12, 0)+`, NULL, 'Revin cu detalii', 0, NULL, NULL),
			(104, 3, 0, `+at(13, 0)+`, '40711111111@s.whatsapp.net', 'Ok, mersi', 0, NULL, NULL),
			(150, 3, 0, `+at(9, 0)+`, '40711111111@s.whatsapp.net', 'Îți trimit mâine', 0, NULL, NULL),
			(110, 11, 1, `+at(14, 0)+`, NULL, 'I’ll send the photos tonight', 0, NULL, NULL),
			(111, 12, 1, `+at(15, 0)+`, NULL, NULL, 1, NULL, NULL),
			(120, 1, 1, `+at(16, 0)+`, NULL, 'Vă anunț până vineri cine vine', 0, NULL, NULL),
			(121, 2, 1, `+at(21, 0)+`, NULL, 'Vă trimit poza diseară', 0, NULL, NULL),
			(122, 2, 0, `+at(22, 0)+`, '222@g.us', 'Super', 0, 5, NULL),
			(123, 2, 0, `+at(22, 60)+`, '222@g.us', 'joined', 6, 5, NULL),
			(124, 2, 1, `+at(23, 0)+`, NULL, NULL, 59, NULL, NULL),
			(130, 13, 1, `+at(18, 0)+`, NULL, 'Îți trimit mâine', 0, NULL, NULL),
			(131, 4, 1, `+at(18, 0)+`, NULL, 'I will send the program', 0, NULL, NULL),
			(140, 5, 1, `+at(5, 0)+`, NULL, 'Trimite-mi te rog adresa', 0, NULL, NULL),
			(141, 5, 1, `+at(5, 60)+`, NULL, 'Îmi trimiți?', 0, NULL, NULL),
			(142, 5, 1, `+at(5, 120)+`, NULL, 'Revine mâine', 0, NULL, NULL),
			(143, 5, 1, `+at(5, 180)+`, NULL, 'Îți trimit mâine?', 0, NULL, NULL),
			(144, 5, 1, `+at(5, 240)+`, NULL, 'Nu te sun azi', 0, NULL, NULL),
			(145, 5, 1, `+at(5, 300)+`, NULL, 'Mă uit la film', 0, NULL, NULL),
			(146, 5, 1, `+at(5, 360)+`, NULL, 'They will send it', 0, NULL, NULL),
			(160, 6, 1, `+at(6, 0)+`, NULL, NULL, 1, NULL, 1),
			(161, 6, 1, `+at(7, 0)+`, NULL, 'https://example.org', 7, NULL, 2),
			(162, 6, 1, `+at(8, 0)+`, NULL, 'Îți trimit', 6, NULL, NULL)`,
	)
	return dir
}

func TestPromises(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, promiseFixture(t))
	summary := func(ps []Promise) string {
		var out []string
		for _, p := range ps {
			kinds := strings.Join(p.After.Kinds, ",")
			if kinds == "" {
				kinds = "-"
			}
			out = append(out, fmt.Sprintf("%d %s %s %s yours=%d theirs=%d", p.ID, p.Phrase, p.State, kinds, p.After.Yours, p.After.Theirs))
		}
		return strings.Join(out, "\n")
	}
	for _, c := range []struct {
		name string
		f    PromiseFilter
		want []string
	}{
		{"all", PromiseFilter{}, []string{
			"121 vă trimit open - yours=0 theirs=1",
			"120 vă anunț followed_up text yours=1 theirs=2",
			"110 I'll send followed_up photo yours=1 theirs=0",
			"103 revin cu open - yours=0 theirs=2",
			"100 îți trimit followed_up file,link,text yours=3 theirs=2",
			"160 îți trimit followed_up link yours=1 theirs=0",
		}},
		{"since 13 Nov", PromiseFilter{Since: time.Date(2026, 11, 13, 0, 0, 0, 0, time.UTC)}, []string{
			"121 vă trimit open - yours=0 theirs=1",
			"120 vă anunț followed_up text yours=1 theirs=2",
			"110 I'll send followed_up photo yours=1 theirs=0",
		}},
		// A person's chat is one chat under either id.
		{"Bogdan by @lid", PromiseFilter{ChatJID: "55555@lid"}, []string{"110 I'll send followed_up photo yours=1 theirs=0"}},
		{"Bogdan by number", PromiseFilter{ChatJID: "40722222222@s.whatsapp.net"}, []string{"110 I'll send followed_up photo yours=1 theirs=0"}},
		{"Ana", PromiseFilter{ChatJID: "40711111111@s.whatsapp.net"}, []string{
			"103 revin cu open - yours=0 theirs=2",
			"100 îți trimit followed_up file,link,text yours=3 theirs=2",
		}},
		{"a chat without promises", PromiseFilter{ChatJID: "333@g.us"}, nil},
	} {
		ps, err := s.Promises(ctx, c.f)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got, want := summary(ps), strings.Join(c.want, "\n"); got != want {
			t.Errorf("%s: promises =\n%s\nwant\n%s", c.name, got, want)
		}
	}
	ps, _ := s.Promises(ctx, PromiseFilter{})
	if p := ps[2]; p.ChatJID != "55555@lid" || p.Text != "I’ll send the photos tonight" || p.Sender != "me" ||
		p.After.FirstYours == nil || !p.After.FirstYours.Equal(time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("Bogdan's promise = %+v", p)
	}
	if p := ps[5]; p.Caption != "Îți trimit și restul diseară" || p.Type != 1 {
		t.Fatalf("the caption's promise = %+v", p)
	}
	// A copy without media items reads too.
	if ps, err := open(t).Promises(ctx, PromiseFilter{}); err != nil || len(ps) != 0 {
		t.Fatalf("plain fixture: %+v, %v", ps, err)
	}
}
