package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
)

// suggestEnv is the requests fixture with its state file (a draft waits for
// Nico, one was opened for Maria) and a WhatsApp that must never be opened:
// suggesting, accepting and dropping only change the state file.
func suggestEnv(t *testing.T) string {
	t.Helper()
	requestsStore(t)
	state := requestsState(t)
	old := deliverDraft
	deliverDraft = func(context.Context, target, string) (string, error) {
		t.Error("a suggestion opened WhatsApp or the clipboard")
		return "", errors.New("opened")
	}
	t.Cleanup(func() { deliverDraft = old })
	return state
}

func sgRun(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runCmd(t, "suggest", args...)
	if err != nil {
		t.Fatalf("wa suggest %q: %v\n%s", args, err, out)
	}
	return out
}

func sgFail(t *testing.T, want string, args ...string) error {
	t.Helper()
	out, err := runCmd(t, "suggest", args...)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("wa suggest %q: err %v, out %q; want an error with %q", args, err, out, want)
	}
	return err
}

func sgState(t *testing.T, state string) *drafts.State {
	t.Helper()
	st, err := drafts.Load(state)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func sgHas(t *testing.T, what, out string, parts ...string) {
	t.Helper()
	wants(t, what, out, parts...)
}

func sgHasNot(t *testing.T, what, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(out, p) {
			t.Errorf("%s: %q must not be in\n%s", what, p, out)
		}
	}
}

func TestSuggestAddLsShowDrop(t *testing.T) {
	state := suggestEnv(t)
	before := sgState(t, state)

	out := sgRun(t, "add", "Radu Req", "--text", "Mulțumesc, trimit mâine.", "--why", "a trimis linkul")
	sgHas(t, "add", out, "suggestion #1 for Radu Req +40731000002: Mulțumesc, trimit mâine.",
		"no draft is made and nothing is sent", "wa suggest accept 1", "wa suggest drop 1")
	sgHasNot(t, "add", out, "replaces")

	st := sgState(t, state)
	if len(st.Suggestions) != 1 {
		t.Fatalf("%d suggestions", len(st.Suggestions))
	}
	x := st.Suggestions[0]
	if x.ID != 1 || x.ChatJID != jidRadu || x.Chat != "Radu Req" || x.Phone != "+40731000002" || x.Group || x.Text != "Mulțumesc, trimit mâine." ||
		x.Why != "a trimis linkul" || x.Status != drafts.SuggestionWaiting || x.Created.IsZero() || x.Decided != nil || x.Draft != 0 {
		t.Fatalf("stored suggestion = %+v", x)
	}
	// State only: no draft was made, none was opened or sent, nothing else moved.
	if len(st.Drafts) != len(before.Drafts) || st.NextID != before.NextID || len(st.Done) != len(before.Done) {
		t.Fatalf("a suggestion changed the drafts: %d drafts, next %d", len(st.Drafts), st.NextID)
	}
	for i, d := range st.Drafts {
		if d.Status != before.Drafts[i].Status || d.Text != before.Drafts[i].Text || (d.Opened == nil) != (before.Drafts[i].Opened == nil) || d.Sent != nil {
			t.Errorf("draft #%d changed: %+v", d.ID, d)
		}
	}

	sgHas(t, "ls", sgRun(t, "ls"), "ID", "STATUS", "#1", "waiting", "Radu Req", "+40731000002", "Mulțumesc, trimit mâine.")
	sgHas(t, "list", sgRun(t, "list"), "#1")
	show := sgRun(t, "show", "1")
	sgHas(t, "show", show, "suggestion #1, waiting, for Radu Req +40731000002", "why: a trimis linkul", "---\nMulțumesc, trimit mâine.\n---")
	sgHasNot(t, "show", show, "became draft")
	sgHas(t, "show #1", sgRun(t, "show", "#1"), "suggestion #1")
	var one drafts.Suggestion
	if err := json.Unmarshal([]byte(sgRun(t, "show", "1", "--json")), &one); err != nil || one.ID != 1 || one.Text != x.Text || one.Why != x.Why {
		t.Fatalf("show --json = %+v, %v", one, err)
	}
	var list []drafts.Suggestion
	if err := json.Unmarshal([]byte(sgRun(t, "ls", "--json")), &list); err != nil || len(list) != 1 || list[0].ID != 1 {
		t.Fatalf("ls --json = %+v, %v", list, err)
	}

	sgHas(t, "drop", sgRun(t, "drop", "1"), "suggestion #1 dropped")
	sgHas(t, "ls after drop", sgRun(t, "ls"), "no suggestions waiting")
	if out := sgRun(t, "ls", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("ls --json with nothing waiting = %q, want []", out)
	}
	sgHas(t, "ls --all", sgRun(t, "ls", "--all"), "#1", "dropped")
	if st := sgState(t, state); st.Suggestions[0].Status != drafts.SuggestionDropped || st.Suggestions[0].Decided == nil || len(st.Drafts) != 2 {
		t.Fatalf("after drop: %+v", st.Suggestions[0])
	}
	sgHas(t, "show dropped", sgRun(t, "show", "1"), "suggestion #1, dropped")
	sgFail(t, "is dropped", "drop", "1")
}

func TestSuggestAddRefusals(t *testing.T) {
	state := suggestEnv(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "wa suggest add CHAT"},
		{[]string{"nonsense"}, `not "nonsense"`},
		{[]string{"add", "Radu Req"}, "wa suggest add CHAT --text"},
		{[]string{"add", "--text", "x"}, "wa suggest add CHAT --text"},
		{[]string{"add", "Radu Req", "Eli Req", "--text", "x"}, "wa suggest add CHAT --text"},
		{[]string{"add", "Radu Req", "--text", " \n "}, "text is empty"},
		{[]string{"add", "Radu Req", "--text", strings.Repeat("a", 1501)}, "1501 characters, at most 1500"},
		{[]string{"add", "Radu Req", "--text", "x", "--why", strings.Repeat("w", 201)}, "reason is 201 characters, at most 200"},
		{[]string{"add", "Nobody At All", "--text", "x"}, "no person or group matches"},
		{[]string{"add", "Req", "--text", "x"}, "people match"},
		{[]string{"ls", "extra"}, "wa suggest ls"},
		{[]string{"show"}, "give one suggestion number"},
		{[]string{"show", "1", "2"}, "give one suggestion number"},
		{[]string{"show", "abc"}, `"abc" is not a suggestion number`},
		{[]string{"show", "0"}, `"0" is not a suggestion number`},
		{[]string{"show", "99"}, "no suggestion #99"},
		{[]string{"accept"}, "give one suggestion number"},
		{[]string{"accept", "99"}, "no suggestion #99"},
		{[]string{"drop"}, "give one suggestion number"},
		{[]string{"drop", "99"}, "no suggestion #99"},
	} {
		sgFail(t, c.want, c.args...)
	}
	if st := sgState(t, state); len(st.Suggestions) != 0 || st.NextSuggestionID != 0 || len(st.Drafts) != 2 {
		t.Fatalf("a refused command changed the state: %+v", st)
	}

	// The limits are inclusive.
	sgRun(t, "add", "Radu Req", "--text", strings.Repeat("ă", 1500), "--why", strings.Repeat("ș", 200))
	if st := sgState(t, state); len(st.Suggestions) != 1 || len([]rune(st.Suggestions[0].Text)) != 1500 || len([]rune(st.Suggestions[0].Why)) != 200 {
		t.Fatalf("1500 characters and a 200 character reason were not kept: %+v", st.Suggestions)
	}
}

func TestSuggestTextFromStdinAndGroups(t *testing.T) {
	state := suggestEnv(t)
	old := stdin
	stdin = strings.NewReader("Bună!\nVii mâine?\n\n")
	defer func() { stdin = old }()
	sgRun(t, "add", "Eli Req", "--text", "-")
	if st := sgState(t, state); st.Suggestions[0].Text != "Bună!\nVii mâine?" {
		t.Fatalf("text from stdin = %q", st.Suggestions[0].Text)
	}

	// A group works as in wa draft add; its draft is a group's draft.
	sgRun(t, "add", "Book Club", "--text", "Bine ați venit!")
	st := sgState(t, state)
	g := st.Suggestions[1]
	if g.ChatJID != "222@g.us" || g.Chat != "Book Club" || !g.Group || g.Phone != "" {
		t.Fatalf("group suggestion = %+v", g)
	}
	out := sgRun(t, "accept", "2")
	sgHas(t, "accept group", out, "suggestion #2 accepted: draft #3 for Book Club: Bine ați venit!")
	if d, _ := sgState(t, state).Find(3); !d.Group || d.ChatJID != "222@g.us" || d.Phone != "" {
		t.Fatalf("draft for the group = %+v", d)
	}
}

func TestSuggestReplacesTheWaitingOneOfAChat(t *testing.T) {
	state := suggestEnv(t)
	sgRun(t, "add", "Radu Req", "--text", "first")
	sgRun(t, "add", "Eli Req", "--text", "for Eli")
	out := sgRun(t, "add", "+40731000002", "--text", "second") // the same chat, by its number
	sgHas(t, "replace", out, "suggestion #3 for Radu Req +40731000002: second", "it replaces suggestion #1")
	sgHasNot(t, "replace", out, "replaces suggestion #2")
	st := sgState(t, state)
	var got []string
	for _, x := range st.Suggestions {
		got = append(got, fmt.Sprintf("%d:%s:%s", x.ID, x.Chat, x.Text))
	}
	if want := "2:Eli Req:for Eli 3:Radu Req:second"; strings.Join(got, " ") != want {
		t.Fatalf("suggestions = %v, want %s", got, want)
	}
	var j struct {
		Suggestion drafts.Suggestion `json:"suggestion"`
		Replaced   int               `json:"replaced"`
	}
	if err := json.Unmarshal([]byte(sgRun(t, "add", "Radu Req", "--text", "third", "--json")), &j); err != nil || j.Replaced != 3 || j.Suggestion.ID != 4 || j.Suggestion.Text != "third" {
		t.Fatalf("add --json = %+v, %v", j, err)
	}
	var k map[string]any
	if err := json.Unmarshal([]byte(sgRun(t, "add", "Maria Req", "--text", "new chat", "--json")), &k); err != nil {
		t.Fatal(err)
	}
	if _, ok := k["replaced"]; ok {
		t.Errorf("add --json for a chat with no waiting suggestion says it replaced one: %v", k)
	}
}

func TestSuggestAtMostThirtyWaiting(t *testing.T) {
	state := suggestEnv(t)
	for i := 0; i < 30; i++ {
		sgRun(t, "add", fmt.Sprintf("+4073110%04d", i), "--text", "hi")
	}
	err := sgFail(t, "30 suggestions already wait", "add", "Eli Req", "--text", "one too many")
	if errors.Is(err, errUsage) {
		t.Errorf("the cap is not a usage error: %v", err)
	}
	if st := sgState(t, state); len(st.ListSuggestions(false)) != 30 || st.NextSuggestionID != 31 {
		t.Fatalf("%d waiting, next %d", len(st.ListSuggestions(false)), st.NextSuggestionID)
	}
	// A new text for a chat that has one is not one more.
	sgRun(t, "add", "+40731100005", "--text", "better")
	if st := sgState(t, state); len(st.ListSuggestions(false)) != 30 {
		t.Fatalf("%d waiting after a replacement", len(st.ListSuggestions(false)))
	}
	// Deciding on one makes room.
	sgRun(t, "drop", "1")
	sgRun(t, "add", "Eli Req", "--text", "room now")
	if st := sgState(t, state); len(st.ListSuggestions(false)) != 30 {
		t.Fatalf("%d waiting", len(st.ListSuggestions(false)))
	}
}

func TestSuggestAccept(t *testing.T) {
	state := suggestEnv(t)

	// What wa draft add makes for Radu, to compare with: it says what the draft answers.
	sgRunDraft := func(args ...string) {
		t.Helper()
		if out, err := runCmd(t, "draft", args...); err != nil {
			t.Fatalf("wa draft %q: %v\n%s", args, err, out)
		}
	}
	sgRunDraft("add", "Radu Req", "--text", "reference")
	ref, _ := sgState(t, state).Find(3)
	if !strings.Contains(ref.ReplyTo, "https://example.org/radu") {
		t.Fatalf("the reference draft answers %q", ref.ReplyTo)
	}
	refReply := ref.ReplyTo
	sgRunDraft("drop", "3")

	sgRun(t, "add", "Radu Req", "--text", "Mulțumesc!", "--why", "a trimis linkul")
	out := sgRun(t, "accept", "1")
	sgHas(t, "accept", out, "suggestion #1 accepted: draft #4 for Radu Req +40731000002: Mulțumesc!", "nothing is sent", "wa draft open 4")

	st := sgState(t, state)
	d, err := st.Find(4)
	if err != nil {
		t.Fatal(err)
	}
	if d.Text != "Mulțumesc!" || d.ChatJID != jidRadu || d.Chat != "Radu Req" || d.Phone != "+40731000002" || d.Group || d.Status != drafts.StatusDraft ||
		d.ReplyTo != refReply || d.Opened != nil || d.Sent != nil || d.Template != "" || d.Campaign != "" || d.Created.IsZero() || !d.Open() {
		t.Fatalf("accepted draft = %+v (wa draft add made ReplyTo %q)", d, refReply)
	}
	x := st.Suggestions[0]
	if x.Status != drafts.SuggestionAccepted || x.Draft != 4 || x.Decided == nil || x.Text != "Mulțumesc!" {
		t.Fatalf("suggestion after accept = %+v", x)
	}
	sgHas(t, "draft ls", sgMust(t, "draft", "ls"), "#4", "Mulțumesc!")
	sgHas(t, "suggest ls", sgRun(t, "ls"), "no suggestions waiting")
	sgHas(t, "suggest show", sgRun(t, "show", "1"), "suggestion #1, accepted", "became draft #4")

	// Once only, and an accepted one cannot be dropped.
	n := len(st.Drafts)
	sgFail(t, "suggestion #1 is accepted", "accept", "1")
	sgFail(t, "suggestion #1 is accepted", "drop", "1")
	if got := len(sgState(t, state).Drafts); got != n {
		t.Fatalf("a refused accept made %d draft(s)", got-n)
	}

	// A dropped one cannot be accepted.
	sgRun(t, "add", "Eli Req", "--text", "x")
	sgRun(t, "drop", "2")
	sgFail(t, "suggestion #2 is dropped", "accept", "2")

	// --json
	sgRun(t, "add", "Sam Req", "--text", "ok, ți-l trimit")
	var j struct {
		Suggestion drafts.Suggestion `json:"suggestion"`
		Draft      drafts.Draft      `json:"draft"`
	}
	if err := json.Unmarshal([]byte(sgRun(t, "accept", "3", "--json")), &j); err != nil {
		t.Fatal(err)
	}
	if j.Suggestion.Status != drafts.SuggestionAccepted || j.Suggestion.Draft != j.Draft.ID || j.Draft.ID != 5 || j.Draft.Text != "ok, ți-l trimit" || j.Draft.Status != drafts.StatusDraft {
		t.Fatalf("accept --json = %+v", j)
	}
}

func sgMust(t *testing.T, cmd string, args ...string) string {
	t.Helper()
	out, err := runCmd(t, cmd, args...)
	if err != nil {
		t.Fatalf("wa %s %q: %v\n%s", cmd, args, err, out)
	}
	return out
}

func TestSuggestAcceptRefusesAChatWithAnOpenDraft(t *testing.T) {
	state := suggestEnv(t) // draft #1 waits for Nico, #2 was opened for Maria
	sgRun(t, "add", "Nico Req", "--text", "for Nico")
	sgRun(t, "add", "Maria Req", "--text", "for Maria")
	for _, c := range []struct{ id, draft string }{{"1", "#1"}, {"2", "#2"}} {
		sgFail(t, "already has an open draft ("+c.draft+")", "accept", c.id)
	}
	st := sgState(t, state)
	if len(st.Drafts) != 2 || st.NextID != 3 {
		t.Fatalf("a refused accept changed the drafts: %d, next %d", len(st.Drafts), st.NextID)
	}
	for _, x := range st.Suggestions {
		if x.Status != drafts.SuggestionWaiting || x.Draft != 0 || x.Decided != nil {
			t.Errorf("a refused accept changed suggestion #%d: %+v", x.ID, x)
		}
	}

	// The person decides which stays: once Nico's draft is dropped, it goes through.
	sgMust(t, "draft", "drop", "1")
	sgHas(t, "accept after dropping the draft", sgRun(t, "accept", "1"), "suggestion #1 accepted: draft #3 for Nico Req")
	// A draft that was sent is not open.
	drafts.Update(state, func(st *drafts.State) error {
		d, _ := st.Find(2)
		d.Status = drafts.StatusSent
		return nil
	})
	sgHas(t, "accept after the draft was sent", sgRun(t, "accept", "2"), "suggestion #2 accepted: draft #4 for Maria Req")
}

// A suggestion is never counted as a draft: not listed, not opened, not in a
// campaign's numbers, not in the inbox's draft column, not in the digest.
func TestSuggestionsAreNeverDrafts(t *testing.T) {
	state := suggestEnv(t) // draft #1 waits for Nico, #2 was opened for Maria
	sgMust(t, "campaign", "add", "walk", "--text", "Hi {first}", "Eli Req")
	// Nico's draft #1, Maria's #2 (opened), Eli's #3 (campaign walk). Four
	// suggestions: Radu, Sam, Nico (who has a draft) and Eli (who is in the campaign).
	marks := map[string]string{"Radu Req": "SUGGESTED-RADU", "Sam Req": "SUGGESTED-SAM", "Nico Req": "SUGGESTED-NICO", "Eli Req": "SUGGESTED-ELI"}
	for name, text := range marks {
		sgRun(t, "add", name, "--text", text)
	}
	st := sgState(t, state)
	if len(st.Drafts) != 3 || len(st.ListSuggestions(false)) != 4 {
		t.Fatalf("%d drafts, %d suggestions", len(st.Drafts), len(st.ListSuggestions(false)))
	}
	all := func(out string) { sgHasNot(t, "output", out, "SUGGESTED") }

	// draft ls
	ids := func(out string) string {
		var ds []drafts.Draft
		if err := json.Unmarshal([]byte(out), &ds); err != nil {
			t.Fatalf("%v: %q", err, out)
		}
		var got []string
		for _, d := range ds {
			got = append(got, fmt.Sprint(d.ID))
		}
		return strings.Join(got, ",")
	}
	for _, args := range [][]string{{"ls", "--json"}, {"ls", "--all", "--json"}} {
		out := sgMust(t, "draft", args...)
		all(out)
		if got := ids(out); got != "1,2,3" {
			t.Errorf("draft %v lists %s, want 1,2,3", args, got)
		}
	}
	all(sgMust(t, "draft", "ls"))
	all(sgMust(t, "draft", "show", "1"))

	// draft open --next: the oldest draft is Nico's, and in the campaign it is Eli's.
	if out := sgMust(t, "draft", "open", "--next", "--print"); out != "whatsapp://send?phone=40731000005&text=Salut%20Nico\n" {
		t.Errorf("draft open --next = %q", out)
	}
	if out := sgMust(t, "draft", "open", "--next", "--campaign", "walk", "--print"); out != "whatsapp://send?phone=40731000003&text=Hi%20Eli\n" {
		t.Errorf("draft open --next --campaign walk = %q", out)
	}

	// campaign: one person, one draft to open; Eli's suggestion adds nothing.
	var fs []funnel
	out := sgMust(t, "campaign", "ls", "--json")
	if err := json.Unmarshal([]byte(out), &fs); err != nil || len(fs) != 1 || fs[0].People != 1 || fs[0].ToOpen != 1 || fs[0].Opened+fs[0].Sent+fs[0].OtherWords+fs[0].Dropped != 0 {
		t.Fatalf("campaign ls = %+v, %v", fs, err)
	}
	all(out)
	all(sgMust(t, "campaign", "show", "walk"))

	// inbox: Radu wrote last, so he is in the list, with no draft.
	var rows []struct {
		Chat  struct{ JID string } `json:"chat"`
		Draft *drafts.Draft        `json:"draft"`
	}
	out = sgMust(t, "inbox", "--json")
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.Chat.JID == jidRadu {
			found = true
			if r.Draft != nil {
				t.Errorf("Radu has only a suggestion, the inbox shows the draft %+v", r.Draft)
			}
		}
	}
	if !found {
		t.Fatalf("Radu is not in the inbox: %s", out)
	}
	all(out)
	all(sgMust(t, "inbox"))

	// digest: the drafts are Nico's and Eli's to open and Maria's opened; no suggestion adds to them.
	var dg struct {
		ToOpen int `json:"drafts_to_open"`
		Opened int `json:"drafts_opened_not_seen_sent"`
	}
	out = sgMust(t, "digest", "--json")
	if err := json.Unmarshal([]byte(out), &dg); err != nil || dg.ToOpen != 2 || dg.Opened != 1 {
		t.Fatalf("digest drafts = %+v, %v", dg, err)
	}
	all(out)
	all(sgMust(t, "digest"))

	// A state that holds suggestions and no draft at all.
	t.Setenv("WA_STATE_FILE", state+".only-suggestions")
	sgRun(t, "add", "Radu Req", "--text", "SUGGESTED-RADU")
	sgRun(t, "add", "Eli Req", "--text", "SUGGESTED-ELI")
	sgHas(t, "draft ls", sgMust(t, "draft", "ls"), "no drafts waiting")
	if out := sgMust(t, "draft", "ls", "--all", "--json"); strings.TrimSpace(out) != "null" {
		t.Errorf("draft ls --all --json = %q, want null: no drafts", out)
	}
	sgHas(t, "draft open --next", sgMust(t, "draft", "open", "--next"), "no draft waits to be opened")
	sgHas(t, "campaign ls", sgMust(t, "campaign", "ls"), "no campaigns yet")
	out = sgMust(t, "digest", "--json")
	if err := json.Unmarshal([]byte(out), &dg); err != nil || dg.ToOpen != 0 || dg.Opened != 0 {
		t.Fatalf("digest drafts with only suggestions = %+v, %v", dg, err)
	}
	sgHasNot(t, "digest", sgMust(t, "digest"), "DRAFTS")
	sgHas(t, "digest", sgMust(t, "digest"), "WAITING FOR YOU")
}

// A suggestion does not make a person "drafted" for a requests campaign.
func TestSuggestionIsNotADraftForRequests(t *testing.T) {
	suggestEnv(t)
	sgRun(t, "add", "+40731000001", "--text", "SUGGESTED-IOANA") // Ioana asked to join and nothing is written yet
	var res struct {
		Drafts  []drafts.Draft `json:"drafts"`
		Skipped []skipped      `json:"skipped"`
	}
	out := sgMust(t, "campaign", "add", "tedx", "--requests", "TEDx Global", "--text", "Salut {first}", "--json")
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	var made []string
	for _, d := range res.Drafts {
		made = append(made, d.Chat)
	}
	if !strings.Contains(strings.Join(made, ","), "Ioana Req") {
		t.Fatalf("Ioana has only a suggestion, so she gets a draft; the campaign made %v", made)
	}
	for _, sk := range res.Skipped {
		if sk.Name == "Ioana Req" {
			t.Errorf("Ioana was skipped: %+v", sk)
		}
	}
	sgHasNot(t, "campaign add", out, "SUGGESTED")
}

func TestTodayShowsASuggestionOnARowThatIsThereAnyway(t *testing.T) {
	suggestEnv(t)
	page := func() (todayPage, string) {
		t.Helper()
		out := sgMust(t, "today", "--json", "--limit", "100")
		var p todayPage
		if err := json.Unmarshal([]byte(out), &p); err != nil {
			t.Fatal(err)
		}
		return p, out
	}
	base, raw := page()
	if _, ok := rowFor(base, jidRadu); !ok {
		t.Fatalf("Radu answered and has no row: %+v", base.Rows)
	}
	if _, ok := rowFor(base, jidZed); ok {
		t.Fatal("Zed is marked done and has a row")
	}
	sgHasNot(t, "today without suggestions", raw, `"suggestion"`)

	sgRun(t, "add", "Radu Req", "--text", "Mulțumesc pentru link!", "--why", "a trimis linkul")
	sgRun(t, "add", "Zed Req", "--text", "SUGGESTED-ZED")
	sgRun(t, "add", "Ioana Req", "--text", "Salut!") // asked to join, no answer yet: a row
	p, raw := page()
	if p.Total != base.Total || len(p.Rows) != len(base.Rows) {
		t.Fatalf("suggestions changed the rows: %d -> %d", base.Total, p.Total)
	}
	if _, ok := rowFor(p, jidZed); ok {
		t.Error("a suggestion made a row for Zed")
	}
	sgHasNot(t, "today", raw, "SUGGESTED-ZED")
	radu, _ := rowFor(p, jidRadu)
	if radu.Suggestion == nil || radu.Suggestion.ID != 1 || radu.Suggestion.Text != "Mulțumesc pentru link!" || radu.Suggestion.Why != "a trimis linkul" {
		t.Fatalf("Radu's row = %+v", radu)
	}
	if radu.Draft != nil {
		t.Errorf("a suggestion shows as Radu's draft: %+v", radu.Draft)
	}
	ioana, ok := rowFor(p, "40731000001@s.whatsapp.net")
	if !ok || ioana.Suggestion == nil || ioana.Suggestion.ID != 3 || ioana.Suggestion.Why != "" {
		t.Fatalf("Ioana's row = %+v, %v", ioana, ok)
	}
	withSuggestion := 0
	for _, r := range p.Rows {
		if r.Suggestion != nil {
			withSuggestion++
		}
	}
	if withSuggestion != 2 {
		t.Errorf("%d rows carry a suggestion, want 2 (Radu and Ioana)", withSuggestion)
	}

	// Replaced, accepted or dropped: it is no longer on the row.
	sgRun(t, "add", "Radu Req", "--text", "Altceva")
	p, _ = page()
	if r, _ := rowFor(p, jidRadu); r.Suggestion == nil || r.Suggestion.Text != "Altceva" || r.Suggestion.ID != 4 {
		t.Errorf("the replacing suggestion is not on Radu's row: %+v", r.Suggestion)
	}
	sgRun(t, "drop", "4")
	sgRun(t, "accept", "3")
	p, raw = page()
	for _, r := range p.Rows {
		if r.Suggestion != nil {
			t.Errorf("row %s still carries suggestion %+v", r.JID, r.Suggestion)
		}
	}
	sgHasNot(t, "today", raw, `"suggestion"`)
	// Ioana now has a real draft, from the accepted suggestion.
	if r, _ := rowFor(p, "40731000001@s.whatsapp.net"); r.Draft == nil || r.Draft.Text != "Salut!" {
		t.Errorf("Ioana's row after accepting = %+v", r)
	}
}

func TestSuggestIsInHelp(t *testing.T) {
	c, ok := commands["suggest"]
	if !ok || c.noStore {
		t.Fatalf("wa suggest = %+v", c)
	}
	for _, part := range []string{"wa suggest add CHAT --text T [--why W]", "wa suggest ls [--all]", "wa suggest show ID", "wa suggest accept ID", "wa suggest drop ID"} {
		if !strings.Contains(helpText(), part) {
			t.Errorf("help lacks %q", part)
		}
	}
	for _, l := range strings.Split(strings.TrimSuffix(c.usage, "\n"), "\n") {
		if !strings.HasPrefix(l, "  ") {
			t.Errorf("help line not like the others: %q", l)
		}
	}
}

// accept and drop are the person's: no tool runs them, and the tools that
// file and list are the only ones for suggestions.
func TestMCPSuggestDecisionsAreNotTools(t *testing.T) {
	f := &mcpFake{out: "{}"}
	mcpUseFake(t, f)
	got := mcpSession(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		mcpCallLine(2, "suggest_accept", `{"id":1}`), mcpCallLine(3, "suggest_drop", `{"id":1}`), mcpCallLine(4, "contacts", `{}`))
	var names []string
	for _, x := range got[0]["result"].(map[string]any)["tools"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	listed := strings.Join(names, " ")
	for _, want := range []string{"suggest_add", "suggest_list"} {
		if !strings.Contains(" "+listed+" ", " "+want+" ") {
			t.Errorf("no tool %s", want)
		}
	}
	for _, tl := range mcpTools {
		if tl.cmd == "suggest" && len(tl.verb) > 0 && (tl.verb[0] == "accept" || tl.verb[0] == "drop") || tl.cmd == "contacts" {
			t.Errorf("tool %s runs wa %s %v", tl.name, tl.cmd, tl.verb)
		}
	}
	for i, id := range []float64{2, 3, 4} {
		if got[i+1]["id"] != id || mcpErrCode(got[i+1]) != -32602 {
			t.Errorf("answer %d = %v, want an unknown tool error", i+1, got[i+1])
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("ran %q", f.calls)
	}

	// suggest_add and suggest_list write and read: the first changes only state.
	for _, name := range []string{"suggest_add", "suggest_list"} {
		tl, ok := mcpFind(name)
		if !ok || tl.write != (name == "suggest_add") {
			t.Errorf("%s = %+v", name, tl)
		}
	}
	tl, _ := mcpFind("suggest_add")
	for _, part := range []string{"only when the user asked for suggested replies", "read the thread with the other tools", "saved on this Mac", "never opened or sent", "only the person can accept", "nothing is sent"} {
		if !strings.Contains(strings.ToLower(tl.desc), strings.ToLower(part)) {
			t.Errorf("suggest_add description lacks %q: %s", part, tl.desc)
		}
	}
}
