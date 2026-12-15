package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["seen"] = command{usage: seenUsage, run: runSeen}
}

const seenUsage = `  wa seen    [--since D] [--until D] [--limit N] [--all]
                                  people who read your last message and have
                                  not answered (default: sent in the last 30
                                  days); --all adds the rest, only delivered,
                                  not delivered or with no receipt
`

// runSeen is wa seen: the direct chats where your message is the last one
// and WhatsApp recorded that the other person read it.
func runSeen(ctx context.Context, w io.Writer, s *store.Store, _ string, pos []string, o opts, since, until time.Time) error {
	if len(pos) != 0 {
		return fmt.Errorf("%w: wa seen [--since D] [--until D] [--limit N] [--all]", errUsage)
	}
	since = seenSince(o, since, time.Now())
	cs, err := s.Seen(ctx, store.WaitFilter{Since: since, Until: until})
	if err != nil {
		return err
	}
	direct, err := s.ReceiptCounts(ctx, since, until)
	if err != nil {
		return err
	}
	var counts store.ReceiptCounts
	rows := []store.SeenChat{}
	for _, c := range cs {
		counts.Add(c.State)
		if o.all || c.State == store.StateRead {
			rows = append(rows, c)
		}
	}
	total := len(rows)
	if n := or(o.limit, 30); len(rows) > n {
		rows = rows[:n]
	}
	note := receiptNote(direct)
	if o.json {
		out := struct {
			Since      time.Time           `json:"since"`
			Until      *time.Time          `json:"until,omitempty"`
			Unanswered store.ReceiptCounts `json:"unanswered"`
			Direct     store.ReceiptCounts `json:"all_direct_messages"`
			Note       string              `json:"note,omitempty"`
			Chats      []store.SeenChat    `json:"chats"`
		}{Since: since, Unanswered: counts, Direct: direct, Note: note, Chats: rows}
		if !until.IsZero() {
			out.Until = &until
		}
		return writeJSON(w, out)
	}
	fmt.Fprintln(w, seenHeader(counts, since, until, len(rows), total, o.all))
	if note != "" {
		fmt.Fprintln(w, note)
	}
	now := time.Now()
	return table(w, []string{"SENT", "READ", "AGO", "NAME", "PHONE", "YOUR MESSAGE"}, len(rows), func(i int) []string {
		c := rows[i]
		return []string{datetime(c.Last.Time), readCell(c), ago(c.Last.Time, now), c.Chat.Name, c.Phone, oneLine(messageText(c.Last), 70)}
	})
}

// seenSince is the start of wa seen's window: --since, or 30 days ago.
func seenSince(o opts, since, now time.Time) time.Time {
	if o.since == "" {
		return now.AddDate(0, 0, -30)
	}
	return since
}

// seenHeader is the line above wa seen's table: who read and did not
// answer, and how many others did not answer either, by receipt.
func seenHeader(c store.ReceiptCounts, since, until time.Time, shown, total int, all bool) string {
	span := "since " + date(&since)
	if !until.IsZero() {
		span = "between " + date(&since) + " and " + date(&until)
	}
	verb := "have"
	if c.Read == 1 {
		verb = "has"
	}
	h := fmt.Sprintf("%s read your last message and %s not answered (sent %s)", people(c.Read), verb, span)
	var rest []string
	for _, p := range []struct {
		n    int
		what string
	}{{c.Delivered, "only delivered"}, {c.Sent, "not delivered yet"}, {c.Unknown, "with no receipt"}} {
		if p.n > 0 {
			rest = append(rest, fmt.Sprintf("%d %s", p.n, p.what))
		}
	}
	if len(rest) > 0 {
		h += "; not answered either: " + strings.Join(rest, ", ")
		if !all {
			h += " (--all shows them)"
		}
	}
	if shown < total {
		h += fmt.Sprintf("; newest %d shown", shown)
	}
	return h
}

// readCell is the READ column: when they read it, or what is known instead.
func readCell(c store.SeenChat) string {
	switch {
	case c.ReadAt != nil:
		return datetime(c.ReadAt)
	case c.State == store.StateRead:
		return "read" // the receipt keeps no time
	case c.State == store.StateDelivered:
		return "delivered"
	case c.State == store.StateSent:
		return "not delivered"
	}
	return "no receipt"
}

// receiptNote warns when WhatsApp recorded few reads among your direct
// messages that reached the other phone. With your own read receipts off,
// WhatsApp shows you no one's in direct chats (groups always have them), so
// "only delivered" may well have been read.
func receiptNote(c store.ReceiptCounts) string {
	got := c.Read + c.Delivered
	if got < 20 || c.Read*20 >= got {
		return ""
	}
	return fmt.Sprintf("Note: WhatsApp recorded a read for only %d of the %d messages you sent in direct chats in this time that reached the other phone.\n"+
		"If your own read receipts are off (Settings > Privacy > Read receipts), it shows you no one's in direct chats, so \"only delivered\" may have been read.", c.Read, got)
}
