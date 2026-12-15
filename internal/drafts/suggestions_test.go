package drafts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var sgNow = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

const (
	sgEli   = "40731000003@s.whatsapp.net"
	sgRadu  = "40731000002@s.whatsapp.net"
	sgMaria = "40731000004@s.whatsapp.net"
)

func sg(chat, text string) Suggestion { return Suggestion{ChatJID: chat, Chat: "Chat", Text: text} }

// A state file written before suggestions existed loads, and a state that
// never held a suggestion is written byte for byte as it was before: no new
// key, nothing reordered.
func TestStateWithoutSuggestionsIsWrittenAsBefore(t *testing.T) {
	// The State of the commit before suggestions, field for field.
	type legacy struct {
		NextID    int                 `json:"next_id"`
		Drafts    []Draft             `json:"drafts"`
		Templates map[string]string   `json:"templates,omitempty"`
		Done      map[string]Done     `json:"done,omitempty"`
		Campaigns map[string]Campaign `json:"campaigns,omitempty"`
	}
	until := sgNow.Add(48 * time.Hour)
	old := legacy{
		NextID:    3,
		Drafts:    []Draft{{ID: 2, ChatJID: sgEli, Chat: "Eli", Text: "Salut", Status: StatusDraft, Created: sgNow, Updated: sgNow}},
		Templates: map[string]string{"walk": "Hi {first}"},
		Done:      map[string]Done{sgRadu: {At: sgNow, Until: &until}},
		Campaigns: map[string]Campaign{"may": {Name: "may", Text: "Hi", Created: sgNow, People: []string{sgEli}}},
	}
	b, err := json.MarshalIndent(old, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Suggestions) != 0 || st.NextSuggestionID != 0 || len(st.Drafts) != 1 || st.NextID != 3 {
		t.Fatalf("old file loaded as %+v", st)
	}
	if _, err := Update(path, func(*State) error { return nil }); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(b) {
		t.Fatalf("a state without suggestions changed on disk:\n--- before\n%s--- after\n%s", b, got)
	}
	for _, key := range []string{"suggestion", "next_suggestion_id"} {
		if strings.Contains(string(got), key) {
			t.Errorf("key %q written for a state without suggestions", key)
		}
	}

	// An empty state as well.
	empty := filepath.Join(t.TempDir(), "empty.json")
	if _, err := Update(empty, func(*State) error { return nil }); err != nil {
		t.Fatal(err)
	}
	eb, _ := os.ReadFile(empty)
	want, _ := json.MarshalIndent(legacy{NextID: 1}, "", "  ")
	if string(eb) != string(want)+"\n" {
		t.Fatalf("empty state = %q, want %q", eb, want)
	}
}

func TestSuggestionsRoundTripAndKeepTheirKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if _, err := Update(path, func(st *State) error {
		s, err := st.AddSuggestion(Suggestion{ChatJID: sgEli, Chat: "Eli", Phone: "+40731000003", Text: "Da, vin.", Why: "ea a întrebat de mai"}, sgNow)
		if err != nil {
			return err
		}
		if _, err := st.AddSuggestion(sg(sgRadu, "Salut"), sgNow); err != nil {
			return err
		}
		return st.DropSuggestion(s.ID, sgNow.Add(time.Hour))
	}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	for _, key := range []string{`"next_suggestion_id": 3`, `"suggestions": [`, `"chat_jid": "40731000003@s.whatsapp.net"`, `"status": "dropped"`,
		`"why": "ea a întrebat de mai"`, `"decided": "2026-12-14T10:00:00Z"`, `"created": "2026-12-14T09:00:00Z"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("state file lacks %s:\n%s", key, raw)
		}
	}
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Suggestions) != 2 || st.NextSuggestionID != 3 || st.NextID != 1 || len(st.Drafts) != 0 {
		t.Fatalf("after the round trip: %+v", st)
	}
	a := st.Suggestions[0]
	if a.ID != 1 || a.Status != SuggestionDropped || a.Decided == nil || !a.Decided.Equal(sgNow.Add(time.Hour)) || a.Phone != "+40731000003" || a.Why == "" {
		t.Errorf("first suggestion = %+v", a)
	}
}

func TestLoadRepairsTheSuggestionCounter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(path, []byte(`{"next_id": 1, "drafts": [], "suggestions": [{"id": 7, "chat_jid": "a", "text": "x", "status": "waiting"}]}`), 0o600)
	st, err := Load(path)
	if err != nil || st.NextSuggestionID != 8 {
		t.Fatalf("next suggestion id after #7 = %d (%v), want 8", st.NextSuggestionID, err)
	}
	// A counter that is already ahead stays.
	os.WriteFile(path, []byte(`{"next_id": 1, "next_suggestion_id": 20, "suggestions": [{"id": 7, "chat_jid": "a", "text": "x", "status": "waiting"}]}`), 0o600)
	if st, _ := Load(path); st.NextSuggestionID != 20 {
		t.Fatalf("a counter ahead of the ids was changed to %d", st.NextSuggestionID)
	}
}

func TestAddSuggestion(t *testing.T) {
	st := &State{NextID: 1}
	s, err := st.AddSuggestion(Suggestion{ChatJID: sgEli, Chat: "Eli", Text: "  Da, vin.\n", Why: " a întrebat ", Status: SuggestionAccepted, Draft: 9, Decided: &sgNow}, sgNow)
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != 1 || s.Status != SuggestionWaiting || !s.Created.Equal(sgNow) || s.Text != "Da, vin." || s.Why != "a întrebat" || s.Decided != nil || s.Draft != 0 {
		t.Fatalf("stored suggestion = %+v", s)
	}
	if got := st.Suggestions[0]; got.ID != s.ID || got.Text != s.Text || st.NextSuggestionID != 2 {
		t.Fatalf("state holds %+v, next %d", got, st.NextSuggestionID)
	}
	r, _ := st.AddSuggestion(sg(sgRadu, "Salut"), sgNow)
	if r.ID != 2 || len(st.Suggestions) != 2 {
		t.Fatalf("second suggestion = %+v, %d in state", r, len(st.Suggestions))
	}

	// A new one for the same chat replaces the waiting one, with a new number.
	e2, err := st.AddSuggestion(sg(sgEli, "Poate"), sgNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if e2.ID != 3 || len(st.Suggestions) != 2 {
		t.Fatalf("replacement = %+v, %d in state", e2, len(st.Suggestions))
	}
	if _, err := st.FindSuggestion(1); err == nil {
		t.Error("the replaced suggestion #1 is still there")
	}
	if w, ok := st.WaitingSuggestion(sgEli); !ok || w.Text != "Poate" || w.ID != 3 {
		t.Errorf("waiting for Eli = %+v, %v", w, ok)
	}
	if w, ok := st.WaitingSuggestion(sgRadu); !ok || w.ID != 2 {
		t.Errorf("Radu's suggestion = %+v, %v", w, ok)
	}

	// A suggestion is not a draft: its own list, its own numbers.
	if len(st.Drafts) != 0 || st.NextID != 1 || len(st.List(true)) != 0 {
		t.Errorf("a suggestion made a draft: %+v", st)
	}
	if _, ok := st.Next(); ok {
		t.Error("a suggestion is the next draft to open")
	}
	if _, ok := st.Latest(sgEli); ok {
		t.Error("a suggestion is the latest draft of the chat")
	}
	d := st.Add(Draft{ChatJID: sgMaria, Text: "x"}, sgNow)
	if d.ID != 1 || st.NextSuggestionID != 4 {
		t.Errorf("draft #%d, next suggestion %d: the counters are one", d.ID, st.NextSuggestionID)
	}
}

func TestAddSuggestionKeepsOnlyOneWaitingPerChatButHistory(t *testing.T) {
	st := &State{NextID: 1}
	a, _ := st.AddSuggestion(sg(sgEli, "one"), sgNow)
	if err := st.DropSuggestion(a.ID, sgNow); err != nil {
		t.Fatal(err)
	}
	b, _ := st.AddSuggestion(sg(sgEli, "two"), sgNow)
	if _, err := st.AcceptSuggestion(b.ID, Draft{}, sgNow); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddSuggestion(sg(sgEli, "three"), sgNow); err != nil {
		t.Fatal(err)
	}
	// The dropped and the accepted one are history: kept, not replaced.
	var got []string
	for _, s := range st.Suggestions {
		got = append(got, fmt.Sprintf("%d:%s:%s", s.ID, s.Text, s.Status))
	}
	if want := "1:one:dropped 2:two:accepted 3:three:waiting"; strings.Join(got, " ") != want {
		t.Fatalf("suggestions = %v, want %s", got, want)
	}
}

func TestSuggestionLimits(t *testing.T) {
	long := func(n int) string { return strings.Repeat("ă", n) } // 2 bytes a character: runes count, not bytes
	for _, c := range []struct {
		name string
		s    Suggestion
		want string // "" is fine, else a part of the error
	}{
		{"text of 1500 characters", Suggestion{ChatJID: sgEli, Text: long(1500)}, ""},
		{"text of 1501 characters", Suggestion{ChatJID: sgEli, Text: long(1501)}, "1501 characters, at most 1500"},
		{"text of one character", Suggestion{ChatJID: sgEli, Text: "x"}, ""},
		{"empty text", Suggestion{ChatJID: sgEli, Text: ""}, "text is empty"},
		{"blank text", Suggestion{ChatJID: sgEli, Text: " \n\t "}, "text is empty"},
		{"1500 characters and padding", Suggestion{ChatJID: sgEli, Text: " " + long(1500) + "\n"}, ""},
		{"reason of 200 characters", Suggestion{ChatJID: sgEli, Text: "x", Why: long(200)}, ""},
		{"reason of 201 characters", Suggestion{ChatJID: sgEli, Text: "x", Why: long(201)}, "reason is 201 characters, at most 200"},
		{"no chat", Suggestion{Text: "x"}, "needs a chat"},
	} {
		st := &State{NextID: 1}
		_, err := st.AddSuggestion(c.s, sgNow)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: error %v, want one with %q", c.name, err, c.want)
		}
		if c.want != "" && (len(st.Suggestions) != 0 || st.NextSuggestionID != 0) {
			t.Errorf("%s: a refused suggestion changed the state: %+v", c.name, st)
		}
		if c.want == "" && len(st.Suggestions) != 1 {
			t.Errorf("%s: %d stored", c.name, len(st.Suggestions))
		}
	}
}

func TestWaitingSuggestionCap(t *testing.T) {
	st := &State{NextID: 1}
	for i := 0; i < MaxWaitingSuggestions; i++ {
		if _, err := st.AddSuggestion(sg(fmt.Sprintf("40731%06d@s.whatsapp.net", i), "hi"), sgNow); err != nil {
			t.Fatalf("suggestion %d: %v", i+1, err)
		}
	}
	if MaxWaitingSuggestions != 30 {
		t.Fatalf("the cap is %d, the brief says 30", MaxWaitingSuggestions)
	}
	// A chat of its own: none of the 30 above (a chat that has one replaces it).
	const extra = "49170000001@s.whatsapp.net"
	_, err := st.AddSuggestion(sg(extra, "one too many"), sgNow)
	if err == nil || !strings.Contains(err.Error(), "30 suggestions already wait") {
		t.Fatalf("31st suggestion: %v", err)
	}
	if len(st.Suggestions) != 30 || st.NextSuggestionID != 31 {
		t.Fatalf("a refused suggestion changed the state: %d, next %d", len(st.Suggestions), st.NextSuggestionID)
	}
	// Replacing the waiting one of a chat does not add to the count.
	if _, err := st.AddSuggestion(sg("40731000000@s.whatsapp.net", "better"), sgNow); err != nil {
		t.Fatalf("replacing at the cap: %v", err)
	}
	if len(st.Suggestions) != 30 {
		t.Fatalf("%d after a replacement", len(st.Suggestions))
	}
	// Accepted and dropped ones do not count.
	if err := st.DropSuggestion(st.Suggestions[0].ID, sgNow); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddSuggestion(sg(extra, "now there is room"), sgNow); err != nil {
		t.Fatalf("after a drop: %v", err)
	}
	if n := len(st.ListSuggestions(false)); n != 30 {
		t.Fatalf("%d waiting", n)
	}
}

func TestFindAndListSuggestions(t *testing.T) {
	st := &State{NextID: 1}
	a, _ := st.AddSuggestion(sg(sgEli, "a"), sgNow)
	b, _ := st.AddSuggestion(sg(sgRadu, "b"), sgNow)
	c, _ := st.AddSuggestion(sg(sgMaria, "c"), sgNow)
	st.DropSuggestion(b.ID, sgNow)
	if _, err := st.AcceptSuggestion(c.ID, Draft{}, sgNow); err != nil {
		t.Fatal(err)
	}
	ids := func(ss []Suggestion) string {
		var out []string
		for _, s := range ss {
			out = append(out, fmt.Sprint(s.ID))
		}
		return strings.Join(out, ",")
	}
	if got := ids(st.ListSuggestions(false)); got != "1" {
		t.Errorf("waiting = %s", got)
	}
	if got := ids(st.ListSuggestions(true)); got != "1,2,3" {
		t.Errorf("all = %s", got)
	}
	if f, err := st.FindSuggestion(a.ID); err != nil || f.Text != "a" {
		t.Errorf("find #1 = %+v, %v", f, err)
	}
	if _, err := st.FindSuggestion(99); err == nil || !strings.Contains(err.Error(), "no suggestion #99") {
		t.Errorf("find #99: %v", err)
	}
	if _, ok := st.WaitingSuggestion(sgRadu); ok {
		t.Error("a dropped suggestion still waits")
	}
	if _, ok := st.WaitingSuggestion(sgMaria); ok {
		t.Error("an accepted suggestion still waits")
	}
	if _, ok := st.WaitingSuggestion("nobody@s.whatsapp.net"); ok {
		t.Error("a suggestion for nobody")
	}
}

func TestAcceptSuggestion(t *testing.T) {
	st := &State{NextID: 1}
	st.Add(Draft{ChatJID: sgRadu, Text: "old"}, sgNow) // draft #1, for another chat
	s, _ := st.AddSuggestion(Suggestion{ChatJID: sgEli, Chat: "Eli", Text: "Da, vin.", Why: "ea a întrebat"}, sgNow)
	later := sgNow.Add(time.Hour)

	// The caller says who the chat is; the text and the JID are the suggestion's.
	d, err := st.AcceptSuggestion(s.ID, Draft{ChatJID: "other", Text: "other text", Chat: "Eli", Phone: "+40731000003", ReplyTo: "Eli: vii?", Status: StatusSent}, later)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != 2 || d.ChatJID != sgEli || d.Text != "Da, vin." || d.Status != StatusDraft || d.Chat != "Eli" || d.Phone != "+40731000003" || d.ReplyTo != "Eli: vii?" ||
		!d.Created.Equal(later) || !d.Updated.Equal(later) || d.Opened != nil || d.Sent != nil || d.Campaign != "" {
		t.Fatalf("draft = %+v", d)
	}
	if st.NextID != 3 || len(st.Drafts) != 2 || st.Drafts[1].Text != "Da, vin." {
		t.Fatalf("drafts = %+v, next %d", st.Drafts, st.NextID)
	}
	got, _ := st.FindSuggestion(s.ID)
	if got.Status != SuggestionAccepted || got.Draft != 2 || got.Decided == nil || !got.Decided.Equal(later) {
		t.Fatalf("suggestion after accept = %+v", got)
	}
	if got.Text != "Da, vin." {
		t.Errorf("accepting changed the suggestion's text to %q", got.Text)
	}
	if _, ok := st.WaitingSuggestion(sgEli); ok {
		t.Error("an accepted suggestion still waits")
	}

	// Once only.
	n := len(st.Drafts)
	if _, err := st.AcceptSuggestion(s.ID, Draft{}, later); err == nil || !strings.Contains(err.Error(), "suggestion #1 is accepted") {
		t.Errorf("accepting twice: %v", err)
	}
	if err := st.DropSuggestion(s.ID, later); err == nil || !strings.Contains(err.Error(), "is accepted") {
		t.Errorf("dropping an accepted one: %v", err)
	}
	if len(st.Drafts) != n {
		t.Errorf("a refused accept made %d draft(s)", len(st.Drafts)-n)
	}
	if _, err := st.AcceptSuggestion(42, Draft{}, later); err == nil || !strings.Contains(err.Error(), "no suggestion #42") {
		t.Errorf("accepting a missing one: %v", err)
	}
}

func TestAcceptRefusesAChatWithAnOpenDraft(t *testing.T) {
	for _, c := range []struct {
		status Status
		refuse bool
	}{
		{StatusDraft, true}, {StatusOpened, true},
		{StatusSent, false}, {StatusReplied, false}, {StatusDropped, false},
	} {
		st := &State{NextID: 1}
		other := st.Add(Draft{ChatJID: sgRadu, Text: "for Radu"}, sgNow) // another chat's draft never matters
		old := st.Add(Draft{ChatJID: sgEli, Chat: "Eli", Text: "old"}, sgNow)
		st.Drafts[1].Status = c.status
		s, _ := st.AddSuggestion(Suggestion{ChatJID: sgEli, Chat: "Eli", Text: "new"}, sgNow)
		before := len(st.Drafts)
		d, err := st.AcceptSuggestion(s.ID, Draft{}, sgNow)
		if c.refuse {
			want := fmt.Sprintf("Eli already has an open draft (#%d)", old.ID)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("draft %s: error %v, want %q", c.status, err, want)
			}
			if got, _ := st.FindSuggestion(s.ID); got.Status != SuggestionWaiting || got.Draft != 0 || got.Decided != nil {
				t.Errorf("draft %s: a refused accept changed the suggestion: %+v", c.status, got)
			}
			if len(st.Drafts) != before || st.NextID != 3 {
				t.Errorf("draft %s: a refused accept changed the drafts: %d, next %d", c.status, len(st.Drafts), st.NextID)
			}
			continue
		}
		if err != nil || d.Text != "new" || d.ID == other.ID || d.ID == old.ID {
			t.Errorf("draft %s: accept = %+v, %v", c.status, d, err)
		}
	}
}

func TestDropSuggestion(t *testing.T) {
	st := &State{NextID: 1}
	s, _ := st.AddSuggestion(sg(sgEli, "x"), sgNow)
	later := sgNow.Add(time.Minute)
	if err := st.DropSuggestion(s.ID, later); err != nil {
		t.Fatal(err)
	}
	got, _ := st.FindSuggestion(s.ID)
	if got.Status != SuggestionDropped || got.Decided == nil || !got.Decided.Equal(later) || got.Draft != 0 {
		t.Fatalf("dropped = %+v", got)
	}
	if err := st.DropSuggestion(s.ID, later); err == nil || !strings.Contains(err.Error(), "is dropped") {
		t.Errorf("dropping twice: %v", err)
	}
	if _, err := st.AcceptSuggestion(s.ID, Draft{}, later); err == nil || !strings.Contains(err.Error(), "is dropped") {
		t.Errorf("accepting a dropped one: %v", err)
	}
	if len(st.Drafts) != 0 {
		t.Errorf("dropping or refusing made a draft: %+v", st.Drafts)
	}
	if err := st.DropSuggestion(5, later); err == nil || !strings.Contains(err.Error(), "no suggestion #5") {
		t.Errorf("dropping a missing one: %v", err)
	}
}

func TestOpenDraftFor(t *testing.T) {
	st := &State{NextID: 1}
	st.Add(Draft{ChatJID: sgEli, Text: "a"}, sgNow)
	st.Add(Draft{ChatJID: sgEli, Text: "b"}, sgNow)
	st.Drafts[0].Status = StatusOpened
	st.Drafts[1].Status = StatusSent // the newest is sent, an older one is still open
	if d, ok := st.OpenDraftFor(sgEli); !ok || d.ID != 1 {
		t.Errorf("open draft for Eli = %+v, %v", d, ok)
	}
	if _, ok := st.OpenDraftFor(sgRadu); ok {
		t.Error("an open draft for a chat with none")
	}
}
