package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
)

// The page's two decisions on a suggested reply run the same commands as the
// terminal: Accept makes an ordinary draft (never opened, never sent), Drop
// forgets the suggestion, and neither is available to an agent over MCP.
func TestAdminSuggestActsEndToEnd(t *testing.T) {
	state := suggestEnv(t)
	srv := newAdminServer(adminTestToken, 8765)
	post := func(act, body string) (int, string) {
		t.Helper()
		rec := adminPost(t, srv, "/api/act/"+act, body)
		m := actBody(t, rec)
		s, _ := m["output"].(string)
		if e, ok := m["error"].(string); ok {
			s = e
		}
		return rec.Code, s
	}

	sgRun(t, "add", "Radu Req", "--text", "Mulțumesc!", "--why", "a trimis linkul")
	sgRun(t, "add", "Maria Req", "--text", "Nu, mulțumesc.")
	st := sgState(t, state)
	if len(st.Suggestions) != 2 {
		t.Fatalf("fixture: %d suggestions", len(st.Suggestions))
	}
	drafted := len(st.Drafts)

	// Accept: one ordinary draft, waiting, not opened; the suggestion says which.
	code, out := post("suggest_accept", `{"id":1}`)
	if code != 200 || !strings.Contains(out, `"status": "accepted"`) {
		t.Fatalf("accept: %d %q", code, out)
	}
	st = sgState(t, state)
	if len(st.Drafts) != drafted+1 {
		t.Fatalf("accept made %d drafts", len(st.Drafts)-drafted)
	}
	d := st.Drafts[len(st.Drafts)-1]
	if d.Text != "Mulțumesc!" || d.ChatJID != jidRadu || d.Status != drafts.StatusDraft || d.Opened != nil || d.Sent != nil {
		t.Errorf("accepted draft: %+v", d)
	}
	if x := st.Suggestions[0]; x.Status != drafts.SuggestionAccepted || x.Draft != d.ID {
		t.Errorf("suggestion after accept: %+v", x)
	}
	// Once only: a second accept is the command's own error and changes nothing.
	if code, out = post("suggest_accept", `{"id":1}`); code == 200 || !strings.Contains(out, "accepted") {
		t.Errorf("second accept: %d %q", code, out)
	}
	if got := len(sgState(t, state).Drafts); got != drafted+1 {
		t.Errorf("a second accept made a draft: %d", got-drafted)
	}

	// Drop: the other suggestion goes, no draft appears.
	if code, out = post("suggest_drop", `{"id":2}`); code != 200 || !strings.Contains(out, "suggestion #2 dropped") {
		t.Fatalf("drop: %d %q", code, out)
	}
	st = sgState(t, state)
	if x := st.Suggestions[1]; x.Status != drafts.SuggestionDropped || len(st.Drafts) != drafted+1 {
		t.Errorf("after drop: %+v, %d drafts", x, len(st.Drafts)-drafted)
	}
	if code, out = post("suggest_drop", `{"id":99}`); code == 200 || !strings.Contains(out, "no suggestion #99") {
		t.Errorf("drop of an unknown id: %d %q", code, out)
	}

	// The body takes an id and nothing else.
	for _, body := range []string{`{}`, `{"id":1,"text":"x"}`, `{"chat":"Radu Req"}`, `{"id":"1"}`} {
		for _, act := range []string{"suggest_accept", "suggest_drop"} {
			if code, _ := post(act, body); code != 400 && code != 422 {
				t.Errorf("%s %s: %d", act, body, code)
			}
		}
	}
	// And the same two decisions are not MCP tools, by name or by command line.
	for _, n := range []string{"suggest_accept", "suggest_drop"} {
		if _, ok := mcpFind(n); ok {
			t.Errorf("%s is an MCP tool", n)
		}
	}
	for _, v := range []string{"accept", "drop"} {
		if !mcpForbidden("suggest", []string{v, "1"}) {
			t.Errorf("mcpForbidden lets suggest %s through", v)
		}
	}
	if mcpForbidden("suggest", []string{"add", "Radu Req"}) || mcpForbidden("suggest", []string{"ls"}) {
		t.Error("mcpForbidden refuses suggest add or ls, which are tools")
	}
}

// The suggested reply is text on the page and nothing more: no link of its own, and
// its two buttons do what they say. Accepting makes a draft, and the draft gets the
// link (from draft.text, see TestAdminPageLinkHasOneSource).
func TestAdminPageSuggestionBox(t *testing.T) {
	js, err := adminPage.ReadFile("adminpage/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	i := strings.Index(src, "function suggestionBox(")
	if i < 0 {
		t.Fatal("the page has no suggestionBox")
	}
	body := src[i:]
	if j := strings.Index(body, "\n}\n"); j > 0 {
		body = body[:j]
	}
	for _, want := range []string{
		`button('Accept as a draft', () => change('suggest_accept', { id: s.id }))`,
		`button('Drop', () => change('suggest_drop', { id: s.id }), 'warn')`,
		`h('div', { class: 'msg me' }, s.text)`,
		`copyButton('Copy text', s.text)`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("suggestionBox lost %q", want)
		}
	}
	for _, bad := range []string{"waUrl", "whatsapp://", "href", "openDraft", "innerHTML", "draft_opened"} {
		if strings.Contains(body, bad) {
			t.Errorf("suggestionBox uses %s: a suggestion is text until it is accepted", bad)
		}
	}
	// It shows on the Today tab only for a row that has one, and its tag says so.
	if !regexp.MustCompile(`if \(r\.suggestion\) extra\.push\(suggestionBox\(r\.suggestion\)\);`).MatchString(src) {
		t.Error("the Today tab does not show a row's suggestion")
	}
	if !strings.Contains(src, "r.suggestion ? h('div', null, tag('suggested reply')) : null") {
		t.Error("a queue row with a suggestion does not say so")
	}
	// Accepting says what happened in words, not as JSON.
	if !strings.Contains(src, "flash('ok', outcome(out) || 'Done.', undoChat)") || !strings.Contains(src, "if (o && o.suggestion && o.draft) return 'Suggestion #'") {
		t.Error("the page shows the raw JSON of an accepted suggestion")
	}
}
