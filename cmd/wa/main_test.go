package main

import (
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func TestMessageText(t *testing.T) {
	for _, c := range []struct {
		m    store.Message
		want string
	}{
		{store.Message{Text: "salut"}, "salut"},
		{store.Message{Type: 1, Caption: "Quick poll"}, "[photo] Quick poll"},
		{store.Message{Type: 2, Caption: "the walk"}, "[video] the walk"},
		{store.Message{Type: 9, Caption: "x"}, "[media] x"},
		{store.Message{Type: 6}, "[message type 6, no text]"},
		{store.Message{Text: "join: https://chat.example/abc", Caption: "Hiking Club"}, "join: https://chat.example/abc\n[Hiking Club]"},
		{store.Message{Text: "see Hiking Club", Caption: "Hiking Club"}, "see Hiking Club"},
	} {
		if got := messageText(c.m); got != c.want {
			t.Errorf("messageText(%+v) = %q, want %q", c.m, got, c.want)
		}
	}
}

func TestOneLine(t *testing.T) {
	for _, c := range []struct {
		in   string
		max  int
		want string
	}{
		{"short", 10, "short"},
		{"first\nsecond", 10, "first …"},
		{"ăâîșț and more", 5, "ăâîșț …"},
		{"exactly10!", 10, "exactly10!"},
	} {
		if got := oneLine(c.in, c.max); got != c.want {
			t.Errorf("oneLine(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}

func TestChatLink(t *testing.T) {
	for _, c := range []struct{ digits, text, want string }{
		{"40712345678", "", "whatsapp://send?phone=40712345678"},
		{"40712345678", "Bună! Vii în mai? 2+2 & 50%", "whatsapp://send?phone=40712345678&text=Bun%C4%83%21%20Vii%20%C3%AEn%20mai%3F%202%2B2%20%26%2050%25"},
		{"40712345678", "line one\nline two", "whatsapp://send?phone=40712345678&text=line%20one%0Aline%20two"},
	} {
		if got := chatLink(c.digits, c.text); got != c.want {
			t.Errorf("chatLink(%q, %q) = %q, want %q", c.digits, c.text, got, c.want)
		}
	}
}

func TestPhoneTargets(t *testing.T) {
	for in, want := range map[string]string{"+40 712 345 678": "40712345678", "0040-712.345.678": "40712345678", "0712 345 678": "", "+40 71 2": ""} {
		if !phoneRE.MatchString(in) {
			t.Errorf("%q should read as a phone number", in)
			continue
		}
		got, err := intlDigits(in)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("intlDigits(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"Ana", "Ana 2", "40712345678@s.whatsapp.net"} {
		if phoneRE.MatchString(in) {
			t.Errorf("%q should not read as a phone number", in)
		}
	}
}

func TestPickPerson(t *testing.T) {
	ps := []store.Person{{Name: "Ana Pop", JID: "1@s.whatsapp.net"}, {Name: "Ana", JID: "2@s.whatsapp.net"}, {Name: "Ana", JID: "3@lid"}}
	if p, ok := pickPerson(ps[:1], "an"); !ok || p.JID != "1@s.whatsapp.net" {
		t.Errorf("one match should be picked: %+v %v", p, ok)
	}
	if _, ok := pickPerson(ps, "ana"); ok {
		t.Error("two people named Ana should be ambiguous")
	}
	if p, ok := pickPerson(ps, "3@lid"); !ok || p.JID != "3@lid" {
		t.Errorf("an exact JID should be picked: %+v %v", p, ok)
	}
	if p, ok := pickPerson(ps[:2], "ANA"); !ok || p.JID != "2@s.whatsapp.net" {
		t.Errorf("the one exact name should be picked: %+v %v", p, ok)
	}
}

func TestAgo(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	for _, c := range []struct {
		t    *time.Time
		want string
	}{{nil, "-"}, {at(5 * time.Minute), "5m"}, {at(30 * time.Hour), "30h"}, {at(72 * time.Hour), "3d"}} {
		if got := ago(c.t, now); got != c.want {
			t.Errorf("ago = %q, want %q", got, c.want)
		}
	}
}

func TestUnreadSummary(t *testing.T) {
	cs := []store.Chat{{Kind: store.KindPerson, Unread: 2}, {Kind: store.KindGroup, Unread: 40}, {Kind: store.KindGroup, Unread: -1}}
	want := "3 unread chats (1 person, 2 groups), 42 unread messages; 1 marked unread by you"
	if got := unreadSummary(cs); got != want {
		t.Errorf("unreadSummary = %q\nwant %q", got, want)
	}
	if got := people(1) + ", " + people(2); got != "1 person, 2 people" {
		t.Errorf("people = %q", got)
	}
	if got := unreadSummary(nil); got != "0 unread chats, 0 unread messages" {
		t.Errorf("unreadSummary(nil) = %q", got)
	}
}
