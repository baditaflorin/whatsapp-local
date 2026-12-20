// Package drafts keeps wa's own state on this Mac: reply drafts, text
// templates and conversations marked done. It never touches WhatsApp: a
// draft reaches a chat only when `wa draft open` types it in and you press
// Send.
package drafts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Status is where a draft is on its way to the chat.
type Status string

const (
	StatusDraft   Status = "draft"   // written, not opened in WhatsApp yet
	StatusOpened  Status = "opened"  // typed into WhatsApp, not seen sent yet
	StatusSent    Status = "sent"    // the same text is in the chat, from you
	StatusReplied Status = "replied" // you wrote something else there after opening it
	StatusDropped Status = "dropped"
)

// Draft is a message you mean to send.
type Draft struct {
	ID       int        `json:"id"`
	ChatJID  string     `json:"chat_jid"`
	Chat     string     `json:"chat"` // the chat's name when the draft was made
	Phone    string     `json:"phone,omitempty"`
	Group    bool       `json:"group,omitempty"`
	Text     string     `json:"text"`
	ReplyTo  string     `json:"reply_to,omitempty"` // the message it answers, for you to read
	Template string     `json:"template,omitempty"`
	Campaign string     `json:"campaign,omitempty"` // the outreach round it belongs to
	Status   Status     `json:"status"`
	Created  time.Time  `json:"created"`
	Updated  time.Time  `json:"updated"`
	Opened   *time.Time `json:"opened,omitempty"`
	Sent     *time.Time `json:"sent,omitempty"`
}

// Open is whether the draft still waits to be sent.
func (d Draft) Open() bool { return d.Status == StatusDraft || d.Status == StatusOpened }

// Done marks a conversation as handled without a reply, or snoozed.
type Done struct {
	At    time.Time  `json:"at"`
	Until *time.Time `json:"until,omitempty"`
}

// Campaign is a round of outreach: one draft each for a list of people,
// made from one text with {first} and {name} filled in per person.
type Campaign struct {
	Name     string    `json:"name"`
	Text     string    `json:"text"`               // the text of the last add, before filling in
	Template string    `json:"template,omitempty"` // the template it came from, if any
	Created  time.Time `json:"created"`
	People   []string  `json:"people"` // canonical JIDs, in the order they were added
}

// Has says whether a JID is in the campaign already.
func (c Campaign) Has(jid string) bool {
	for _, p := range c.People {
		if p == jid {
			return true
		}
	}
	return false
}

// State is everything in the state file.
type State struct {
	NextID    int                 `json:"next_id"`
	Drafts    []Draft             `json:"drafts"`
	Templates map[string]string   `json:"templates,omitempty"`
	Done      map[string]Done     `json:"done,omitempty"`      // by chat JID
	Campaigns map[string]Campaign `json:"campaigns,omitempty"` // by name
	// Suggested replies: their own list and numbers, never drafts.
	NextSuggestionID int          `json:"next_suggestion_id,omitempty"`
	Suggestions      []Suggestion `json:"suggestions,omitempty"`
	// Pace is when wa opened a chat with someone who never wrote to you (pace.go).
	Pace []Opening `json:"pace,omitempty"`
}

// DefaultPath is wa's state file. WA_STATE_FILE overrides it. It holds text
// you wrote to people, so it stays on this Mac, readable by you only. (It
// lives here, not in internal/paths, because wa-snapshot builds from that
// package and must stay byte-identical to keep its Full Disk Access grant.)
func DefaultPath() string {
	if f := os.Getenv("WA_STATE_FILE"); f != "" {
		return f
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, "Library", "Application Support", "whatsapp-local", "state.json")
}

// Load reads the state file; a missing file is an empty state.
func Load(path string) (*State, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &State{NextID: 1}, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if st.NextID < 1 {
		st.NextID = 1
	}
	for _, d := range st.Drafts {
		if d.ID >= st.NextID {
			st.NextID = d.ID + 1
		}
	}
	for _, s := range st.Suggestions {
		if s.ID >= st.NextSuggestionID {
			st.NextSuggestionID = s.ID + 1
		}
	}
	return &st, nil
}

// Update locks the state file, lets fn change the state and writes it back
// in one rename, so two wa processes never lose each other's changes and a
// crash never leaves half a file. When fn fails nothing is written.
func Update(path string, fn func(*State) error) (*State, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	st, err := Load(path)
	if err != nil {
		return nil, err
	}
	if err := fn(st); err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".state-*.json") // mode 0600
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	return st, os.Rename(tmp.Name(), path)
}

// Add stores a new draft and returns it with its number.
func (st *State) Add(d Draft, now time.Time) Draft {
	d.ID = st.NextID
	st.NextID++
	d.Status = StatusDraft
	d.Created, d.Updated = now, now
	st.Drafts = append(st.Drafts, d)
	return d
}

// Find is the draft with this number.
func (st *State) Find(id int) (*Draft, error) {
	for i := range st.Drafts {
		if st.Drafts[i].ID == id {
			return &st.Drafts[i], nil
		}
	}
	return nil, fmt.Errorf("no draft #%d (wa draft ls --all)", id)
}

// Next is the oldest draft not opened yet.
func (st *State) Next() (*Draft, bool) {
	for i := range st.Drafts {
		if st.Drafts[i].Status == StatusDraft {
			return &st.Drafts[i], true
		}
	}
	return nil, false
}

// NextIn is the oldest draft of a campaign not opened yet.
func (st *State) NextIn(campaign string) (*Draft, bool) {
	for i := range st.Drafts {
		if d := &st.Drafts[i]; d.Campaign == campaign && d.Status == StatusDraft {
			return d, true
		}
	}
	return nil, false
}

// CampaignOpens is when campaign drafts were opened after since, oldest
// first. A draft opened again counts once, at its last opening.
func (st *State) CampaignOpens(since time.Time) []time.Time {
	var out []time.Time
	for _, d := range st.Drafts {
		if d.Campaign != "" && d.Opened != nil && d.Opened.After(since) {
			out = append(out, *d.Opened)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

// Latest is the newest draft for a chat that is not dropped.
func (st *State) Latest(chatJID string) (Draft, bool) {
	for i := len(st.Drafts) - 1; i >= 0; i-- {
		if d := st.Drafts[i]; d.ChatJID == chatJID && d.Status != StatusDropped {
			return d, true
		}
	}
	return Draft{}, false
}

// List is the drafts still waiting to be sent, or all of them.
func (st *State) List(all bool) []Draft {
	var out []Draft
	for _, d := range st.Drafts {
		if all || d.Open() {
			out = append(out, d)
		}
	}
	return out
}

// Hidden says whether a conversation marked done stays out of the inbox:
// until its snooze ends, or, without a snooze, until a message newer than
// the mark arrives.
func (st *State) Hidden(chatJID string, last *time.Time, now time.Time) bool {
	d, ok := st.Done[chatJID]
	switch {
	case !ok:
		return false
	case d.Until != nil:
		return now.Before(*d.Until)
	}
	return last == nil || !last.After(d.At)
}

// TemplateNames lists the templates alphabetically.
func (st *State) TemplateNames() []string {
	var out []string
	for n := range st.Templates {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Fill puts a person's name into a template: {name} is the whole name and
// {first} its first word. ok is false when the template needs a name and
// there is none, so nobody gets "Hi !".
func Fill(tmpl, name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" && (strings.Contains(tmpl, "{name}") || strings.Contains(tmpl, "{first}")) {
		return "", false
	}
	first := name
	if f := strings.Fields(name); len(f) > 0 {
		first = f[0]
	}
	return strings.NewReplacer("{name}", name, "{first}", first).Replace(tmpl), true
}

// SameText says whether a message in the chat is the draft as typed.
// WhatsApp trims a message, so ends do not count, and a run of spaces counts
// as one.
func SameText(a, b string) bool {
	norm := func(s string) string {
		lines := strings.Split(strings.TrimSpace(s), "\n")
		for i, l := range lines {
			lines[i] = strings.Join(strings.Fields(l), " ")
		}
		return strings.Join(lines, "\n")
	}
	return norm(a) == norm(b)
}
