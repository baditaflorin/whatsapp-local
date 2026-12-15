package main

// wa promises: your messages that promise something ("îți trimit mâine",
// "I'll send it tonight") and whether you wrote in that chat after them.

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["promises"] = command{
		usage: `  wa promises [--since D] [--chat CHAT] [--all] [--limit N]
                                  your messages that promise something ("îți
                                  trimit", "revin cu", "I'll send"...) still
                                  OPEN: you have not written in that chat
                                  since; --all adds those FOLLOWED UP, with
                                  what you sent (default: the last 60 days)
`,
		run: runPromises,
	}
}

func runPromises(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, since, until time.Time) error {
	if len(pos) != 0 {
		return fmt.Errorf("%w: wa promises [--since D] [--chat CHAT] [--all] [--limit N]", errUsage)
	}
	now := time.Now()
	if o.since == "" {
		since = now.AddDate(0, 0, -60)
	}
	f := store.PromiseFilter{Since: since}
	if o.chat != "" {
		c, err := s.FindChat(ctx, o.chat, "")
		if err != nil {
			return err
		}
		f.ChatJID = c.JID
	}
	ps, err := s.Promises(ctx, f)
	if err != nil {
		return err
	}
	shown := []store.Promise{}
	open := 0
	for _, p := range ps {
		if p.State == store.PromiseOpen {
			open++
		}
		if o.all || p.State == store.PromiseOpen {
			shown = append(shown, p)
		}
	}
	total := len(shown)
	if n := or(o.limit, 50); len(shown) > n {
		shown = shown[:n]
	}
	if o.json {
		return writeJSON(w, shown)
	}
	fmt.Fprintln(w, promisesHead(len(ps), open, total, len(shown), since, o.all))
	return table(w, []string{"WHEN", "STATE", "CHAT", "YOUR MESSAGE"}, len(shown), func(i int) []string {
		p := shown[i]
		return []string{datetime(p.Time), promiseState(p), firstNonEmpty(p.Chat, p.ChatJID), oneLine(messageText(p.Message), 80)}
	})
}

// promisesHead is the line above the table: how many promises, how many
// open, and what the table leaves out.
func promisesHead(found, open, total, shown int, since time.Time, all bool) string {
	noun := "promises"
	if found == 1 {
		noun = "promise"
	}
	h := fmt.Sprintf("%d %s since %s: %d open, %d followed up", found, noun, date(&since), open, found-open)
	if !all && found > open {
		h += " (--all shows them)"
	}
	if shown < total {
		h += fmt.Sprintf("; newest %d shown", shown)
	}
	return h
}

// promiseState is the STATE column: OPEN, with how many messages the others
// wrote since, or FOLLOWED UP with what you sent.
func promiseState(p store.Promise) string {
	if p.State == store.PromiseOpen {
		if p.After.Theirs > 0 {
			return fmt.Sprintf("OPEN, %d from them since", p.After.Theirs)
		}
		return "OPEN"
	}
	return "FOLLOWED UP: " + strings.Join(p.After.Kinds, ", ")
}
