package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// The jids of the requests fixture (see requestsStore).
const (
	jidRadu  = "40731000002@s.whatsapp.net" // answered with a link
	jidEli   = "40731000003@s.whatsapp.net" // you wrote, no answer
	jidMaria = "40731000004@s.whatsapp.net" // a draft was opened
	jidNico  = "40731000005@s.whatsapp.net" // a draft waits
	jidZed   = "40731000008@s.whatsapp.net" // marked done
	jidPia   = "40731000009@s.whatsapp.net" // marked done, then wrote
	jidSam   = "40731000010@s.whatsapp.net" // answered with a word
)

// todayFix is the requests fixture with a snapshot manifest and its state file.
func todayFix(t *testing.T) (*store.Store, string) {
	t.Helper()
	s := requestsStore(t)
	requestsState(t)
	dir := os.Getenv("WA_SNAPSHOT_DIR")
	writeManifest(t, dir, time.Now().Add(-7*time.Minute), 5000)
	return s, dir
}

func setDone(t *testing.T, marks map[string]drafts.Done) {
	t.Helper()
	if _, err := drafts.Update(drafts.DefaultPath(), func(st *drafts.State) error {
		if st.Done == nil {
			st.Done = map[string]drafts.Done{}
		}
		for k, v := range marks {
			st.Done[k] = v
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func rowFor(p todayPage, jid string) (todayRow, bool) {
	for _, r := range p.Rows {
		if r.JID == jid {
			return r, true
		}
	}
	return todayRow{}, false
}

func hasKind(r todayRow, k string) bool {
	for _, x := range r.Kinds {
		if x == k {
			return true
		}
	}
	return false
}

func TestTodayMergesOneRowPerChat(t *testing.T) {
	s, dir := todayFix(t)
	now := time.Now()
	page, events, err := gatherToday(context.Background(), s, dir, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total == 0 || page.Total != len(page.Rows) {
		t.Fatalf("total %d for %d rows", page.Total, len(page.Rows))
	}
	seen := map[string]bool{}
	sum := 0
	for _, r := range page.Rows {
		if seen[r.JID] {
			t.Errorf("two rows for %s", r.JID)
		}
		seen[r.JID] = true
		if r.Kind == "" || len(r.Kinds) == 0 || r.Kinds[0] == "" || !hasKind(r, r.Kind) || r.Score <= 0 || len(r.Why) == 0 {
			t.Errorf("incomplete row %+v", r)
		}
	}
	for _, n := range page.Counts {
		sum += n
	}
	if sum != page.Total {
		t.Errorf("counts %v add up to %d, total %d", page.Counts, sum, page.Total)
	}
	if page.SnapshotAge == nil || *page.SnapshotAge < 6 || *page.SnapshotAge > 8 {
		t.Errorf("snapshot age %v", page.SnapshotAge)
	}

	// The answers you waited for lead: Radu and Sam, whatever else is on the list.
	if page.Rows[0].Kind != todayAnswered || page.Rows[1].Kind != todayAnswered {
		t.Fatalf("the top two are %s and %s", page.Rows[0].Kind, page.Rows[1].Kind)
	}
	top := []string{page.Rows[0].JID, page.Rows[1].JID}
	sort.Strings(top)
	if top[0] != jidRadu || top[1] != jidSam {
		t.Errorf("top two %v", top)
	}
	radu, _ := rowFor(page, jidRadu)
	if !strings.Contains(radu.Text, "https://example.org/radu") || len(radu.Links) != 1 || !strings.Contains(strings.Join(radu.Why, " "), "TEDx Global") {
		t.Errorf("Radu's row: %+v", radu)
	}
	sam, _ := rowFor(page, jidSam)
	if !strings.Contains(sam.Text, "decide") || len(sam.Links) != 0 {
		t.Errorf("Sam answered with a word: %+v", sam)
	}

	// Sorted: score falls, and a tie goes to the one who has waited longer.
	for i := 1; i < len(page.Rows); i++ {
		a, b := page.Rows[i-1], page.Rows[i]
		if a.Score < b.Score {
			t.Errorf("row %d (%d) is above row %d (%d)", i, b.Score, i-1, a.Score)
		}
	}

	// Marked done, and nothing newer: not on the list.
	if _, ok := rowFor(page, jidZed); ok {
		t.Error("Zed is marked done")
	}
	// Marked done, then she wrote: back.
	if _, ok := rowFor(page, jidPia); !ok {
		t.Error("Pia wrote after she was marked done")
	}
	// Drafts: the waiting one and the opened one, each with its draft.
	nico, ok := rowFor(page, jidNico)
	if !ok || !hasKind(nico, todayDraft) || nico.Draft == nil || nico.Draft.Text != "Salut Nico" || nico.Draft.Status != drafts.StatusDraft {
		t.Errorf("Nico: %+v", nico)
	}
	maria, ok := rowFor(page, jidMaria)
	if !ok || maria.Draft == nil || maria.Draft.Status != drafts.StatusOpened {
		t.Errorf("Maria: %+v", maria)
	}
	if nico.Score <= maria.Score && nico.Kind == maria.Kind {
		t.Errorf("a draft that waits (%d) is not above one already opened (%d)", nico.Score, maria.Score)
	}
	// Eli has not answered the message you wrote a week ago.
	eli, ok := rowFor(page, jidEli)
	if !ok || !hasKind(eli, todayFollow) || eli.Days < 6 {
		t.Errorf("Eli: %+v", eli)
	}
	// Asked to join two groups: one row.
	ioana := 0
	for _, r := range page.Rows {
		if r.Chat == "Ioana Req" {
			ioana++
			if !hasKind(r, todayJoin) {
				t.Errorf("Ioana: %+v", r)
			}
		}
	}
	if ioana != 1 {
		t.Errorf("Ioana has %d rows", ioana)
	}

	// Two answers are the only things worth a notice.
	if len(events) != 2 {
		t.Fatalf("events %v", events)
	}
	for _, e := range events {
		if e.Kind != todayAnswered || !strings.HasPrefix(e.Key, "answered:") {
			t.Errorf("event %+v", e)
		}
	}
	// The same state gives the same keys.
	_, again, _ := gatherToday(context.Background(), s, dir, now.Add(time.Hour), 0)
	if fmt.Sprint(events) != fmt.Sprint(again) {
		t.Errorf("keys change with the clock:\n%v\n%v", events, again)
	}
}

func TestTodayLimitAndFlags(t *testing.T) {
	s, dir := todayFix(t)
	all, _, _ := gatherToday(context.Background(), s, dir, time.Now(), 0)
	top, _, _ := gatherToday(context.Background(), s, dir, time.Now(), 3)
	if len(top.Rows) != 3 || top.Total != all.Total || fmt.Sprint(top.Rows[2].JID) != all.Rows[2].JID {
		t.Errorf("limit 3: %d rows of %d", len(top.Rows), top.Total)
	}
	out, err := runCmd(t, "today", "--limit", "2")
	follows := all.Counts[todayFollow]
	if all.Need != all.Total-follows || all.Need <= 0 || follows <= 0 {
		t.Fatalf("need %d, total %d, follow-ups %d", all.Need, all.Total, follows)
	}
	if err != nil || !strings.Contains(out, fmt.Sprintf("%d chats need you, and %d have not answered you; the top 2 are shown", all.Need, follows)) {
		t.Errorf("text: %q %v", out, err)
	}
	for _, want := range []string{"DAYS", "KIND", "WHO", "answered"} {
		if !strings.Contains(out, want) {
			t.Errorf("text lacks %q:\n%s", want, out)
		}
	}
	out, err = runCmd(t, "today", "--json")
	var got todayPage
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || got.Total != all.Total || len(got.Rows) != all.Total {
		t.Errorf("json: %v\n%.300s", err, out)
	}
	if _, err := runCmd(t, "today", "--limit", "-1"); !errors.Is(err, errUsage) {
		t.Errorf("a negative limit: %v", err)
	}
	if _, err := runCmd(t, "today", "extra"); !errors.Is(err, errUsage) {
		t.Errorf("an argument: %v", err)
	}
}

func TestTodaySnoozes(t *testing.T) {
	s, dir := todayFix(t)
	now := time.Now()
	ago := func(d time.Duration) *time.Time { x := now.Add(-d); return &x }
	setDone(t, map[string]drafts.Done{
		jidEli:  {At: now.Add(-72 * time.Hour), Until: ago(time.Hour)},       // ended an hour ago
		jidNico: {At: now.Add(-100 * time.Hour), Until: ago(72 * time.Hour)}, // ended three days ago
		jidSam:  {At: now.Add(-time.Hour), Until: ago(-24 * time.Hour)},      // still running
	})
	page, events, err := gatherToday(context.Background(), s, dir, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	eli, ok := rowFor(page, jidEli)
	if !ok || eli.Kind != todaySnooze || !strings.Contains(strings.Join(eli.Why, " "), "snooze ended") {
		t.Errorf("Eli's snooze ended an hour ago: %+v", eli)
	}
	if nico, _ := rowFor(page, jidNico); hasKind(nico, todaySnooze) {
		t.Errorf("a snooze that ended three days ago is still shown: %+v", nico)
	}
	if _, ok := rowFor(page, jidSam); ok {
		t.Error("Sam is snoozed until tomorrow and still on the list")
	}
	var snoozes []string
	for _, e := range events {
		if e.Kind == todaySnooze {
			snoozes = append(snoozes, e.Key)
		}
	}
	if len(snoozes) != 1 || !strings.HasPrefix(snoozes[0], "snooze:"+jidEli+":") {
		t.Errorf("snooze events %v", snoozes)
	}
	// Sam's answer is hidden with him, so it is no event either.
	for _, e := range events {
		if strings.Contains(e.Key, jidSam) && e.Kind == todayAnswered {
			t.Errorf("a snoozed chat has an answered event: %v", e)
		}
	}
}

func TestTodayBuilderMerge(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	three := now.Add(-72 * time.Hour)
	b := &todayBuilder{rows: map[string]*todayRow{}, now: now}
	const jid = "123@s.whatsapp.net"
	b.add(todayReply, jid, todayRow{Chat: "A", Why: []string{"wrote last"}, Since: &three, Text: "hello"}, 60)
	b.add(todayDraft, jid, todayRow{Chat: "A", Why: []string{"draft #1 waits"}, Phone: "+123", Draft: &todayDraftRef{ID: 1}}, 50)
	r := b.rows[jid]
	if r.Kind != todayReply || r.Score != 65 || r.Days != 3 || r.Text != "hello" || r.Draft == nil || r.Draft.ID != 1 || r.Phone != "+123" {
		t.Errorf("a weaker second source: %+v", *r)
	}
	if strings.Join(r.Kinds, ",") != "reply,draft" || len(r.Why) != 2 {
		t.Errorf("kinds %v why %v", r.Kinds, r.Why)
	}
	// A stronger one takes over the kind, the text and the age.
	two := now.Add(-48 * time.Hour)
	b.add(todayAnswered, jid, todayRow{Chat: "A", Why: []string{"answered"}, Since: &two, Text: "they answered"}, 155)
	if r.Kind != todayAnswered || r.Score != 160 || r.Days != 2 || r.Text != "they answered" || strings.Join(r.Kinds, ",") != "reply,draft,answered" {
		t.Errorf("a stronger source: %+v", *r)
	}
	// The same kind twice (asked to join two groups) counts once.
	b.add(todayAnswered, jid, todayRow{Why: []string{"answered another"}}, 155)
	if r.Score != 160 || len(r.Why) != 3 {
		t.Errorf("a repeated kind: %+v", *r)
	}
	// A group has no link of its own.
	b.add(todayReply, "999@g.us", todayRow{Chat: "G"}, 40)
	if g := b.rows["999@g.us"]; !g.Group || g.Days != 0 {
		t.Errorf("group row: %+v", *g)
	}
	if b.rows[jid].Group {
		t.Error("a person is not a group")
	}
	// The pieces.
	if ageScore(3) != 3 || ageScore(100) != scoreAgeCap || ageScore(0) != 0 {
		t.Errorf("ageScore %d %d", ageScore(3), ageScore(100))
	}
	if daysSince(nil, now) != 0 || daysSince(&three, now) != 3 {
		t.Error("daysSince")
	}
	future := now.Add(time.Hour)
	if daysSince(&future, now) != 0 {
		t.Error("a time in the future is not negative days")
	}
	if got := appendNew([]string{"a"}, "a", "b", "b", "c"); strings.Join(got, "") != "abc" {
		t.Errorf("appendNew %v", got)
	}
}

// The score gaps decide what leads the list; these are the promises the notices
// and the page make to each other.
func TestTodayScoreOrder(t *testing.T) {
	if !(scoreAnswered > scoreSnooze && scoreSnooze > scoreReplyDM+scoreMention+scoreUnread+scoreAgeCap) {
		t.Error("an answer or an ended snooze must outrank any reply, however old")
	}
	if !(scoreReplyDM > scoreReplyGrp && scoreDraft > scoreDraftOld && scoreJoinNew > scoreDraft) {
		t.Error("the order of the middle kinds changed")
	}
	if scoreFollow >= scorePromise || scorePromise >= scoreDraft {
		t.Error("a follow-up must be below a promise, and a promise below a draft")
	}
}

func TestTodayRunText(t *testing.T) {
	todayFix(t)
	var b bytes.Buffer
	if err := run(context.Background(), "today", nil, &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "chats need you") {
		t.Errorf("%q", b.String())
	}
	if !strings.Contains(helpText(), "wa today") || !strings.Contains(helpText(), "wa notify") || !strings.Contains(helpText(), "wa doctor") || !strings.Contains(helpText(), "wa schedule") {
		t.Error("the new commands are missing from the help")
	}
}

// A chat snoozed until tomorrow is off every part of the list: the replies
// you owe, the people who have not answered, and the answers to join requests.
func TestTodayHidesRunningSnoozes(t *testing.T) {
	s, dir := todayFix(t)
	now := time.Now()
	before, _, _ := gatherToday(context.Background(), s, dir, now, 0)
	if r, ok := rowFor(before, jidEli); !ok || !hasKind(r, todayFollow) {
		t.Fatalf("Eli should be a follow-up before the snooze: %+v", r)
	}
	tomorrow := now.Add(24 * time.Hour)
	setDone(t, map[string]drafts.Done{jidEli: {At: now.Add(-time.Hour), Until: &tomorrow}, jidRadu: {At: now.Add(-time.Hour), Until: &tomorrow}})
	after, events, _ := gatherToday(context.Background(), s, dir, now, 0)
	for _, jid := range []string{jidEli, jidRadu} {
		if r, ok := rowFor(after, jid); ok {
			t.Errorf("%s is snoozed until tomorrow and still listed: %+v", jid, r)
		}
	}
	for _, e := range events {
		if strings.Contains(e.Key, jidRadu) {
			t.Errorf("a snoozed answer is still an event: %v", e)
		}
	}
	if after.Total != before.Total-2 {
		t.Errorf("total %d, was %d", after.Total, before.Total)
	}
}
