package main

// wa signals: per person, what the snapshot shows about you and them, as
// counts and times, for importing into a CRM of your own. No message text.

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["signals"] = command{
		usage: `  wa signals [--tag P [--not P]] [--since D] [--limit N]
                                  per person: shared groups, direct messages
                                  in and out (30/90/365 days), who owes an
                                  answer, Replies to you, @mentions of you,
                                  draft and done marks; no message text.
                                  --tag: address-book names matching P (case
                                  and diacritics ignored); --since: only
                                  people in touch since D. For importing into
                                  your own CRM: sending it anywhere moves
                                  people data off this Mac
`,
		run: runSignals,
	}
}

// signalRow is a person's signals with wa's own marks from the state file.
type signalRow struct {
	store.Signal
	DraftID      int        `json:"draft_id,omitempty"` // your newest draft for them, when not sent yet
	DraftStatus  string     `json:"draft_status,omitempty"`
	DoneAt       *time.Time `json:"done_at,omitempty"` // when you marked the chat done
	SnoozedUntil *time.Time `json:"snoozed_until,omitempty"`
}

func runSignals(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, since, until time.Time) error {
	if len(pos) != 0 {
		return fmt.Errorf("%w: wa signals [--tag P [--not P]] [--since D]", errUsage)
	}
	f := store.SignalFilter{Since: since}
	if o.not != "" && o.tag == "" {
		return fmt.Errorf("%w: --not leaves people out of a --tag; give --tag too", errUsage)
	}
	var err error
	if f.Tag, err = signalsPattern("tag", o.tag); err != nil {
		return err
	}
	if f.Not, err = signalsPattern("not", o.not); err != nil {
		return err
	}
	sigs, err := s.Signals(ctx, f)
	if err != nil {
		return err
	}
	st, err := drafts.Load(drafts.DefaultPath())
	if err != nil {
		return err
	}
	rows := signalRows(sigs, st)
	total := len(rows)
	limit := o.limit
	if limit <= 0 && !o.json {
		limit = 50
	}
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	if o.json {
		return writeJSON(w, rows)
	}
	fmt.Fprintln(w, signalsHead(sigs, o))
	if s.Me() == "" {
		fmt.Fprintln(w, "the snapshot does not show which member is you, so @mentions of you are not counted")
	}
	if len(rows) < total {
		fmt.Fprintf(w, "most recent %d shown (--limit N, or --json for all)\n", len(rows))
	}
	return table(w, []string{"LAST", "NAME", "PHONE", "GROUPS", "30D IN/OUT", "365D IN/OUT", "OWES", "REPLIES", "MENTIONS", "MARK"}, len(rows), func(i int) []string {
		r := rows[i]
		return []string{date(r.LastContact()), r.Name, r.Phone, itoa(r.SharedGroups),
			fmt.Sprintf("%d/%d", r.In30, r.Out30), fmt.Sprintf("%d/%d", r.In365, r.Out365),
			signalOwes(r.Owes), blank(r.Replies), blank(r.Mentions), signalMark(r)}
	})
}

// signalsPattern compiles a --tag or --not pattern, case ignored.
func signalsPattern(flag, p string) (*regexp.Regexp, error) {
	if p == "" {
		return nil, nil
	}
	re, err := regexp.Compile("(?i)" + p)
	if err != nil {
		return nil, fmt.Errorf("%w: --%s %q: %v", errUsage, flag, p, err)
	}
	return re, nil
}

// signalRows adds each person's open draft and done mark, looked up under
// their number JID and their @lid.
func signalRows(sigs []store.Signal, st *drafts.State) []signalRow {
	rows := make([]signalRow, 0, len(sigs))
	for _, g := range sigs {
		r := signalRow{Signal: g}
		for _, jid := range []string{g.JID, g.LID} {
			if jid == "" {
				continue
			}
			if d, ok := st.Latest(jid); ok && d.Open() && r.DraftID == 0 {
				r.DraftID, r.DraftStatus = d.ID, string(d.Status)
			}
			if dn, ok := st.Done[jid]; ok && r.DoneAt == nil {
				at := dn.At
				r.DoneAt, r.SnoozedUntil = &at, dn.Until
			}
		}
		rows = append(rows, r)
	}
	return rows
}

// signalsHead sums the rows up: how many people, how many in direct touch in
// the last 365 days, and who owes whom.
func signalsHead(sigs []store.Signal, o opts) string {
	var touch, youOwe, theyOwe int
	for _, g := range sigs {
		if g.In365+g.Out365 > 0 {
			touch++
		}
		switch g.Owes {
		case store.SignalYou:
			youOwe++
		case store.SignalThem:
			theyOwe++
		}
	}
	who := people(len(sigs))
	if o.tag != "" {
		who += fmt.Sprintf(" named like %q", o.tag)
		if o.not != "" {
			who += fmt.Sprintf(" but not %q", o.not)
		}
	}
	if o.since != "" {
		who += " in touch since " + o.since
	}
	return fmt.Sprintf("%s; %d with direct messages in the last 365 days; you owe %d an answer, %d owe you one", who, touch, youOwe, theyOwe)
}

// signalOwes is the OWES column.
func signalOwes(owes string) string {
	switch owes {
	case store.SignalYou:
		return "you owe"
	case store.SignalThem:
		return "they owe"
	}
	return ""
}

// signalMark is the MARK column: the open draft, and done or snoozed.
func signalMark(r signalRow) string {
	var m string
	if r.DraftID != 0 {
		m = "draft #" + strconv.Itoa(r.DraftID) + " " + r.DraftStatus
	}
	if r.DoneAt != nil {
		if m != "" {
			m += ", "
		}
		if r.SnoozedUntil != nil {
			m += "snoozed to " + date(r.SnoozedUntil)
		} else {
			m += "done " + date(r.DoneAt)
		}
	}
	return m
}
