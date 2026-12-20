package main

// wa pace, and the guard behind it. Starting many conversations with people
// who never wrote to you, fast, is what gets a WhatsApp account reported and
// restricted, even when you press Send yourself each time. Every way wa opens
// a chat (wa open, wa draft open, the admin page) asks paceGuard first, which
// counts only chats with someone who has never written to you and records
// each one in the state file (internal/drafts/pace.go has the limits and the
// reasons). Replies to people who wrote to you are free. wa cannot see what
// you open in WhatsApp yourself, from your phone or with another tool.

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	l := drafts.DefaultPace
	commands["pace"] = command{
		usage: fmt.Sprintf("  wa pace [--json]                how many chats with people who never wrote to you\n"+
			"                                  wa opened in the last hour and 24 hours, against\n"+
			"                                  its limits (%d an hour, %d a day, %d s apart);\n"+
			"                                  --force on wa open and wa draft open goes past them\n",
			l.Hour, l.Day, int(l.Gap.Seconds())),
		noStore: true,
		run:     runPace,
	}
}

// paceNew says whether opening a chat with this number starts a conversation:
// the snapshot has no message from that person in a direct chat. A person it
// does not know is new, and so is anyone when it cannot tell: a guard that
// guesses wrong must guess towards counting.
func paceNew(ctx context.Context, s *store.Store, phone string) bool {
	if s == nil {
		return true
	}
	jid := s.Canon(ctx, onlyDigits(phone)+"@s.whatsapp.net")
	ds, err := s.Directs(ctx)
	if err != nil {
		return true
	}
	d, ok := ds[jid]
	return !ok || d.Theirs == nil
}

func onlyDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// paceAdmit checks who against the ledger in st and records them. It returns
// the limit that was gone past when force allowed it, and an error when the
// limit holds. Callers hold the state lock (drafts.Update).
func paceAdmit(st *drafts.State, who string, now time.Time, force bool) (*drafts.PaceRefusal, error) {
	r := st.PaceCheck(who, now, drafts.DefaultPace)
	if r != nil && !force {
		return nil, r
	}
	st.PaceRecord(who, now)
	return r, nil
}

// paceReport says where the count stands after an opening.
func paceReport(w io.Writer, st *drafts.State, now time.Time, forced *drafts.PaceRefusal) {
	c, l := st.PaceCount(now), drafts.DefaultPace
	line := fmt.Sprintf("pace: %d new chats in the last hour (limit %d), %d in the last 24 hours (limit %d)", c.Hour, l.Hour, c.Day, l.Day)
	switch {
	case forced != nil:
		line += "; --force went past the limit"
	case c.Hour*5 >= l.Hour*4 || c.Day*5 >= l.Day*4:
		line += "; close to the limit"
	}
	fmt.Fprintln(w, line)
}

// paceGuard runs just before wa opens a chat with phone for wa open or wa
// draft open. It does nothing for a chat with no number (nothing opens from a
// link) or with someone who wrote to you before; otherwise it refuses past
// the limits unless force is set, and records the opening.
func paceGuard(ctx context.Context, w io.Writer, s *store.Store, statePath, phone string, now time.Time, force bool) error {
	who := drafts.PaceKey(phone)
	if who == "" || !paceNew(ctx, s, phone) {
		return nil
	}
	var forced *drafts.PaceRefusal
	st, err := drafts.Update(statePath, func(st *drafts.State) error {
		var err error
		forced, err = paceAdmit(st, who, now, force)
		return err
	})
	if err != nil {
		return err
	}
	paceReport(w, st, now, forced)
	return nil
}

func runPace(ctx context.Context, w io.Writer, _ *store.Store, _ string, pos []string, o opts, _, _ time.Time) error {
	if len(pos) != 0 {
		return fmt.Errorf("%w: wa pace [--json]", errUsage)
	}
	st, err := drafts.Load(drafts.DefaultPath())
	if err != nil {
		return err
	}
	now, l := time.Now(), drafts.DefaultPace
	c := st.PaceCount(now)
	free := st.PaceCheck("-", now, l) // nobody is called "-": would a new person pass now?
	days := st.PaceDays()
	if o.json {
		out := map[string]any{
			"hour": c.Hour, "day": c.Day, "limit_hour": l.Hour, "limit_day": l.Day, "gap_seconds": int(l.Gap.Seconds()),
			"can_open_now": free == nil, "days": days,
		}
		if !c.Last.IsZero() {
			out["newest"] = c.Last
		}
		if free != nil {
			out["free_at"], out["held_by"] = free.Free, free.Why
		}
		return writeJSON(w, out)
	}
	fmt.Fprintln(w, "chats wa opened with people who never wrote to you (replies are not counted)")
	fmt.Fprintf(w, "  last hour   %d of %d\n", c.Hour, l.Hour)
	fmt.Fprintf(w, "  last 24 h   %d of %d\n", c.Day, l.Day)
	if !c.Last.IsZero() {
		fmt.Fprintf(w, "  newest      %s, %s ago\n", datetime(&c.Last), ago(&c.Last, now))
	}
	if free == nil {
		fmt.Fprintln(w, "  a new chat may open now")
	} else {
		fmt.Fprintf(w, "  next one    at %s (%s limit)\n", free.Free.Local().Format("15:04"), free.Why)
	}
	if len(days) > 0 {
		parts := make([]string, len(days))
		for i, d := range days {
			parts[i] = fmt.Sprintf("%s %d", d.Day, d.Count)
		}
		fmt.Fprintln(w, "  by day      "+strings.Join(parts, " · "))
	}
	fmt.Fprintln(w, "wa counts only what it opens: opening WhatsApp yourself, from your phone or with another tool is not counted.")
	return nil
}
