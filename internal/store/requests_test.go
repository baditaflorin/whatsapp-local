package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// requestsFixture is graphFixture with two groups of people waiting to be
// let in. In TEDx Global Speakers (chat 21), as WhatsApp 26.45 writes it (a
// ZMESSAGETYPE 6 notice of event type 38 about an inactive member):
//   - Radu asked on 14 Nov (and in Other Group, chat 22, on 16 Nov) and has a
//     direct chat: he wrote first with a link, a call of yours came after
//     that, you wrote on 15 Nov, he answered on 16 and 17 Nov;
//   - Ioana asked on 18 Nov; an ordinary message with event type 2 follows
//     that is not a notice;
//   - Eli asked on 12 Nov, left on 13 Nov and asked again on 19 Nov;
//   - Anon, known only by @lid, asked on 12 and on 20 Nov;
//   - Vlad asked and was added on 16 Nov; Ula asked and is an active member
//     now with no event; Sorin asked and was removed on 17 Nov; Old asked
//     long before the window; and you, by @lid, asked too.
func requestsFixture(t *testing.T) string {
	t.Helper()
	dir := graphFixture(t)
	at := func(d, h int) string { return ftoa(day(d) + float64(h*3600)) }
	notice := func(id, chat int, g string, member, d, h, typ int) string {
		return fmt.Sprintf("(%d, %d, 0, %s, '%s', NULL, 6, %d, %d)", id, chat, at(d, h), g, member, typ)
	}
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`INSERT INTO ZWACHATSESSION (Z_PK, ZCONTACTJID, ZPARTNERNAME, ZLASTMESSAGEDATE, ZARCHIVED, ZREMOVED) VALUES
			(21, '555@g.us', 'TEDx Global Speakers', `+at(20, 0)+`, 0, 0),
			(22, '556@g.us', 'Other Group', `+at(16, 0)+`, 0, 0),
			(31, '40731000002@s.whatsapp.net', NULL, `+at(17, 1)+`, 0, 0)`,
		`INSERT INTO ZWAGROUPMEMBER (Z_PK, ZCHATSESSION, ZMEMBERJID, ZISADMIN, ZISACTIVE) VALUES
			(100, 21, '31001@lid', 0, 0), (101, 21, '31002@lid', 0, 0), (102, 21, '31003@lid', 0, 0),
			(103, 21, '31004@lid', 0, 1), (104, 21, '31005@lid', 0, 0), (105, 21, '31006@lid', 0, 0),
			(106, 21, '31007@lid', 0, 0), (107, 21, '11111@lid', 0, 0), (108, 21, '31008@lid', 0, 0),
			(109, 22, '31002@lid', 0, 0)`,
		`INSERT INTO ZWAPROFILEPUSHNAME (Z_PK, ZJID, ZPUSHNAME) VALUES (10, '31001@lid', 'Ioana Req'), (11, '31002@lid', 'Radu Req'),
			(12, '31006@lid', 'Anon Six'), (13, '31008@lid', 'Eli Again'), (14, '31003@lid', 'Vlad Req')`,
		`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZFROMJID, ZTEXT, ZMESSAGETYPE, ZGROUPMEMBER, ZGROUPEVENTTYPE) VALUES
			`+strings.Join([]string{
			notice(200, 21, "555@g.us", 101, 14, 0, 38),
			notice(201, 21, "555@g.us", 100, 18, 0, 38),
			notice(202, 21, "555@g.us", 102, 15, 0, 38),
			notice(203, 21, "555@g.us", 102, 16, 0, 2),
			notice(204, 21, "555@g.us", 103, 15, 0, 38),
			notice(205, 21, "555@g.us", 104, 15, 0, 38),
			notice(206, 21, "555@g.us", 104, 17, 0, 7),
			notice(207, 21, "555@g.us", 105, 12, 0, 38),
			notice(208, 21, "555@g.us", 105, 20, 0, 38),
			notice(209, 21, "555@g.us", 106, -9, 0, 38),
			notice(210, 21, "555@g.us", 107, 16, 0, 38),
			notice(211, 21, "555@g.us", 108, 12, 0, 38),
			notice(212, 21, "555@g.us", 108, 13, 0, 3),
			notice(213, 21, "555@g.us", 108, 19, 0, 38),
			notice(214, 22, "556@g.us", 109, 16, 0, 38),
		}, ",\n\t\t\t")+`,
			(215, 21, 0, `+at(19, 0)+`, '555@g.us', 'salut', 0, 100, 2)`,
		`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZFROMJID, ZTEXT, ZMESSAGETYPE) VALUES
			(220, 31, 0, `+at(14, 1)+`, '40731000002@s.whatsapp.net', 'Salut, vreau in grup https://early.example', 0),
			(221, 31, 1, `+at(14, 2)+`, NULL, NULL, 59),
			(222, 31, 1, `+at(15, 1)+`, NULL, 'Salut, trimite un link', 0),
			(223, 31, 0, `+at(16, 1)+`, '40731000002@s.whatsapp.net', 'Uite: https://example.org/radu, multumesc', 0),
			(224, 31, 0, `+at(17, 1)+`, '40731000002@s.whatsapp.net', 'si www.radu.ro.', 0)`,
	)
	exec(t, filepath.Join(dir, "LID.sqlite"),
		`INSERT INTO ZWAZACCOUNT VALUES (30, '31001@lid', '40731000001', '+40∙∙∙∙∙∙∙01', NULL),
			(31, '31002@lid', '40731000002', '+40∙∙∙∙∙∙∙02', NULL),
			(32, '31008@lid', '40731000008', '+40∙∙∙∙∙∙∙08', NULL),
			(33, '31003@lid', '40731000003', '+40∙∙∙∙∙∙∙03', NULL)`)
	return dir
}

func requestSummary(rs []JoinRequest) string {
	var out []string
	for _, r := range rs {
		out = append(out, fmt.Sprintf("%s|%s|%s|%s|asked=%d|dm=%d", r.Time.Format("02T15"), r.Group, r.Name, r.Phone, r.Asked, r.DirectMessages))
	}
	return strings.Join(out, "\n")
}

func TestJoinRequests(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, requestsFixture(t))
	since := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)

	// Waiting, oldest request first. Left out: Vlad (added after asking, not
	// active in the row), Ula (active now), Sorin (removed), Old (before the
	// window), you, and Ioana's "salut", which is a message, not a notice.
	rs, err := s.JoinRequests(ctx, RequestFilter{Since: since})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"14T12|TEDx Global Speakers|Radu Req|+40731000002|asked=1|dm=4",
		"16T12|Other Group|Radu Req|+40731000002|asked=1|dm=4",
		"18T12|TEDx Global Speakers|Ioana Req|+40731000001|asked=1|dm=0",
		"19T12|TEDx Global Speakers|Eli Again|+40731000008|asked=1|dm=0",
		"20T12|TEDx Global Speakers|Anon Six||asked=2|dm=0",
	}, "\n")
	if got := requestSummary(rs); got != want {
		t.Fatalf("JoinRequests =\n%s\nwant\n%s", got, want)
	}
	if rs[0].JID != "40731000002@s.whatsapp.net" || rs[0].GroupJID != "555@g.us" || rs[4].JID != "31006@lid" {
		t.Fatalf("JIDs = %q %q %q", rs[0].JID, rs[0].GroupJID, rs[4].JID)
	}

	// One group.
	c, err := s.FindChat(ctx, "Other Group", KindGroup)
	if err != nil {
		t.Fatal(err)
	}
	one, err := s.JoinRequests(ctx, RequestFilter{ChatID: c.ID, Since: since})
	if err != nil {
		t.Fatal(err)
	}
	if got := requestSummary(one); got != "16T12|Other Group|Radu Req|+40731000002|asked=1|dm=4" {
		t.Fatalf("Other Group = %s", got)
	}

	// A later window sees only what came in it: Eli's first request and
	// his leaving are behind it, Anon's first request too.
	late, err := s.JoinRequests(ctx, RequestFilter{Since: time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if got := requestSummary(late); got != "19T12|TEDx Global Speakers|Eli Again|+40731000008|asked=1|dm=0\n20T12|TEDx Global Speakers|Anon Six||asked=1|dm=0" {
		t.Fatalf("since 19 Nov = %s", got)
	}

	// And a window that is long enough finds Old, whose notice is older.
	all, err := s.JoinRequests(ctx, RequestFilter{Since: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 6 || all[0].Time.Format("02T15") != "22T12" {
		t.Fatalf("since 1 Oct = %d requests, first %v", len(all), all[0].Time)
	}
}

func TestJoinRequestsNeedsEvents(t *testing.T) {
	// A snapshot without group events says so instead of listing nobody.
	if _, err := open(t).JoinRequests(context.Background(), RequestFilter{Since: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}); err == nil {
		t.Fatal("a snapshot without ZGROUPEVENTTYPE should say so")
	}
}

func TestExchangeSince(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, requestsFixture(t))
	req := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	show := func(e Exchange) string {
		f := func(t *time.Time) string {
			if t == nil {
				return "-"
			}
			return t.Format("02T15")
		}
		return fmt.Sprintf("you=%s they=%s last=%s links=%v", f(e.YouWrote), f(e.TheyWrote), f(e.TheirLast), e.Links)
	}

	// Your first message is the one on 15 Nov: the call on the 14th is not a
	// message, and his link from before it is not an answer to you. By number
	// or by @lid it is one person.
	for _, jid := range []string{"40731000002@s.whatsapp.net", "31002@lid"} {
		e, err := s.ExchangeSince(ctx, jid, req)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := show(e), "you=15T13 they=16T13 last=17T13 links=[https://example.org/radu www.radu.ro]"; got != want {
			t.Fatalf("ExchangeSince(%s) = %s, want %s", jid, got, want)
		}
	}
	// After the 16th you wrote nothing, so there is nothing to answer.
	e, err := s.ExchangeSince(ctx, "31002@lid", time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got := show(e); got != "you=- they=- last=17T13 links=[]" {
		t.Fatalf("after your message = %s", got)
	}
	// Nobody wrote to Ioana.
	e, err = s.ExchangeSince(ctx, "31001@lid", req)
	if err != nil {
		t.Fatal(err)
	}
	if got := show(e); got != "you=- they=- last=- links=[]" {
		t.Fatalf("Ioana = %s", got)
	}
}
