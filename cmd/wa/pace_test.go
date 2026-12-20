package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// withPace turns the pace limits on for one test.
func withPace(t *testing.T, l drafts.PaceLimits) {
	t.Helper()
	old := drafts.DefaultPace
	drafts.DefaultPace = l
	t.Cleanup(func() { drafts.DefaultPace = old })
}

// paceEnv is the made-up outreach snapshot with an empty state file and a
// WhatsApp that is never opened: what would have been opened is in *opened.
// In that snapshot Ana (+40711111111) and Gina (+40716666666) wrote to you;
// you wrote to Bogdan (+40712222222) and Filip (+40715555555), who never
// answered; Cora (+40713333333), Hana and Ion share a group with you only.
func paceEnv(t *testing.T) (s *store.Store, state string, opened *[]string) {
	t.Helper()
	s = outreachStore(t)
	state = filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	opened = new([]string)
	oldD, oldO := deliverDraft, deliverOpen
	fake := func(_ context.Context, tg target, text string) (string, error) {
		*opened = append(*opened, tg.Phone)
		return "typed in", nil
	}
	deliverDraft, deliverOpen = fake, fake
	t.Cleanup(func() { deliverDraft, deliverOpen = oldD, oldO })
	return s, state, opened
}

func ledger(t *testing.T, state string) []drafts.Opening {
	t.Helper()
	st, err := drafts.Load(state)
	if err != nil {
		t.Fatal(err)
	}
	return st.Pace
}

func waOpen(s *store.Store, o opts, q string) (string, error) {
	var b bytes.Buffer
	err := openChat(context.Background(), &b, s, q, o)
	return b.String(), err
}

func replyRun(s *store.Store, o opts, pos ...string) (string, error) {
	var b bytes.Buffer
	err := runReply(context.Background(), &b, s, "", "draft", pos, o, time.Time{})
	return b.String(), err
}

func TestPaceNew(t *testing.T) {
	s := outreachStore(t)
	ctx := context.Background()
	for _, c := range []struct {
		phone string
		isNew bool
		why   string
	}{
		{"+40711111111", false, "Ana wrote to you"},
		{"40716666666", false, "Gina wrote to you"},
		{"+40712222222", true, "Bogdan never answered"},
		{"+40715555555", true, "Filip never answered"},
		{"+40713333333", true, "Cora shares a group, no direct chat"},
		{"+40 799 000 000", true, "a number the snapshot does not know"},
	} {
		if got := paceNew(ctx, s, c.phone); got != c.isNew {
			t.Errorf("paceNew(%s) = %v, want %v: %s", c.phone, got, c.isNew, c.why)
		}
	}
	if !paceNew(ctx, nil, "+40711111111") {
		t.Error("with no snapshot a chat must count as new: a guard that cannot tell guesses towards counting")
	}
}

func TestWaOpenIsHeldByThePace(t *testing.T) {
	s, state, opened := paceEnv(t)
	withPace(t, drafts.PaceLimits{Hour: 2, Day: 3})

	out, err := waOpen(s, opts{}, "+40712222222") // Bogdan, new
	if err != nil || !strings.Contains(out, "typed in") || !strings.Contains(out, "pace: 1 new chats in the last hour (limit 2), 1 in the last 24 hours (limit 3)") {
		t.Fatalf("1st new chat = %q, %v", out, err)
	}
	// Ana wrote to you: a reply is not counted, and nothing about the pace is said.
	if out, err = waOpen(s, opts{}, "+40711111111"); err != nil || strings.Contains(out, "pace:") {
		t.Fatalf("a reply = %q, %v", out, err)
	}
	if n := len(ledger(t, state)); n != 1 {
		t.Fatalf("the ledger holds %d, want 1: replies are free", n)
	}
	out, err = waOpen(s, opts{}, "+40715555555") // Filip, new: 2 of 2
	if err != nil || !strings.Contains(out, "close to the limit") {
		t.Fatalf("2nd new chat = %q, %v", out, err)
	}
	before := len(*opened)
	if _, err = waOpen(s, opts{}, "+40713333333"); err == nil || !strings.Contains(err.Error(), "at most 2 an hour") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("3rd new chat: %v", err)
	}
	if len(*opened) != before || len(ledger(t, state)) != 2 {
		t.Fatalf("a refused chat must not open or be recorded: opened %v, ledger %d", *opened, len(ledger(t, state)))
	}
	// Someone already counted is not another new person.
	if _, err = waOpen(s, opts{}, "+40712222222"); err != nil {
		t.Fatalf("Bogdan again: %v", err)
	}
	if n := len(ledger(t, state)); n != 2 {
		t.Fatalf("the ledger holds %d after Bogdan again, want 2", n)
	}
	// --force goes past it, says so, and is recorded.
	out, err = waOpen(s, opts{force: true}, "+40713333333")
	if err != nil || !strings.Contains(out, "--force went past the limit") || len(ledger(t, state)) != 3 {
		t.Fatalf("--force = %q, %v, ledger %d", out, err, len(ledger(t, state)))
	}
	// --print opens nothing and counts nothing.
	n := len(ledger(t, state))
	if out, err = waOpen(s, opts{print: true}, "+40719999999"); err != nil || !strings.HasPrefix(out, "whatsapp://send?phone=40719999999") || len(ledger(t, state)) != n {
		t.Fatalf("--print = %q, %v, ledger %d", out, err, len(ledger(t, state)))
	}
}

func TestWaOpenGapAndGroups(t *testing.T) {
	s, state, opened := paceEnv(t)
	withPace(t, drafts.PaceLimits{Gap: time.Hour})
	if _, err := waOpen(s, opts{}, "+40712222222"); err != nil {
		t.Fatal(err)
	}
	if _, err := waOpen(s, opts{}, "+40715555555"); err == nil || !strings.Contains(err.Error(), "seconds ago") {
		t.Fatalf("a second new person at once: %v", err)
	}
	// A group has no number: it goes to the clipboard and is never counted.
	if _, err := waOpen(s, opts{}, "Walk 2027"); err != nil {
		t.Fatalf("a group: %v", err)
	}
	if len(ledger(t, state)) != 1 || len(*opened) != 2 {
		t.Fatalf("ledger %d, opened %v: want 1 counted and the group opened", len(ledger(t, state)), *opened)
	}
}

func TestDraftOpenIsHeldByThePace(t *testing.T) {
	s, state, opened := paceEnv(t)
	for _, who := range []string{"Bogdan", "Filip", "Cora"} { // #1 #2 #3, none wrote to you
		if _, err := replyRun(s, opts{text: "Salut"}, "add", who); err != nil {
			t.Fatal(err)
		}
	}
	withPace(t, drafts.PaceLimits{Hour: 1})
	if out, err := replyRun(s, opts{}, "open", "1"); err != nil || !strings.Contains(out, "draft #1: typed in") || !strings.Contains(out, "pace: 1 new chats") {
		t.Fatalf("#1 = %q, %v", out, err)
	}
	if _, err := replyRun(s, opts{}, "open", "2"); err == nil || !strings.Contains(err.Error(), "at most 1 an hour") {
		t.Fatalf("#2: %v", err)
	}
	st, _ := drafts.Load(state)
	if d, _ := st.Find(2); d.Status != drafts.StatusDraft || len(*opened) != 1 {
		t.Fatalf("a held draft stays a draft and opens nothing: %s, opened %v", d.Status, *opened)
	}
	if _, err := replyRun(s, opts{force: true}, "open", "2"); err != nil {
		t.Fatalf("#2 --force: %v", err)
	}
	// --print only prints.
	if out, err := replyRun(s, opts{print: true}, "open", "3"); err != nil || !strings.HasPrefix(out, "whatsapp://send?phone=40713333333") {
		t.Fatalf("--print = %q, %v", out, err)
	}
	if len(ledger(t, state)) != 2 {
		t.Fatalf("ledger %d, want 2", len(ledger(t, state)))
	}
}

// The page records a click with `wa draft opened`: it is where the page's
// limits are, because the page opens the chat only when this succeeds.
func TestDraftOpenedIsHeldByThePace(t *testing.T) {
	s, state, opened := paceEnv(t)
	for _, who := range []string{"Bogdan", "Filip", "Ana Pop"} { // #1 #2 #3 (Ana wrote to you)
		if _, err := replyRun(s, opts{text: "Salut"}, "add", who); err != nil {
			t.Fatal(err)
		}
	}
	withPace(t, drafts.PaceLimits{Hour: 1})
	if out, err := replyRun(s, opts{}, "opened", "1"); err != nil || !strings.Contains(out, "draft #1 marked opened") || !strings.Contains(out, "pace: 1 new chats") {
		t.Fatalf("#1 = %q, %v", out, err)
	}
	if _, err := replyRun(s, opts{}, "opened", "2"); err == nil || !strings.Contains(err.Error(), "at most 1 an hour") ||
		!strings.Contains(err.Error(), "The page has no --force: wa draft open 2 --force in a terminal") {
		t.Fatalf("#2: %v", err)
	}
	st, _ := drafts.Load(state)
	if d, _ := st.Find(2); d.Status != drafts.StatusDraft || d.Opened != nil {
		t.Fatalf("a held draft stays a draft: %+v", d)
	}
	// Ana's draft is a reply: not counted, not held.
	if out, err := replyRun(s, opts{}, "opened", "3"); err != nil || strings.Contains(out, "pace:") {
		t.Fatalf("a reply = %q, %v", out, err)
	}
	// The same click twice is no second opening.
	if out, err := replyRun(s, opts{}, "opened", "1"); err != nil || !strings.Contains(out, "marked opened already") {
		t.Fatalf("again = %q, %v", out, err)
	}
	if len(ledger(t, state)) != 1 || len(*opened) != 0 {
		t.Fatalf("ledger %d, opened %v: recording a click opens nothing", len(ledger(t, state)), *opened)
	}
}

// The 25 a day of a campaign was only ever checked by `wa draft open`; the
// page's click went around it.
func TestDraftOpenedAppliesTheCampaignCap(t *testing.T) {
	s, state, _ := paceEnv(t)
	if _, err := outreachRun(s, "campaign", opts{text: "Bună {first}!", tag: "retreat"}, "add", "walk"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		for i := 0; i < openCap; i++ {
			at := now.Add(-time.Hour - time.Duration(i)*time.Minute)
			d := st.Add(drafts.Draft{ChatJID: fmt.Sprintf("4079%07d@s.whatsapp.net", i), Phone: "+1", Campaign: "old"}, now)
			x, _ := st.Find(d.ID)
			x.Status, x.Opened = drafts.StatusSent, &at
		}
		st.Campaigns["old"] = drafts.Campaign{Name: "old"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Draft #1 is walk's first (Ana's); the 25 above were added after it.
	if _, err := replyRun(s, opts{}, "opened", "1"); err == nil || !strings.Contains(err.Error(), "25 campaign drafts were opened") ||
		!strings.Contains(err.Error(), "wa draft open 1 --force in a terminal") {
		t.Fatalf("over the cap: %v", err)
	}
	st, _ := drafts.Load(state)
	if d, _ := st.Find(1); d.Status != drafts.StatusDraft {
		t.Fatalf("a refused draft must stay a draft, it is %s", d.Status)
	}
	if out, err := replyRun(s, opts{force: true}, "opened", "1"); err != nil {
		t.Fatalf("--force: %q, %v", out, err)
	}
}

func TestWaPace(t *testing.T) {
	_, state, _ := paceEnv(t)
	withPace(t, realPace)
	run := func(o opts, pos ...string) (string, error) {
		var b bytes.Buffer
		err := commands["pace"].run(context.Background(), &b, nil, "", pos, o, time.Time{}, time.Time{})
		return b.String(), err
	}
	out, err := run(opts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"last hour   0 of 8", "last 24 h   0 of 25", "a new chat may open now", "wa counts only what it opens"} {
		if !strings.Contains(out, w) {
			t.Errorf("empty ledger misses %q:\n%s", w, out)
		}
	}
	now := time.Now()
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		for i := 0; i < 8; i++ {
			st.PaceRecord(drafts.PaceKey(fmt.Sprintf("4070000000%d", i)), now.Add(-time.Duration(i+2)*time.Minute))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if out, err = run(opts{}); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"last hour   8 of 8", "last 24 h   8 of 25", "newest", "next one    at", "(hour limit)", "by day"} {
		if !strings.Contains(out, w) {
			t.Errorf("full hour misses %q:\n%s", w, out)
		}
	}
	if out, err = run(opts{json: true}); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	if m["hour"] != 8.0 || m["day"] != 8.0 || m["limit_hour"] != 8.0 || m["limit_day"] != 25.0 || m["gap_seconds"] != 60.0 ||
		m["can_open_now"] != false || m["held_by"] != "hour" {
		t.Errorf("--json = %s", out)
	}
	if _, err := run(opts{}, "x"); err == nil {
		t.Error("wa pace x should be a usage error")
	}
}

// The numbers in the README, in `wa help` and in the code are the same
// numbers, and wa pace is not an MCP tool.
func TestPaceIsDocumented(t *testing.T) {
	if realPace != (drafts.PaceLimits{Hour: 8, Day: 25, Gap: time.Minute}) {
		t.Fatalf("the shipped pace is %+v: change the README and wa help with it", realPace)
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(string(readme)), " ")
	if !strings.Contains(flat, "at most 8 an hour, 25 a day and a minute apart") {
		t.Error("the README does not state the pace the code ships")
	}
	if h := helpText(); !strings.Contains(h, "  wa pace [--json]") || !strings.Contains(h, "8 an hour, 25 a day, 60 s apart") {
		t.Error("wa help does not describe wa pace and its numbers")
	}
	if _, ok := mcpFind("pace"); ok {
		t.Error("wa pace must not be an MCP tool")
	}
	// The page's Open chat counts too, and the docs say so in the same words.
	for _, want := range []string{"the page's Open in WhatsApp and Open chat) also counts against", "seven fixed actions", "**chat opened** (`wa pace opened PHONE`", "there is no eighth action"} {
		if !strings.Contains(flat, strings.Join(strings.Fields(want), " ")) {
			t.Errorf("the README lost %q", want)
		}
	}
	if strings.Contains(flat, "does not count the page's plain Open chat link") {
		t.Error("the README still says the page's Open chat link is not counted")
	}
	agents, err := os.ReadFile("../../AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if a := strings.Join(strings.Fields(string(agents)), " "); !strings.Contains(a, "seven fixed actions") || !strings.Contains(a, "chat opened") {
		t.Error("AGENTS.md rule 10 does not list the seven actions")
	}
	if !strings.Contains(helpText(), "wa pace opened PERSON|PHONE") {
		t.Error("wa help does not list wa pace opened")
	}
}

// wa pace opened PERSON is what the admin page asks before its Open chat link
// opens a chat: it counts like wa open, or refuses, and opens nothing itself.
func TestPaceOpenedCountsLikeWaOpen(t *testing.T) {
	s, state, opened := paceEnv(t)
	withPace(t, drafts.PaceLimits{Hour: 2, Day: 3})
	ask := func(o opts, who string) (string, error) {
		var b bytes.Buffer
		err := commands["pace"].run(context.Background(), &b, s, "", []string{"opened", who}, o, time.Time{}, time.Time{})
		return b.String(), err
	}
	if out, err := ask(opts{}, "+40712222222"); err != nil || !strings.Contains(out, "pace: 1 new chats in the last hour (limit 2), 1 in the last 24 hours (limit 3)") {
		t.Fatalf("a new chat = %q, %v", out, err)
	}
	// Ana wrote to you: a reply is free, and it says so.
	if out, err := ask(opts{}, "+40711111111"); err != nil || !strings.Contains(out, "not counted: this person wrote to you") {
		t.Fatalf("a reply = %q, %v", out, err)
	}
	// A name finds the same person as the number: Filip never answered.
	if out, err := ask(opts{}, "Filip"); err != nil || !strings.Contains(out, "pace: 2 new chats") {
		t.Fatalf("by name = %q, %v", out, err)
	}
	if n := len(ledger(t, state)); n != 2 {
		t.Fatalf("the ledger holds %d, want 2", n)
	}
	// The third new person is refused, and the error names the terminal command.
	if _, err := ask(opts{}, "+40713333333"); err == nil || !strings.Contains(err.Error(), "at most 2 an hour") ||
		!strings.Contains(err.Error(), "The page has no --force: wa open +40713333333 --force in a terminal") {
		t.Fatalf("3rd new chat: %v", err)
	}
	if n := len(ledger(t, state)); n != 2 {
		t.Fatalf("a refused chat was recorded: %d", n)
	}
	// Someone already counted is not another new person.
	if _, err := ask(opts{}, "+40712222222"); err != nil || len(ledger(t, state)) != 2 {
		t.Fatalf("Bogdan again: %v, ledger %d", err, len(ledger(t, state)))
	}
	// A group has no number: nothing opens from a link and nothing is counted.
	if out, err := ask(opts{}, "Walk 2027"); err != nil || !strings.Contains(out, "no number") || len(ledger(t, state)) != 2 {
		t.Fatalf("a group = %q, %v, ledger %d", out, err, len(ledger(t, state)))
	}
	// --force is the terminal's way past a limit; the page has no such field.
	if out, err := ask(opts{force: true}, "+40713333333"); err != nil || !strings.Contains(out, "--force went past the limit") || len(ledger(t, state)) != 3 {
		t.Fatalf("--force = %q, %v, ledger %d", out, err, len(ledger(t, state)))
	}
	if len(*opened) != 0 {
		t.Fatalf("wa pace opened opened %v: it only records", *opened)
	}
	for _, args := range [][]string{{"opened"}, {"opened", "+40712222222", "+40715555555"}} {
		var b bytes.Buffer
		if err := commands["pace"].run(context.Background(), &b, s, "", args, opts{}, time.Time{}, time.Time{}); !errors.Is(err, errUsage) {
			t.Errorf("wa pace %q = %v, want a usage error", args, err)
		}
	}
}

// With no snapshot to look in, nobody can be known to have written to you, so
// a number counts; a name cannot be found and is an error.
func TestPaceOpenedWithoutASnapshotCounts(t *testing.T) {
	_, state, _ := paceEnv(t)
	withPace(t, drafts.PaceLimits{Hour: 5})
	dir := t.TempDir() // no snapshot in it
	ask := func(who string) error {
		var b bytes.Buffer
		return commands["pace"].run(context.Background(), &b, nil, dir, []string{"opened", who}, opts{}, time.Time{}, time.Time{})
	}
	if err := ask("+40711111111"); err != nil || len(ledger(t, state)) != 1 {
		t.Fatalf("a number with no snapshot: %v, ledger %d", err, len(ledger(t, state)))
	}
	if err := ask("Ana"); err == nil || len(ledger(t, state)) != 1 {
		t.Fatalf("a name with no snapshot: %v, ledger %d", err, len(ledger(t, state)))
	}
}

// The page's own request, through the server: the same count, the same
// refusal, and no field for --force.
func TestPageChatOpenedEndToEnd(t *testing.T) {
	outreachStore(t) // sets WA_SNAPSHOT_DIR for the page's runner
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	withPace(t, drafts.PaceLimits{Hour: 1})
	srv := newAdminServer(adminTestToken, 8765)
	post := func(body string) (int, string) {
		rec := adminPost(t, srv, "/api/act/chat_opened", body)
		m := actBody(t, rec)
		out, _ := m["output"].(string)
		if e, ok := m["error"].(string); ok {
			out = e
		}
		return rec.Code, out
	}
	if code, out := post(`{"chat":"+40712222222"}`); code != 200 || !strings.Contains(out, "pace: 1 new chats in the last hour (limit 1)") {
		t.Fatalf("a new chat: %d %q", code, out)
	}
	if code, out := post(`{"chat":"+40711111111"}`); code != 200 || !strings.Contains(out, "not counted") {
		t.Fatalf("a reply: %d %q", code, out)
	}
	code, out := post(`{"chat":"+40715555555"}`)
	if code != 422 || !strings.Contains(out, "at most 1 an hour") || !strings.Contains(out, "wa open +40715555555 --force in a terminal") {
		t.Fatalf("the limit: %d %q", code, out)
	}
	if n := len(ledger(t, state)); n != 1 {
		t.Fatalf("the ledger holds %d, want 1", n)
	}
	for _, body := range []string{`{"chat":"+40715555555","force":true}`, `{"chat":"+40715555555","text":"Salut"}`, `{"id":1}`, `{}`} {
		if code, _ := post(body); code != 400 {
			t.Errorf("%s: %d, want 400", body, code)
		}
	}
	if n := len(ledger(t, state)); n != 1 {
		t.Fatalf("a refused body changed the ledger: %d", n)
	}
}
