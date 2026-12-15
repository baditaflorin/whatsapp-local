package drafts

// Suggested replies. A suggestion is text a Claude session proposed for a
// chat when the person asked for suggested replies. It is not a draft: it
// is in its own list, with its own numbers, and is never counted, listed or
// opened as one. Only the person turns a suggestion into a draft (accept),
// and then it is an ordinary draft that waits to be opened and sent by them.

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// SuggestionStatus is where a suggestion stands.
type SuggestionStatus string

const (
	SuggestionWaiting  SuggestionStatus = "waiting"  // proposed, the person has not decided
	SuggestionAccepted SuggestionStatus = "accepted" // became a draft
	SuggestionDropped  SuggestionStatus = "dropped"  // the person did not want it
)

// The limits of a suggestion.
const (
	MaxSuggestionText     = 1500 // characters of the proposed text
	MaxSuggestionWhy      = 200  // characters of the short reason
	MaxWaitingSuggestions = 30   // suggestions that wait at once
)

// Suggestion is a reply proposed for a chat, waiting for the person.
type Suggestion struct {
	ID      int              `json:"id"`
	ChatJID string           `json:"chat_jid"`
	Chat    string           `json:"chat,omitempty"` // the chat's name when it was proposed
	Phone   string           `json:"phone,omitempty"`
	Group   bool             `json:"group,omitempty"`
	Text    string           `json:"text"`
	Why     string           `json:"why,omitempty"` // a short reason, for the person to read
	Status  SuggestionStatus `json:"status"`
	Created time.Time        `json:"created"`
	Decided *time.Time       `json:"decided,omitempty"` // when it was accepted or dropped
	Draft   int              `json:"draft,omitempty"`   // the draft an accepted suggestion became
}

// Waiting is whether the person has not decided on it yet.
func (s Suggestion) Waiting() bool { return s.Status == SuggestionWaiting }

// AddSuggestion stores a new suggestion for a chat and returns it with its
// number. A chat has at most one waiting suggestion: a new one replaces it.
// It is an error when the text is empty or longer than MaxSuggestionText,
// the reason is longer than MaxSuggestionWhy, or MaxWaitingSuggestions
// others already wait; then nothing changes.
func (st *State) AddSuggestion(s Suggestion, now time.Time) (Suggestion, error) {
	s.Text, s.Why = strings.TrimSpace(s.Text), strings.TrimSpace(s.Why)
	switch n := utf8.RuneCountInString(s.Text); {
	case s.ChatJID == "":
		return Suggestion{}, fmt.Errorf("a suggestion needs a chat")
	case n == 0:
		return Suggestion{}, fmt.Errorf("the suggested text is empty")
	case n > MaxSuggestionText:
		return Suggestion{}, fmt.Errorf("the suggested text is %d characters, at most %d", n, MaxSuggestionText)
	}
	if n := utf8.RuneCountInString(s.Why); n > MaxSuggestionWhy {
		return Suggestion{}, fmt.Errorf("the reason is %d characters, at most %d", n, MaxSuggestionWhy)
	}
	waiting, replace := 0, -1
	for i, x := range st.Suggestions {
		switch {
		case !x.Waiting():
		case x.ChatJID == s.ChatJID:
			replace = i
		default:
			waiting++
		}
	}
	if waiting >= MaxWaitingSuggestions {
		return Suggestion{}, fmt.Errorf("%d suggestions already wait: accept or drop some first (wa suggest ls)", waiting)
	}
	if replace >= 0 {
		st.Suggestions = append(st.Suggestions[:replace], st.Suggestions[replace+1:]...)
	}
	if st.NextSuggestionID < 1 {
		st.NextSuggestionID = 1
	}
	s.ID = st.NextSuggestionID
	st.NextSuggestionID++
	s.Status, s.Created, s.Decided, s.Draft = SuggestionWaiting, now, nil, 0
	st.Suggestions = append(st.Suggestions, s)
	return s, nil
}

// FindSuggestion is the suggestion with this number.
func (st *State) FindSuggestion(id int) (*Suggestion, error) {
	for i := range st.Suggestions {
		if st.Suggestions[i].ID == id {
			return &st.Suggestions[i], nil
		}
	}
	return nil, fmt.Errorf("no suggestion #%d (wa suggest ls --all)", id)
}

// WaitingSuggestion is the suggestion that waits for a chat, if any.
func (st *State) WaitingSuggestion(chatJID string) (Suggestion, bool) {
	for _, s := range st.Suggestions {
		if s.Waiting() && s.ChatJID == chatJID {
			return s, true
		}
	}
	return Suggestion{}, false
}

// ListSuggestions is the suggestions that wait, or all of them, oldest first.
func (st *State) ListSuggestions(all bool) []Suggestion {
	var out []Suggestion
	for _, s := range st.Suggestions {
		if all || s.Waiting() {
			out = append(out, s)
		}
	}
	return out
}

// OpenDraftFor is a draft of the chat that still waits to be sent.
func (st *State) OpenDraftFor(chatJID string) (Draft, bool) {
	for _, d := range st.Drafts {
		if d.ChatJID == chatJID && d.Open() {
			return d, true
		}
	}
	return Draft{}, false
}

// AcceptSuggestion turns a waiting suggestion into an ordinary draft and
// marks it accepted. base holds what the caller knows about the chat (its
// name, number, whether it is a group, what the draft answers); the text and
// the chat's JID are the suggestion's own. It refuses a suggestion that is
// not waiting, and a chat that already has an open draft: the person decides
// which one stays.
func (st *State) AcceptSuggestion(id int, base Draft, now time.Time) (Draft, error) {
	s, err := st.FindSuggestion(id)
	if err != nil {
		return Draft{}, err
	}
	if !s.Waiting() {
		return Draft{}, fmt.Errorf("suggestion #%d is %s: only a waiting one can be accepted", id, s.Status)
	}
	if open, ok := st.OpenDraftFor(s.ChatJID); ok {
		return Draft{}, fmt.Errorf("%s already has an open draft (#%d): edit or drop it first (wa draft show %d)", firstOf(s.Chat, s.ChatJID), open.ID, open.ID)
	}
	base.ChatJID, base.Text = s.ChatJID, s.Text
	d := st.Add(base, now)
	s.Status, s.Decided, s.Draft = SuggestionAccepted, &now, d.ID
	return d, nil
}

// DropSuggestion marks a waiting suggestion dropped.
func (st *State) DropSuggestion(id int, now time.Time) error {
	s, err := st.FindSuggestion(id)
	if err != nil {
		return err
	}
	if !s.Waiting() {
		return fmt.Errorf("suggestion #%d is %s: only a waiting one can be dropped", id, s.Status)
	}
	s.Status, s.Decided = SuggestionDropped, &now
	return nil
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
