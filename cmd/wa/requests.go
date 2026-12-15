package main

// wa requests: who asked to join your groups and has not been let in, and
// where you stand with each. It only reads the snapshot and wa's own state
// file: it never accepts or turns anyone down (that is yours, in WhatsApp),
// and it never writes to anyone.

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["requests"] = command{usage: requestsUsage, run: runRequests}
}

const requestsUsage = "  wa requests [GROUP] [--since D] [--all]\n" +
	"                                  who asked to join your groups and was not let\n" +
	"                                  in, and where you stand with each: new, drafted,\n" +
	"                                  asked, answered (and with a link); default 30\n" +
	"                                  days; --all also those marked done\n" +
	"  wa campaign add NAME --requests GROUP (--text T|- | --template T)\n" +
	"                                  one draft for each person waiting in GROUP\n"

// Where you stand with one person who asked to join.
const (
	stateNew      = "new"      // you wrote nothing and nothing is drafted
	stateDrafted  = "drafted"  // a draft waits to be opened
	stateOpened   = "opened"   // the draft was typed into WhatsApp; no message of yours seen yet
	stateAsked    = "asked"    // you wrote after their request; they have not answered
	stateAnswered = "answered" // they wrote after you
)

// requestRank orders the states for the list: the ones that wait for your
// decision first.
var requestRank = map[string]int{stateAnswered: 0, stateNew: 1, stateDrafted: 2, stateOpened: 3, stateAsked: 4}

// requestRow is one person waiting to be let in.
type requestRow struct {
	store.JoinRequest
	State     string     `json:"state"`
	Draft     int        `json:"draft,omitempty"`
	YouWrote  *time.Time `json:"you_wrote,omitempty"`
	TheyWrote *time.Time `json:"they_wrote,omitempty"`
	Links     []string   `json:"links,omitempty"`
	// LinkKinds is what the host of each link is, in the order of Links.
	LinkKinds []linkKind `json:"link_kinds,omitempty"`
	// DaysWaiting counts from your message when you wrote (an answer to wait
	// for), else from their request.
	DaysWaiting int  `json:"days_waiting"`
	Done        bool `json:"done,omitempty"`
}

// requestState is where you stand with one person: their answer beats your
// message, which beats a draft.
func requestState(d *drafts.Draft, ex store.Exchange) string {
	switch {
	case ex.TheyWrote != nil:
		return stateAnswered
	case ex.YouWrote != nil, d != nil && (d.Status == drafts.StatusSent || d.Status == drafts.StatusReplied):
		return stateAsked
	case d != nil && d.Status == drafts.StatusOpened:
		return stateOpened
	case d != nil && d.Status == drafts.StatusDraft:
		return stateDrafted
	}
	return stateNew
}

// requestRows is the people waiting to be let in, each with where you stand,
// answered first, then in the order they asked. People marked done (wa done)
// are left out unless all is set.
func requestRows(ctx context.Context, s *store.Store, st *drafts.State, f store.RequestFilter, now time.Time, all bool) (rows []requestRow, hidden int, err error) {
	rs, err := s.JoinRequests(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	for _, r := range rs {
		ex, err := s.ExchangeSince(ctx, r.JID, *r.Time)
		if err != nil {
			return nil, 0, err
		}
		row := requestRow{JoinRequest: r, YouWrote: ex.YouWrote, TheyWrote: ex.TheyWrote, Links: ex.Links, LinkKinds: classifyLinks(ex.Links)}
		if d, ok := st.Latest(r.JID); ok {
			row.Draft = d.ID
			row.State = requestState(&d, ex)
		} else {
			row.State = requestState(nil, ex)
		}
		since := *r.Time
		if ex.YouWrote != nil && row.State != stateAnswered {
			since = *ex.YouWrote
		}
		row.DaysWaiting = int(now.Sub(since).Hours() / 24)
		if st.Hidden(r.JID, ex.TheirLast, now) {
			row.Done = true
			if !all {
				hidden++
				continue
			}
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if requestRank[a.State] != requestRank[b.State] {
			return requestRank[a.State] < requestRank[b.State]
		}
		if (len(a.Links) > 0) != (len(b.Links) > 0) {
			return len(a.Links) > 0
		}
		return false // the store's order: oldest request first
	})
	return rows, hidden, nil
}

func runRequests(ctx context.Context, w io.Writer, s *store.Store, _ string, pos []string, o opts, since, _ time.Time) error {
	if len(pos) > 1 {
		return fmt.Errorf("%w: wa requests [GROUP] [--since D] [--all]", errUsage)
	}
	now := time.Now()
	if o.since == "" {
		since = now.AddDate(0, 0, -30)
	}
	f := store.RequestFilter{Since: since}
	var group *store.Chat
	if len(pos) == 1 {
		c, err := s.FindChat(ctx, pos[0], store.KindGroup)
		if err != nil {
			return err
		}
		group, f.ChatID = &c, c.ID
	}
	st, err := drafts.Load(drafts.DefaultPath())
	if err != nil {
		return err
	}
	rows, hidden, err := requestRows(ctx, s, st, f, now, o.all)
	if err != nil {
		return err
	}
	counts := map[string]int{}
	groups := map[string]bool{}
	for _, r := range rows {
		counts[r.State]++
		groups[r.GroupJID] = true
	}
	if o.json {
		return writeJSON(w, map[string]any{"since": since, "group": group, "total": len(rows), "hidden": hidden, "counts": counts, "requests": rows})
	}
	if len(rows) == 0 {
		fmt.Fprintf(w, "nobody is waiting to be let in (requests since %s", date(&since))
		if hidden > 0 {
			fmt.Fprintf(w, "; %d marked done: --all", hidden)
		}
		fmt.Fprintln(w, ")")
		fmt.Fprintln(w, "only requests whose notice reached this Mac show here: wa refresh first; the group's Pending requests screen in WhatsApp has the rest")
		return nil
	}
	var parts []string
	for _, k := range []string{stateAnswered, stateNew, stateDrafted, stateOpened, stateAsked} {
		if n := counts[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k))
		}
	}
	where := "in " + countNoun(len(groups), "group", "groups")
	if group != nil {
		where = "in " + group.Name
	}
	head := fmt.Sprintf("%s waiting to be let in %s (since %s): %s", countNoun(len(rows), "request", "requests"), where, date(&since), strings.Join(parts, ", "))
	if hidden > 0 {
		head += fmt.Sprintf("; %d marked done left out (--all)", hidden)
	}
	fmt.Fprintln(w, head)
	table(w, []string{"ASKED", "GROUP", "NAME", "PHONE", "STATE", "LINK"}, len(rows), func(i int) []string {
		r := rows[i]
		return []string{datetime(r.Time), oneLine(r.Group, 28), oneLine(firstNonEmpty(r.Name, "(no name)"), 28), r.Phone, requestStateText(r), oneLine(strings.Join(r.Links, " "), 50)}
	})
	if counts[stateNew] > 0 {
		g := "GROUP"
		if len(groups) == 1 {
			g = fmt.Sprintf("%q", rows[0].Group)
		}
		fmt.Fprintf(w, "to ask the new ones: wa campaign add NAME --requests %s --template T  (once: wa template add T --text \"Hi {first}, ...\"); then wa draft open --next --campaign NAME and press Send yourself\n", g)
	}
	fmt.Fprintln(w, "wa never lets anyone in or turns anyone down: that is yours, in WhatsApp (group info, Pending requests); `wa done +PHONE` hides someone you turned down")
	return nil
}

// requestStateText is the STATE column: the state with its numbers.
func requestStateText(r requestRow) string {
	switch r.State {
	case stateAnswered:
		t := "answered"
		if len(r.Links) > 0 {
			t += ", " + linkSummary(classifyLinks(r.Links))
		}
		return t
	case stateAsked:
		return fmt.Sprintf("asked %dd ago, no answer", r.DaysWaiting)
	case stateOpened, stateDrafted:
		return fmt.Sprintf("%s (draft #%d)", r.State, r.Draft)
	}
	return fmt.Sprintf("new, asked %dd ago", r.DaysWaiting)
}
