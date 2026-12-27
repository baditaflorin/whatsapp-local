package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// day is an Apple timestamp (seconds since 2001-01-01) for a date in 2026.
func day(d int) float64 {
	return float64(time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC).Unix() - appleEpoch)
}

func exec(t *testing.T, path string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// fixture writes a snapshot with the subset of WhatsApp's schema the store
// reads: two groups, five people, a broadcast list and a few messages. As in
// WhatsApp 26.45, ZFIRSTNAME holds a blob, not a name.
func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZCONTACTJID TEXT, ZPARTNERNAME TEXT,
			ZLASTMESSAGEDATE REAL, ZARCHIVED INTEGER, ZGROUPINFO INTEGER)`,
		`CREATE TABLE ZWAGROUPINFO (Z_PK INTEGER PRIMARY KEY, ZCREATIONDATE REAL)`,
		`CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZMEMBERJID TEXT,
			ZCONTACTNAME TEXT, ZFIRSTNAME TEXT, ZISADMIN INTEGER, ZISACTIVE INTEGER)`,
		`CREATE TABLE ZWAPROFILEPUSHNAME (Z_PK INTEGER PRIMARY KEY, ZJID TEXT, ZPUSHNAME TEXT)`,
		`CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZISFROMME INTEGER,
			ZMESSAGEDATE REAL, ZFROMJID TEXT, ZTEXT TEXT, ZMESSAGETYPE INTEGER, ZGROUPMEMBER INTEGER)`,
		`INSERT INTO ZWAGROUPINFO VALUES (1, `+ftoa(day(1))+`), (2, `+ftoa(day(2))+`)`,
		`INSERT INTO ZWACHATSESSION VALUES
			(1, '111@g.us', 'Survival Week 2027', `+ftoa(day(20))+`, 0, 1),
			(2, '222@g.us', 'Forbes Family', `+ftoa(day(10))+`, 0, 2),
			(3, '40711111111@s.whatsapp.net', 'Ana Pop', `+ftoa(day(15))+`, 0, NULL),
			(4, '123@broadcast', 'Lista', `+ftoa(day(5))+`, 1, NULL)`,
		`INSERT INTO ZWAGROUPMEMBER VALUES
			(1, 1, '40711111111@s.whatsapp.net', NULL, '+IAE=', 1, 1),
			(2, 1, '40722222222@s.whatsapp.net', NULL, '+IAE=', 0, 1),
			(3, 1, '99999@lid', NULL, NULL, 0, 1),
			(4, 1, '40733333333@s.whatsapp.net', NULL, '+IAM=', 0, 0),
			(5, 2, '40711111111@s.whatsapp.net', NULL, '+IAE=', 0, 1),
			(6, 2, '55555@lid', NULL, NULL, 0, 1),
			(7, 2, '77777@lid', NULL, '+IAE=', 0, 1)`,
		`INSERT INTO ZWAPROFILEPUSHNAME VALUES (1, '99999@lid', 'Dana ~ hiker'), (2, '40722222222@s.whatsapp.net', 'bogdan.push'),
			(3, '40733333333@s.whatsapp.net', 'Cristi')`,
		`INSERT INTO ZWAMESSAGE VALUES
			(1, 1, 0, `+ftoa(day(18))+`, '111@g.us', 'Cine vine la survival week? 100% eu', 0, 2),
			(2, 1, 1, `+ftoa(day(19))+`, NULL, 'Eu organizez, data in mai', 0, NULL),
			(3, 1, 0, `+ftoa(day(20))+`, '111@g.us', NULL, 1, 3),
			(4, 3, 0, `+ftoa(day(15))+`, '40711111111@s.whatsapp.net', 'Vin cu copiii la family week', 0, NULL)`,
	)
	exec(t, filepath.Join(dir, "ContactsV2.sqlite"),
		`CREATE TABLE ZWAADDRESSBOOKCONTACT (Z_PK INTEGER PRIMARY KEY, ZWHATSAPPID TEXT, ZFULLNAME TEXT, ZLID TEXT)`,
		`INSERT INTO ZWAADDRESSBOOKCONTACT VALUES (1, '40722222222@s.whatsapp.net', 'Bogdan Ionescu', '55555@lid')`,
	)
	exec(t, filepath.Join(dir, "LID.sqlite"),
		`CREATE TABLE ZWAZACCOUNT (Z_PK INTEGER PRIMARY KEY, ZIDENTIFIER TEXT, ZPHONENUMBER TEXT, ZDISPLAYNAME TEXT, ZUSERNAME TEXT)`,
		`INSERT INTO ZWAZACCOUNT VALUES (1, '99999@lid', '40744444444', '+40∙∙∙∙∙∙∙44', NULL),
			(2, '77777@lid', '40755555555', '+40∙∙∙∙∙∙∙55', 'Elena V'),
			(3, '55555@lid', '40722222222', '+40∙∙∙∙∙∙∙22', 'bogdan.lid')`,
	)
	return dir
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenWithoutSnapshot(t *testing.T) {
	if _, err := Open(context.Background(), t.TempDir()); !errors.Is(err, ErrNoSnapshot) {
		t.Fatalf("err = %v, want ErrNoSnapshot", err)
	}
}

func TestChatsKindsOrderAndNames(t *testing.T) {
	s := open(t)
	chats, err := s.Chats(context.Background(), ChatFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range chats {
		got = append(got, c.Name+"/"+string(c.Kind))
	}
	want := "Survival Week 2027/group Ana Pop/person Forbes Family/group Lista/broadcast"
	if strings.Join(got, " ") != want {
		t.Fatalf("chats = %v, want %s", got, want)
	}
	if chats[0].Members != 3 || chats[0].Messages != 3 || chats[0].Created == nil {
		t.Fatalf("survival group = %+v", chats[0])
	}
	if !chats[3].Archived {
		t.Fatalf("broadcast list should be archived: %+v", chats[3])
	}

	groups, err := s.Chats(context.Background(), ChatFilter{Kind: KindGroup, Since: time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].JID != "111@g.us" {
		t.Fatalf("groups since 15 Nov = %+v", groups)
	}
}

// The lists name a person by their number; WhatsApp 27 keeps many chats under
// the person's @lid id. Either address has to open the one chat.
func TestFindChatUnderTheOtherAddress(t *testing.T) {
	ctx := context.Background()
	dir := fixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`INSERT INTO ZWACHATSESSION VALUES
			(5, '77777@lid', 'Elena V', `+ftoa(day(3))+`, 0, NULL),
			(6, '140755555555@s.whatsapp.net', 'Altcineva', `+ftoa(day(4))+`, 0, NULL),
			(7, '40722222222@s.whatsapp.net', 'Bogdan', `+ftoa(day(6))+`, 0, NULL),
			(8, '140744444444@s.whatsapp.net', 'Inca unul', `+ftoa(day(7))+`, 0, NULL)`)
	s := openAt(t, dir)
	for query, want := range map[string]int64{
		"40755555555@s.whatsapp.net":  5, // the chat is under the @lid
		"77777@lid":                   5,
		"55555@lid":                   7, // the chat is under the number
		"40722222222@s.whatsapp.net":  7,
		"140755555555@s.whatsapp.net": 6,
	} {
		if c, err := s.FindChat(ctx, query, ""); err != nil || c.ID != want {
			t.Errorf("FindChat(%s) = chat %d, %v; want chat %d", query, c.ID, err, want)
		}
	}
	// 99999@lid is 40744444444, who has no chat: the longer number that ends
	// the same way belongs to someone else.
	if c, err := s.FindChat(ctx, "40744444444@s.whatsapp.net", ""); err == nil {
		t.Errorf("a person with no chat opened chat %d", c.ID)
	}
	if c, err := s.FindChat(ctx, "40755555555@s.whatsapp.net", KindGroup); err == nil {
		t.Errorf("a person's address found the group %d", c.ID)
	}
}

func TestFindChat(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if c, err := s.FindChat(ctx, "survival", KindGroup); err != nil || c.JID != "111@g.us" {
		t.Fatalf("FindChat(survival) = %+v, %v", c, err)
	}
	if c, err := s.FindChat(ctx, "222@g.us", ""); err != nil || c.Name != "Forbes Family" {
		t.Fatalf("FindChat(jid) = %+v, %v", c, err)
	}
	var amb *AmbiguousError
	if _, err := s.FindChat(ctx, "a", ""); !errors.As(err, &amb) || len(amb.Matches) < 2 {
		t.Fatalf("FindChat(a) err = %v, want ambiguity", err)
	}
	if _, err := s.FindChat(ctx, "nobody", ""); err == nil {
		t.Fatal("want no match")
	}
}

func TestMembersUseTheBestName(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	c, err := s.FindChat(ctx, "Survival", KindGroup)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := s.Members(ctx, c, false)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		got = append(got, m.Name)
	}
	// Admin first; address book beats push name; LID.sqlite gives Dana's lid a number.
	if want := "Ana Pop|Bogdan Ionescu|Dana ~ hiker"; strings.Join(got, "|") != want {
		t.Fatalf("members = %q, want %q", strings.Join(got, "|"), want)
	}
	if !ms[0].Admin || ms[0].Phone != "+40711111111" || ms[2].Phone != "+40744444444" {
		t.Fatalf("members = %+v", ms)
	}
	all, err := s.Members(ctx, c, true)
	if err != nil || len(all) != 4 {
		t.Fatalf("all members = %d, %v; want 4 with the one who left", len(all), err)
	}
	f, err := s.FindChat(ctx, "Forbes Family", KindGroup)
	if err != nil {
		t.Fatal(err)
	}
	fm, err := s.Members(ctx, f, false)
	if err != nil || len(fm) != 3 || fm[1].Name != "Bogdan Ionescu" || fm[1].Phone != "+40722222222" || fm[1].JID != "55555@lid" {
		t.Fatalf("Forbes Family members = %+v, %v; the @lid member needs the address book's name and number", fm, err)
	}
	if fm[2].Name != "Elena V" || fm[2].Phone != "+40755555555" {
		t.Fatalf("Forbes Family member outside the address book = %+v, want LID.sqlite's name and number", fm[2])
	}
	for _, m := range append(all, fm...) {
		if strings.HasPrefix(m.Name, "+") {
			t.Fatalf("a blob or a masked number became a name: %+v", m)
		}
	}
}

func TestPeopleAndGroupsOf(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	ps, err := s.People(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) == 0 || ps[0].Name != "Ana Pop" || ps[0].CommonGroups != 2 || ps[0].LastDirect == nil {
		t.Fatalf("people[0] = %+v", ps)
	}
	// Bogdan is in one group by number and in the other by @lid: one person.
	// Ana, Bogdan, Dana and Elena (lids with a number in LID.sqlite) and
	// Cristi (left his group, known by his push name).
	if len(ps) != 5 {
		t.Fatalf("people = %+v, want 5", ps)
	}
	if ps, err := s.People(ctx, "Dana", 0); err != nil || len(ps) != 1 || ps[0].JID != "40744444444@s.whatsapp.net" || ps[0].LID != "99999@lid" {
		t.Fatalf("People(Dana) = %+v, %v", ps, err)
	}
	if ps, err := s.People(ctx, "+40722", 0); err != nil || len(ps) != 1 || ps[0].Name != "Bogdan Ionescu" ||
		ps[0].CommonGroups != 2 || ps[0].LID != "55555@lid" {
		t.Fatalf("People(+40722) = %+v, %v", ps, err)
	}
	if ps, err := s.People(ctx, "55555@lid", 0); err != nil || len(ps) != 1 || ps[0].JID != "40722222222@s.whatsapp.net" {
		t.Fatalf("People(lid) = %+v, %v", ps, err)
	}
	gs, err := s.GroupsOf(ctx, "40711111111@s.whatsapp.net")
	if err != nil || len(gs) != 2 {
		t.Fatalf("GroupsOf(Ana) = %+v, %v", gs, err)
	}
	if gs, err := s.GroupsOf(ctx, "40722222222@s.whatsapp.net"); err != nil || len(gs) != 2 {
		t.Fatalf("GroupsOf(Bogdan) = %+v, %v; want both groups", gs, err)
	}
}

// You are the member found in every group you wrote in; People leaves you
// out and Members marks you.
func TestFindMe(t *testing.T) {
	dir := meFixture(t)
	s, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if s.Me() != "40700000000@s.whatsapp.net" {
		t.Fatalf("Me() = %q", s.Me())
	}
	ps, err := s.People(ctx, "", 0)
	if err != nil || len(ps) != 5 {
		t.Fatalf("people = %+v, %v; want the 5 others", ps, err)
	}
	c, _ := s.FindChat(ctx, "Retreat 2027", KindGroup)
	ms, err := s.Members(ctx, c, false)
	if err != nil || len(ms) != 1 || !ms[0].Me || ms[0].Name != "Florin" {
		t.Fatalf("members = %+v, %v", ms, err)
	}
	if open(t).Me() != "" {
		t.Fatal("one group written in is too few to tell who you are")
	}
}

func TestMessagesAndSearch(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	c, err := s.FindChat(ctx, "Survival", KindGroup)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := s.Messages(ctx, MessageFilter{ChatID: c.ID, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].Sender != "me" || ms[1].Sender != "Dana ~ hiker" || ms[1].Type != 1 {
		t.Fatalf("last two messages = %+v", ms)
	}
	hits, err := s.Messages(ctx, MessageFilter{Text: "100%"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Sender != "Bogdan Ionescu" || hits[0].Chat != "Survival Week 2027" {
		t.Fatalf("search 100%% = %+v", hits)
	}
	if hits, _ := s.Messages(ctx, MessageFilter{Text: "family week"}); len(hits) != 1 || hits[0].Sender != "Ana Pop" {
		t.Fatalf("direct message search = %+v", hits)
	}
}

// A photo's caption and a link preview's title live in ZWAMEDIAITEM.ZTITLE,
// not in ZTEXT; search must find them. The plain fixture has no media table
// at all, so TestMessagesAndSearch covers the schema without it.
func TestSearchReadsCaptions(t *testing.T) {
	dir := fixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`ALTER TABLE ZWAMESSAGE ADD COLUMN ZMEDIAITEM INTEGER`,
		`CREATE TABLE ZWAMEDIAITEM (Z_PK INTEGER PRIMARY KEY, ZTITLE TEXT)`,
		`INSERT INTO ZWAMEDIAITEM VALUES (1, 'Quick poll: a kids camp next summer?'), (2, 'Hiking Club')`,
		`UPDATE ZWAMESSAGE SET ZMEDIAITEM = 1 WHERE Z_PK = 3`,
		`INSERT INTO ZWAMESSAGE VALUES (5, 2, 1, `+ftoa(day(9))+`, NULL, 'Who likes long walks?', 0, NULL, 2)`,
	)
	ctx := context.Background()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hits, err := s.Messages(ctx, MessageFilter{Text: "kids camp"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Text != "" || hits[0].Type != 1 || hits[0].Sender != "Dana ~ hiker" ||
		hits[0].Caption != "Quick poll: a kids camp next summer?" {
		t.Fatalf("caption search = %+v", hits)
	}
	hits, _ = s.Messages(ctx, MessageFilter{Text: "hiking club"})
	if len(hits) != 1 || hits[0].Text != "Who likes long walks?" || hits[0].Caption != "Hiking Club" || hits[0].Sender != "me" {
		t.Fatalf("link title search = %+v", hits)
	}
	if hits, _ := s.Messages(ctx, MessageFilter{Text: "100%"}); len(hits) != 1 || hits[0].Caption != "" {
		t.Fatalf("text search with a media table = %+v", hits)
	}
	if hits, _ := s.Messages(ctx, MessageFilter{Text: "nowhere"}); len(hits) != 0 {
		t.Fatalf("search for a missing word = %+v", hits)
	}
}

func TestQueryIsReadOnly(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	cols, rows, err := s.Query(ctx, "SELECT ZPARTNERNAME FROM ZWACHATSESSION ORDER BY Z_PK LIMIT 1;")
	if err != nil || len(cols) != 1 || len(rows) != 1 || rows[0][0] != "Survival Week 2027" {
		t.Fatalf("Query = %v %v %v", cols, rows, err)
	}
	for _, q := range []string{
		"DELETE FROM ZWAMESSAGE",
		"SELECT 1; DELETE FROM ZWAMESSAGE",
		"ATTACH 'x.db' AS x",
	} {
		if _, _, err := s.Query(ctx, q); err == nil {
			t.Fatalf("%q should be refused", q)
		}
	}
	if _, err := s.conn.ExecContext(ctx, "CREATE TEMP TABLE x (a)"); err == nil {
		t.Fatal("query_only should refuse even temp writes")
	}
}

func TestSchemaListsBothDatabases(t *testing.T) {
	s := open(t)
	ts, err := s.Schema(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, t := range ts {
		names = append(names, t.Name)
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "c.ZWAADDRESSBOOKCONTACT") || !strings.Contains(joined, "main.ZWAMESSAGE") {
		t.Fatalf("schema = %s", joined)
	}
}

// meFixture is the fixture plus enough of your own messages and memberships
// to tell who you are: 40700000000, @lid 11111, named Florin.
func meFixture(t *testing.T) string {
	t.Helper()
	dir := fixture(t)
	exec(t, filepath.Join(dir, "ChatStorage.sqlite"),
		`INSERT INTO ZWACHATSESSION VALUES (5, '333@g.us', 'Davos', `+ftoa(day(3))+`, 0, NULL),
			(6, '444@g.us', 'Retreat 2027', `+ftoa(day(4))+`, 0, NULL)`,
		`INSERT INTO ZWAGROUPMEMBER VALUES (20, 1, '11111@lid', NULL, NULL, 0, 1), (21, 2, '11111@lid', NULL, NULL, 0, 1),
			(22, 5, '40700000000@s.whatsapp.net', NULL, NULL, 1, 1), (23, 6, '11111@lid', NULL, NULL, 1, 1)`,
		`INSERT INTO ZWAMESSAGE VALUES (20, 2, 1, `+ftoa(day(9))+`, NULL, 'x', 0, NULL),
			(21, 5, 1, `+ftoa(day(3))+`, NULL, 'y', 0, NULL), (22, 6, 1, `+ftoa(day(4))+`, NULL, 'z', 0, NULL)`,
	)
	exec(t, filepath.Join(dir, "LID.sqlite"), `INSERT INTO ZWAZACCOUNT VALUES (9, '11111@lid', '40700000000', '+40∙∙∙∙∙∙∙00', 'Florin')`)
	return dir
}
