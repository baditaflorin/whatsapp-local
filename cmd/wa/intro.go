package main

// wa intro: who could introduce you to someone. It only reads the snapshot.

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["intro"] = command{usage: introUsage, run: runIntro}
}

const introUsage = "  wa intro   PERSON [--limit N]   who can introduce you: people in groups with\n" +
	"                                  PERSON, by shared groups and how much you talk\n"

func runIntro(ctx context.Context, w io.Writer, s *store.Store, _ string, pos []string, o opts, _, _ time.Time) error {
	if len(pos) != 1 {
		return fmt.Errorf("%w: wa intro PERSON [--limit N]", errUsage)
	}
	t, err := personArg(ctx, s, pos[0], "intro")
	if err != nil {
		return err
	}
	cs, err := s.Intro(ctx, t.JID, time.Now())
	if err != nil {
		return err
	}
	total := len(cs)
	if n := or(o.limit, 20); len(cs) > n {
		cs = cs[:n]
	}
	if o.json {
		return writeJSON(w, map[string]any{"person": t, "total": total, "connectors": cs})
	}
	who := firstNonEmpty(t.Name, t.Phone, t.JID)
	if t.Name != "" && t.Phone != "" {
		who += " (" + t.Phone + ")"
	}
	if total == 0 {
		fmt.Fprintf(w, "nobody can introduce you to %s here: they share no group with anyone in your groups but you\n", who)
		return nil
	}
	head := fmt.Sprintf("%s share a group with %s and could introduce you", people(total), who)
	if len(cs) < total {
		head += fmt.Sprintf("; best %d shown", len(cs))
	}
	fmt.Fprintln(w, head)
	fmt.Fprintln(w, "ranked by (groups with them + those groups the person wrote in, 365 days) × (1 + log2(1 + your direct messages, 365 days))")
	return table(w, []string{"NAME", "PHONE", "GROUPS WITH THEM", "YOUR DIRECT MSGS (365d)", "LAST TALKED", "WHERE"}, len(cs), func(i int) []string {
		c := cs[i]
		name := c.Name
		if name == "" && c.Phone == "" {
			name = c.JID
		}
		where := c.Groups
		more := ""
		if len(where) > 3 {
			where, more = where[:3], fmt.Sprintf(" +%d more", len(c.Groups)-3)
		}
		var ws []string
		for _, g := range where {
			ws = append(ws, oneLine(g, 25))
		}
		return []string{oneLine(name, 30), c.Phone, strconv.Itoa(len(c.Groups)), itoa(c.DirectMessages), date(c.LastTalked), strings.Join(ws, ", ") + more}
	})
}
