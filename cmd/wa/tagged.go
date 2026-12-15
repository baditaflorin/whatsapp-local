package main

// wa tagged: the people whose address-book name carries a word, like the
// "Retreat 2025" you add after the names of the people you met there, and
// where you stand with each of them.

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["tagged"] = command{
		usage: "  wa tagged  PATTERN [--not P] [--limit N]\n" +
			"                                  people whose contact name matches PATTERN\n" +
			"                                  (a regexp, case ignored): who wrote last,\n" +
			"                                  shared groups, done marks and drafts\n",
		run: runTagged,
	}
}

// tagRE is a --tag or --not pattern with case ignored; "" is nil.
func tagRE(flag, pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, fmt.Errorf("%w: %s %q is not a pattern (Go regexp): %v", errUsage, flag, pattern, err)
	}
	return re, nil
}

// Who wrote last in a direct chat.
const (
	wroteThem  = "them"
	wroteYou   = "you"
	wroteNever = "never"
)

// taggedRow is one person of wa tagged.
type taggedRow struct {
	Name      string        `json:"name"`
	Phone     string        `json:"phone,omitempty"`
	JID       string        `json:"jid"`
	LID       string        `json:"lid,omitempty"`
	Groups    int64         `json:"common_groups"`
	Last      *time.Time    `json:"last_direct_message,omitempty"`
	WroteLast string        `json:"wrote_last"`     // them, you or never
	Mark      string        `json:"mark,omitempty"` // done or snoozed
	Draft     *drafts.Draft `json:"draft,omitempty"`
}

func runTagged(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, since, until time.Time) error {
	if len(pos) != 1 {
		return fmt.Errorf("%w: wa tagged PATTERN [--not P] [--limit N]", errUsage)
	}
	re, err := tagRE("PATTERN", pos[0])
	if err != nil {
		return err
	}
	not, err := tagRE("--not", o.not)
	if err != nil {
		return err
	}
	ps, err := s.Tagged(ctx, re, not)
	if err != nil {
		return err
	}
	ds, err := s.Directs(ctx)
	if err != nil {
		return err
	}
	st, err := drafts.Load(drafts.DefaultPath())
	if err != nil {
		return err
	}
	rows := taggedRows(ps, ds, st, time.Now())
	total := len(rows)
	counts := map[string]int{}
	for _, r := range rows {
		counts[r.WroteLast]++
	}
	if n := or(o.limit, 100); len(rows) > n {
		rows = rows[:n]
	}
	if o.json {
		return writeJSON(w, rows)
	}
	what := fmt.Sprintf("%q", pos[0])
	if o.not != "" {
		what += fmt.Sprintf(" and not %q", o.not)
	}
	head := fmt.Sprintf("%s with a contact name matching %s: %d wrote last, %d answered by you, %d never written to",
		people(total), what, counts[wroteThem], counts[wroteYou], counts[wroteNever])
	if len(rows) < total {
		head += fmt.Sprintf("; first %d shown", len(rows))
	}
	fmt.Fprintln(w, head)
	return table(w, []string{"LAST", "WROTE LAST", "GROUPS", "NAME", "PHONE", "MARK", "DRAFT"}, len(rows), func(i int) []string {
		r := rows[i]
		dr := ""
		if r.Draft != nil {
			dr = fmt.Sprintf("#%d %s", r.Draft.ID, r.Draft.Status)
		}
		return []string{date(r.Last), r.WroteLast, itoa(r.Groups), r.Name, firstNonEmpty(r.Phone, r.JID), r.Mark, dr}
	})
}

// taggedRows puts the people in the order to go through them: those who
// wrote last first, then the ones you wrote to last, each newest first,
// and last the people with no direct message, by shared groups.
func taggedRows(ps []store.Person, ds map[string]store.Direct, st *drafts.State, now time.Time) []taggedRow {
	rows := make([]taggedRow, 0, len(ps))
	for _, p := range ps {
		r := taggedRow{Name: p.Name, Phone: p.Phone, JID: p.JID, LID: p.LID, Groups: p.CommonGroups, WroteLast: wroteNever}
		d := ds[p.JID]
		if last, theirs := d.Last(); last != nil {
			r.Last, r.WroteLast = last, wroteYou
			if theirs {
				r.WroteLast = wroteThem
			}
		}
		if m, ok := st.Done[p.JID]; ok && st.Hidden(p.JID, d.Theirs, now) {
			r.Mark = "done"
			if m.Until != nil {
				r.Mark = "snoozed to " + date(m.Until)
			}
		}
		if dr, ok := st.Latest(p.JID); ok && dr.Open() {
			r.Draft = &dr
		}
		rows = append(rows, r)
	}
	rank := map[string]int{wroteThem: 0, wroteYou: 1, wroteNever: 2}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if rank[a.WroteLast] != rank[b.WroteLast] {
			return rank[a.WroteLast] < rank[b.WroteLast]
		}
		if a.Last != nil && b.Last != nil && !a.Last.Equal(*b.Last) {
			return a.Last.After(*b.Last)
		}
		if a.Groups != b.Groups {
			return a.Groups > b.Groups
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return rows
}
