package main

// wa daily: messages per day, yours and theirs. It only reads the snapshot.

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["daily"] = command{
		usage: "  wa daily   [--since D]          messages per day: yours, theirs, in groups, in direct chats\n" +
			"                                  (default 30 days; calls, group events and status updates not counted)\n",
		run: runDaily,
	}
}

// dailyNow is the clock; tests replace it.
var dailyNow = time.Now

func runDaily(ctx context.Context, w io.Writer, s *store.Store, _ string, pos []string, o opts, since, _ time.Time) error {
	if len(pos) != 0 {
		return fmt.Errorf("%w: wa daily [--since D] [--json]", errUsage)
	}
	now := dailyNow()
	if o.since == "" {
		since = now.AddDate(0, 0, -30)
	}
	days, err := s.Daily(ctx, since, now)
	if err != nil {
		return err
	}
	if o.json {
		return writeJSON(w, map[string]any{"since": since.Format("2006-01-02"), "days": days})
	}
	var sent, received int64
	for _, d := range days {
		sent, received = sent+d.Sent, received+d.Received
	}
	fmt.Fprintf(w, "%d days since %s: %d sent, %d received\n", len(days), since.Format("2006-01-02"), sent, received)
	return table(w, []string{"DAY", "SENT", "RECEIVED", "GROUPS", "DIRECT"}, len(days), func(i int) []string {
		d := days[i]
		return []string{d.Day, itoa(d.Sent), itoa(d.Received), itoa(d.Groups), itoa(d.Direct)}
	})
}
