package main

// wa joins: who came and went in your groups, and whether you talk to them.
// It only reads the snapshot.

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["joins"] = command{usage: joinsUsage, run: runJoins}
}

const joinsUsage = "  wa joins   [GROUP] [--since D] [--all]\n" +
	"                                  who joined, was added, left or was removed,\n" +
	"                                  and whether you talk (default: 30 days)\n"

func runJoins(ctx context.Context, w io.Writer, s *store.Store, _ string, pos []string, o opts, since, until time.Time) error {
	if len(pos) > 1 {
		return fmt.Errorf("%w: wa joins [GROUP] [--since D] [--all]", errUsage)
	}
	if o.since == "" {
		since = time.Now().AddDate(0, 0, -30)
	}
	f := store.EventFilter{Since: since, Until: until, Other: o.all}
	var group *store.Chat
	if len(pos) == 1 {
		c, err := s.FindChat(ctx, pos[0], store.KindGroup)
		if err != nil {
			return err
		}
		group, f.ChatID = &c, c.ID
	}
	j, err := s.GroupEvents(ctx, f)
	if err != nil {
		return err
	}
	total := len(j.Events)
	counts := map[string]int{}
	groups := map[string]bool{}
	for _, e := range j.Events {
		counts[e.What]++
		groups[e.GroupJID] = true
	}
	shown := j.Events
	if n := or(o.limit, 100); len(shown) > n {
		shown = shown[:n]
	}
	if o.json {
		return writeJSON(w, map[string]any{"since": since, "group": group, "total": total, "events": shown,
			"not_decoded": j.NotDecoded, "about_you": j.AboutYou})
	}

	where := "in " + countNoun(len(groups), "group", "groups")
	if group != nil {
		where = "in " + group.Name
	}
	var parts []string
	other := total
	for _, k := range []string{store.EventJoinedLink, store.EventAdded, store.EventLeft, store.EventRemoved, store.EventNumberChanged} {
		if n := counts[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k))
			other -= n
		}
	}
	if other > 0 {
		parts = append(parts, fmt.Sprintf("%d other", other))
	}
	head := fmt.Sprintf("%s %s since %s", countNoun(total, "group event", "group events"), where, date(&since))
	if !until.IsZero() {
		head = fmt.Sprintf("%s %s between %s and %s", countNoun(total, "group event", "group events"), where, date(&since), date(&until))
	}
	if len(parts) > 0 {
		head += ": " + strings.Join(parts, ", ")
	}
	if len(shown) < total {
		head += fmt.Sprintf("; newest %d shown", len(shown))
	}
	fmt.Fprintln(w, head)
	if len(shown) > 0 {
		table(w, []string{"WHEN", "GROUP", "WHAT", "NAME", "PHONE", "TALKED", "GROUPS"}, len(shown), func(i int) []string {
			e := shown[i]
			what := e.What
			if e.By != "" {
				what += " by " + e.By
			}
			if e.OldPhone != "" {
				what += " (was " + e.OldPhone + ")"
			}
			name := e.Name
			if name == "" && e.Phone == "" {
				name = firstNonEmpty(e.JID, "(the event names nobody)")
			}
			talked := "no"
			if e.DirectMessages > 0 {
				talked = "yes, " + itoa(e.DirectMessages) + " msgs"
			}
			return []string{datetime(e.Time), oneLine(e.Group, 30), oneLine(what, 40), oneLine(name, 30), e.Phone, talked, itoa(e.SharedGroups)}
		})
	}
	if len(j.NotDecoded) > 0 && !o.all {
		var types []int64
		n := 0
		for t, c := range j.NotDecoded {
			types = append(types, t)
			n += c
		}
		sort.Slice(types, func(a, b int) bool { return types[a] < types[b] })
		var ts []string
		for _, t := range types {
			ts = append(ts, strconv.FormatInt(t, 10))
		}
		fmt.Fprintf(w, "not shown: %s of types wa does not decode yet (%s); --all lists them as \"other (type N)\"\n",
			countNoun(n, "group event", "group events"), strings.Join(ts, ", "))
	}
	if j.AboutYou > 0 {
		fmt.Fprintf(w, "left out: %s about you (someone added you, you joined or left)\n", countNoun(j.AboutYou, "event", "events"))
	}
	if counts[store.EventJoinedLink]+counts[store.EventAdded] > 0 {
		fmt.Fprintln(w, `welcome them: wa draft add NAME... --template welcome  (once: wa template add welcome --text "Bună {first}! ...")`)
	}
	return nil
}

// countNoun is "1 group" or "3 groups".
func countNoun(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}
