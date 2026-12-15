package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// graphFixture is inboxFixture with group events and more direct chats.
//
// Events (ZMESSAGETYPE 6) as WhatsApp 26.45 writes them, ZGROUPMEMBER being
// the member the event is about: Elena joins Survival Week 2027 by link;
// Dana adds Bogdan there; Cristi leaves; Ana removes Mihai (by @lid) from
// Forbes Family; Elena changes number there (old @lid 12121, new 77777);
// Ana renames Forbes Family (type 1, not decoded); someone adds you to Davos
// (type 12) and Ana adds you, by your @lid, to Retreat 2027; Dana joined
// Survival long before the window; Bogdan, by @lid, is added to Forbes
// Family by nobody named.
//
// Direct chats: Bogdan also writes from his @lid chat, and you wrote him in
// December 2025; Elena writes by @lid and by number. In Survival you and
// Bogdan both write on 21 and 22 Nov, and you Reply to his first message.
// Dana is in Forbes Family by number.
func graphFixture(t *testing.T) string {
	t.Helper()
	dir := inboxFixture(t)
	at := func(d, h int) string { return ftoa(day(d) + float64(h*3600)) }
	blob := func(fields ...any) string { return fmt.Sprintf("X'%x'", pb(fields...)) }
	dec2025 := ftoa(float64(time.Date(2025, 12, 20, 12, 0, 0, 0, time.UTC).Unix() - appleEpoch))
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZGROUPEVENTTYPE INTEGER`,
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZTOJID TEXT`,
		`INSERT INTO ZWACHATSESSION (Z_PK, ZCONTACTJID, ZPARTNERNAME, ZLASTMESSAGEDATE, ZARCHIVED, ZREMOVED) VALUES
			(11, '55555@lid', NULL, `+at(16, 0)+`, 0, 0),
			(12, '77777@lid', NULL, `+at(10, 0)+`, 0, 0),
			(13, '40755555555@s.whatsapp.net', NULL, `+at(11, 1)+`, 0, 0)`,
		`INSERT INTO ZWAGROUPMEMBER (Z_PK, ZCHATSESSION, ZMEMBERJID, ZISADMIN, ZISACTIVE) VALUES
			(30, 1, '77777@lid', 0, 1), (31, 2, '66666@lid', 0, 0), (32, 2, '12121@lid', 0, 0),
			(33, 2, '40744444444@s.whatsapp.net', 0, 1)`,
		`INSERT INTO ZWAMEDIAITEM (Z_PK, ZMETADATA) VALUES (53, `+blob(5, "S1", 6, "40722222222@s.whatsapp.net")+`)`,
		`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZFROMJID, ZTEXT, ZMESSAGETYPE, ZGROUPMEMBER, ZGROUPEVENTTYPE, ZTOJID) VALUES
			(60, 1, 0, `+at(16, 0)+`, '111@g.us', NULL, 6, 30, 15, NULL),
			(61, 1, 0, `+at(17, 0)+`, '111@g.us', '99999@lid', 6, 2, 2, NULL),
			(62, 1, 0, `+at(18, 1)+`, '111@g.us', NULL, 6, 4, 3, NULL),
			(63, 2, 0, `+at(19, 0)+`, '222@g.us', '40711111111@s.whatsapp.net', 6, 31, 7, NULL),
			(64, 2, 0, `+at(20, 0)+`, '222@g.us', '77777@lid', 6, 32, 9, NULL),
			(65, 2, 0, `+at(11, 0)+`, '222@g.us', 'Forbes Family 2027', 6, 5, 1, NULL),
			(66, 5, 0, `+at(12, 0)+`, '333@g.us', NULL, 6, NULL, 12, '40700000000@s.whatsapp.net'),
			(67, 1, 0, `+at(2, 0)+`, '111@g.us', NULL, 6, 3, 15, NULL),
			(68, 6, 0, `+at(13, 0)+`, '444@g.us', '40711111111@s.whatsapp.net', 6, 23, 2, NULL),
			(69, 2, 0, `+at(21, 0)+`, '222@g.us', NULL, 6, 6, 2, NULL),
			(70, 11, 0, `+at(16, 0)+`, '55555@lid', 'Din chatul lid', 0, NULL, NULL, NULL),
			(71, 1, 1, `+at(21, 2)+`, NULL, 'Super', 0, NULL, NULL, NULL),
			(72, 1, 0, `+at(22, 2)+`, '111@g.us', 'Ok', 0, 2, NULL, NULL),
			(74, 7, 1, `+dec2025+`, NULL, 'Vechi', 0, NULL, NULL, NULL),
			(75, 12, 0, `+at(10, 0)+`, '77777@lid', 'Salut din lid', 0, NULL, NULL, NULL),
			(76, 13, 1, `+at(11, 0)+`, NULL, 'Salut', 0, NULL, NULL, NULL),
			(77, 13, 0, `+at(11, 1)+`, '40755555555@s.whatsapp.net', 'Hei', 0, NULL, NULL, NULL)`,
		`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZTEXT, ZMESSAGETYPE, ZMEDIAITEM) VALUES
			(73, 1, 1, `+at(22, 3)+`, 'Raspuns', 0, 53)`,
		`UPDATE ZWAMESSAGE SET ZSTANZAID = 'S' || Z_PK WHERE ZSTANZAID IS NULL`,
	)
	exec(t, filepath.Join(dir, "LID.sqlite"),
		`INSERT INTO ZWAZACCOUNT VALUES (20, '66666@lid', '40766666666', '+40∙∙∙∙∙∙∙66', NULL),
			(21, '12121@lid', '40798989898', '+40∙∙∙∙∙∙∙98', NULL)`)
	return dir
}

func TestEventKind(t *testing.T) {
	want := map[int64]string{2: EventAdded, 3: EventLeft, 7: EventRemoved, 9: EventNumberChanged, 15: EventJoinedLink,
		0: "", 1: "", 4: "", 6: "", 12: "", 30: "", 50: ""}
	for typ, w := range want {
		if got := eventKind(typ); got != w {
			t.Errorf("eventKind(%d) = %q, want %q", typ, got, w)
		}
	}
}

func eventSummary(es []GroupEvent) string {
	var out []string
	for _, e := range es {
		r := fmt.Sprintf("%s %s: %s %s %s", e.Time.Format("02T15"), e.Group, e.What, e.Name, e.Phone)
		if e.By != "" {
			r += " by=" + e.By
		}
		if e.OldPhone != "" {
			r += " was=" + e.OldPhone
		}
		out = append(out, r+fmt.Sprintf(" d=%d g=%d", e.DirectMessages, e.SharedGroups))
	}
	return strings.Join(out, "\n")
}

func TestGroupEvents(t *testing.T) {
	s := openAt(t, graphFixture(t))
	ctx := context.Background()
	since := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	j, err := s.GroupEvents(ctx, EventFilter{Since: since})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"21T12 Forbes Family: added Bogdan Ionescu +40722222222 d=6 g=2",
		"20T12 Forbes Family: changed number Elena V +40755555555 was=+40798989898 d=3 g=2",
		"19T12 Forbes Family: removed Mihai +40766666666 by=Ana Pop d=1 g=0",
		"18T13 Survival Week 2027: left Cristi +40733333333 d=0 g=0",
		"17T12 Survival Week 2027: added Bogdan Ionescu +40722222222 by=Dana ~ hiker d=6 g=2",
		"16T12 Survival Week 2027: joined by link Elena V +40755555555 d=3 g=2",
	}, "\n")
	if got := eventSummary(j.Events); got != want {
		t.Fatalf("events =\n%s\nwant\n%s", got, want)
	}
	// The rename is not decoded; your own two events are left out.
	if len(j.NotDecoded) != 1 || j.NotDecoded[1] != 1 || j.AboutYou != 2 {
		t.Fatalf("not decoded = %v, about you = %d", j.NotDecoded, j.AboutYou)
	}
	if e := j.Events[1]; e.JID != "40755555555@s.whatsapp.net" || e.Type != 9 || e.GroupJID != "222@g.us" {
		t.Fatalf("number change = %+v", e)
	}
	if e := j.Events[4]; e.ByJID != "40744444444@s.whatsapp.net" {
		t.Fatalf("added by = %+v", e)
	}

	// --all: the rename too, as other, without its text.
	all, err := s.GroupEvents(ctx, EventFilter{Since: since, Other: true})
	if err != nil {
		t.Fatal(err)
	}
	last := all.Events[len(all.Events)-1]
	if len(all.Events) != 7 || last.What != "other (type 1)" || last.Name != "Ana Pop" || last.By != "" {
		t.Fatalf("with other = %s", eventSummary(all.Events))
	}

	// One group, and a window that ends before the 19th.
	forbes, _ := s.FindChat(ctx, "Forbes Family", KindGroup)
	j, _ = s.GroupEvents(ctx, EventFilter{Since: since, ChatID: forbes.ID})
	if len(j.Events) != 3 || j.Events[2].What != EventRemoved {
		t.Fatalf("Forbes only = %s", eventSummary(j.Events))
	}
	j, _ = s.GroupEvents(ctx, EventFilter{Since: since, Until: time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)})
	if got := eventSummary(j.Events); !strings.HasPrefix(got, "18T13 Survival Week 2027: left") || len(j.Events) != 3 {
		t.Fatalf("until 19 Nov = %s", got)
	}
	// From the start: Dana's old join too.
	j, _ = s.GroupEvents(ctx, EventFilter{})
	if len(j.Events) != 7 || j.Events[6].Name != "Dana ~ hiker" || j.Events[6].What != EventJoinedLink {
		t.Fatalf("ever = %s", eventSummary(j.Events))
	}

	if _, err := open(t).GroupEvents(ctx, EventFilter{}); err == nil {
		t.Fatal("a snapshot without ZGROUPEVENTTYPE should say so")
	}
}

// Without knowing which member is you, your own events are listed like
// anyone's, except type 12, which is about you by its type.
func TestGroupEventsWithoutMe(t *testing.T) {
	dir := fixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZGROUPEVENTTYPE INTEGER`,
		`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZMESSAGETYPE, ZGROUPMEMBER, ZGROUPEVENTTYPE) VALUES
			(60, 1, 0, `+ftoa(day(16))+`, 6, 3, 15), (61, 1, 0, `+ftoa(day(17))+`, 6, NULL, 12),
			(62, 1, 0, `+ftoa(day(17))+`, 0, 2, 2)`)
	s := openAt(t, dir)
	j, err := s.GroupEvents(context.Background(), EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	// Message 62 is an ordinary message: type 2 alone is no event.
	if got := eventSummary(j.Events); got != "16T12 Survival Week 2027: joined by link Dana ~ hiker +40744444444 d=0 g=1" || j.AboutYou != 1 {
		t.Fatalf("events = %s, about you %d", got, j.AboutYou)
	}
}
