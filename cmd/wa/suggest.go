package main

// wa suggest: suggested replies, on request only. When the person asks a
// Claude session for a suggested reply, the session reads the thread through
// the MCP tools and files its suggestion here (suggest_add). wa itself never
// calls a model and opens no network connection. A suggestion is not a
// draft: it has its own list and numbers and is never counted, listed or
// opened as one. The person accepts it (wa suggest accept: it becomes an
// ordinary draft, made as wa draft add makes it) or drops it. Everything
// here changes only the state file: it never opens WhatsApp and never marks
// anything opened or sent.

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["suggest"] = command{
		usage: "  wa suggest add CHAT --text T [--why W]\n" +
			"                                  file a suggested reply, only when you asked for\n" +
			"                                  one; not a draft, nothing is sent\n" +
			"  wa suggest ls [--all]           suggestions that wait (--all: every one)\n" +
			"  wa suggest show ID\n" +
			"  wa suggest accept ID            you accept: it becomes an ordinary draft\n" +
			"  wa suggest drop ID              you drop it\n",
		run: runSuggest,
	}
}

const suggestUsage = "wa suggest add CHAT --text T [--why W] | ls [--all] | show ID | accept ID | drop ID"

func runSuggest(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, since, until time.Time) error {
	statePath := drafts.DefaultPath()
	now := time.Now()
	if len(pos) == 0 {
		return fmt.Errorf("%w: %s", errUsage, suggestUsage)
	}
	verb, args := pos[0], pos[1:]
	switch verb {
	case "add":
		if len(args) != 1 || o.text == "" {
			return fmt.Errorf("%w: wa suggest add CHAT --text T|- [--why W]", errUsage)
		}
		return suggestAdd(ctx, w, s, statePath, args[0], now, o)
	case "ls", "list":
		if len(args) != 0 {
			return fmt.Errorf("%w: wa suggest ls [--all] [--json]", errUsage)
		}
		return suggestLs(w, statePath, o)
	case "show":
		id, err := suggestID(args)
		if err != nil {
			return err
		}
		return suggestShow(w, statePath, id, o)
	case "accept":
		id, err := suggestID(args)
		if err != nil {
			return err
		}
		return suggestAccept(ctx, w, s, statePath, id, now, o)
	case "drop":
		id, err := suggestID(args)
		if err != nil {
			return err
		}
		if _, err := drafts.Update(statePath, func(st *drafts.State) error { return st.DropSuggestion(id, now) }); err != nil {
			return err
		}
		fmt.Fprintf(w, "suggestion #%d dropped\n", id)
		return nil
	}
	return fmt.Errorf("%w: %s, not %q", errUsage, suggestUsage, verb)
}

func suggestID(args []string) (int, error) {
	if len(args) != 1 {
		return 0, fmt.Errorf("%w: give one suggestion number", errUsage)
	}
	id, err := strconv.Atoi(strings.TrimPrefix(args[0], "#"))
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%w: %q is not a suggestion number", errUsage, args[0])
	}
	return id, nil
}

// suggestWho is who a suggestion is for, on one line: the name and, when it
// differs, the number.
func suggestWho(s drafts.Suggestion) string {
	who := firstNonEmpty(s.Chat, s.Phone, s.ChatJID)
	if s.Phone != "" && s.Phone != who {
		who += " " + s.Phone
	}
	return who
}

func suggestAdd(ctx context.Context, w io.Writer, s *store.Store, statePath, chat string, now time.Time, o opts) error {
	text, err := readText(o.text)
	if err != nil {
		return err
	}
	t, err := resolveTarget(ctx, s, chat)
	if err != nil {
		return err
	}
	var made drafts.Suggestion
	replaced := 0
	if _, err := drafts.Update(statePath, func(st *drafts.State) error {
		if old, ok := st.WaitingSuggestion(t.JID); ok {
			replaced = old.ID
		}
		var err error
		made, err = st.AddSuggestion(drafts.Suggestion{ChatJID: t.JID, Chat: firstNonEmpty(t.Name, t.Phone, t.JID), Phone: t.Phone,
			Group: t.Kind == store.KindGroup, Text: text, Why: o.why}, now)
		return err
	}); err != nil {
		return err
	}
	if o.json {
		return writeJSON(w, struct {
			Suggestion drafts.Suggestion `json:"suggestion"`
			Replaced   int               `json:"replaced,omitempty"`
		}{made, replaced})
	}
	fmt.Fprintf(w, "suggestion #%d for %s: %s\n", made.ID, suggestWho(made), oneLine(made.Text, 70))
	if replaced > 0 {
		fmt.Fprintf(w, "it replaces suggestion #%d, which was still waiting for this chat\n", replaced)
	}
	fmt.Fprintf(w, "no draft is made and nothing is sent: wa suggest accept %d makes it a draft, wa suggest drop %d drops it\n", made.ID, made.ID)
	return nil
}

func suggestLs(w io.Writer, statePath string, o opts) error {
	st, err := drafts.Load(statePath)
	if err != nil {
		return err
	}
	ss := st.ListSuggestions(o.all)
	if o.json {
		if ss == nil {
			ss = []drafts.Suggestion{}
		}
		return writeJSON(w, ss)
	}
	if len(ss) == 0 {
		fmt.Fprintln(w, "no suggestions waiting (wa suggest ls --all shows accepted and dropped ones)")
		return nil
	}
	return table(w, []string{"ID", "STATUS", "MADE", "CHAT", "PHONE", "TEXT"}, len(ss), func(i int) []string {
		x := ss[i]
		return []string{"#" + strconv.Itoa(x.ID), string(x.Status), x.Created.Local().Format("2006-01-02 15:04"), x.Chat, x.Phone, oneLine(x.Text, 60)}
	})
}

func suggestShow(w io.Writer, statePath string, id int, o opts) error {
	st, err := drafts.Load(statePath)
	if err != nil {
		return err
	}
	x, err := st.FindSuggestion(id)
	if err != nil {
		return err
	}
	if o.json {
		return writeJSON(w, x)
	}
	fmt.Fprintf(w, "suggestion #%d, %s, for %s\n", x.ID, x.Status, suggestWho(*x))
	if x.Why != "" {
		fmt.Fprintf(w, "why: %s\n", x.Why)
	}
	if x.Draft > 0 {
		fmt.Fprintf(w, "became draft #%d\n", x.Draft)
	}
	fmt.Fprintf(w, "---\n%s\n---\n", x.Text)
	return nil
}

// suggestAccept turns a waiting suggestion into an ordinary draft: made by
// newDraft, as wa draft add makes it, and stored in the same write that marks
// the suggestion accepted. The draft is not opened and not sent.
func suggestAccept(ctx context.Context, w io.Writer, s *store.Store, statePath string, id int, now time.Time, o opts) error {
	st, err := drafts.Load(statePath)
	if err != nil {
		return err
	}
	x, err := st.FindSuggestion(id)
	if err != nil {
		return err
	}
	kind := store.KindPerson
	if x.Group {
		kind = store.KindGroup
	}
	// What wa draft add makes for this chat, to be given the suggestion's text.
	base := newDraft(ctx, s, target{JID: x.ChatJID, Name: x.Chat, Phone: x.Phone, Kind: kind}, x.Text, "", true)
	var made drafts.Draft
	var accepted drafts.Suggestion
	if _, err := drafts.Update(statePath, func(st *drafts.State) error {
		var err error
		if made, err = st.AcceptSuggestion(id, base, now); err != nil {
			return err
		}
		f, _ := st.FindSuggestion(id)
		accepted = *f
		return nil
	}); err != nil {
		return err
	}
	if o.json {
		return writeJSON(w, struct {
			Suggestion drafts.Suggestion `json:"suggestion"`
			Draft      drafts.Draft      `json:"draft"`
		}{accepted, made})
	}
	fmt.Fprintf(w, "suggestion #%d accepted: draft #%d for %s: %s\n", id, made.ID, suggestWho(accepted), oneLine(made.Text, 70))
	fmt.Fprintf(w, "nothing is sent: `wa draft open %d` types it into WhatsApp, you press Send\n", made.ID)
	return nil
}

// todaySuggestion is what a row of wa today shows of the suggestion waiting
// for its chat.
type todaySuggestion struct {
	ID   int    `json:"id"`
	Text string `json:"text"`
	Why  string `json:"why,omitempty"`
}

// attachSuggestion puts the suggestion that waits for a row's chat on the
// row. It only decorates a row that is on the list for another reason: a
// suggestion never makes a row of its own.
func attachSuggestion(r *todayRow, st *drafts.State) {
	if x, ok := st.WaitingSuggestion(r.JID); ok {
		r.Suggestion = &todaySuggestion{ID: x.ID, Text: x.Text, Why: x.Why}
	}
}
