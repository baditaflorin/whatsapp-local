package main

// wa digest: one morning page. It only reads: the snapshot, and wa's own
// state file for drafts, done marks and campaigns. Nothing is sent or changed.

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["digest"] = command{
		usage: "  wa digest  [--since D]          one morning page: who waits (and for how long), what you\n" +
			"                                  owe, who is not answering, drafts, snoozes ending, campaigns\n",
		run: runDigest,
	}
}

// digestNow is the clock; tests replace it.
var digestNow = time.Now

const (
	digestStale  = 48 * time.Hour      // a conversation waiting longer than this is "stale"
	digestOldest = 5                   // how many of the longest-waiting to list
	digestAge    = 12 * time.Hour      // a snapshot older than this is called out
	digestSnooze = 24 * time.Hour      // snoozes ending within this are listed
	digestPromis = 60 * 24 * time.Hour // how far back open promises count
)

// digestAsk is one conversation that waits for you.
type digestAsk struct {
	Name string     `json:"name"`
	Kind store.Kind `json:"kind"`
	Why  []string   `json:"why"`
	Last *time.Time `json:"last"`
	Days int        `json:"days"`
}

type digestSnoozeEnd struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

type digestPage struct {
	Now           time.Time         `json:"now"`
	SnapshotAge   *int              `json:"snapshot_age_minutes,omitempty"`
	Since         time.Time         `json:"since"`
	Waiting       int               `json:"waiting"`
	Stale         int               `json:"waiting_over_2_days"`
	Longest       []digestAsk       `json:"longest_waiting"`
	Hidden        int               `json:"marked_done_or_snoozed"`
	PromisesOpen  int               `json:"open_promises"`
	NotAnswering  int               `json:"not_answering"`
	DraftsToOpen  int               `json:"drafts_to_open"`
	DraftsOpened  int               `json:"drafts_opened_not_seen_sent"`
	SnoozesEnding []digestSnoozeEnd `json:"snoozes_ending"`
	Campaigns     []funnel          `json:"campaigns"`
}

func runDigest(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, since, until time.Time) error {
	if len(pos) != 0 {
		return fmt.Errorf("%w: wa digest [--since D] [--json]", errUsage)
	}
	now := digestNow()
	if o.since == "" {
		since = now.AddDate(0, 0, -30)
	}
	page, err := gatherDigest(ctx, s, dir, since, now)
	if err != nil {
		return err
	}
	if o.json {
		return writeJSON(w, page)
	}
	renderDigest(w, page)
	return nil
}

func gatherDigest(ctx context.Context, s *store.Store, dir string, since, now time.Time) (digestPage, error) {
	p := digestPage{Now: now, Since: since, Longest: []digestAsk{}, SnoozesEnding: []digestSnoozeEnd{}, Campaigns: []funnel{}}
	if m, err := snapshot.ReadManifest(dir); err == nil && m != nil {
		mins := int(now.Sub(m.CreatedAt).Minutes())
		p.SnapshotAge = &mins
	}
	st, err := drafts.Load(drafts.DefaultPath())
	if err != nil {
		return p, err
	}

	asks, err := s.Inbox(ctx, since)
	if err != nil {
		return p, err
	}
	var stale []digestAsk
	for _, a := range asks {
		if st.Hidden(s.Canon(ctx, a.Chat.JID), a.Last.Time, now) {
			p.Hidden++
			continue
		}
		p.Waiting++
		if a.Last.Time == nil || now.Sub(*a.Last.Time) < digestStale {
			continue
		}
		p.Stale++
		stale = append(stale, digestAsk{Name: a.Chat.Name, Kind: a.Chat.Kind, Why: a.Why, Last: a.Last.Time,
			Days: int(now.Sub(*a.Last.Time).Hours() / 24)})
	}
	p.Longest = append(p.Longest, longestWaiting(stale, digestOldest)...)

	ps, err := s.Promises(ctx, store.PromiseFilter{Since: now.Add(-digestPromis)})
	if err != nil {
		return p, err
	}
	for _, pr := range ps {
		if pr.State == store.PromiseOpen {
			p.PromisesOpen++
		}
	}

	quiet, err := s.Waiting(ctx, store.WaitFilter{FromMe: true, Since: now.AddDate(0, 0, -60), Until: now.Add(-quietAfter)})
	if err != nil {
		return p, err
	}
	p.NotAnswering = len(quiet)

	for _, d := range st.Drafts {
		switch d.Status {
		case drafts.StatusDraft:
			p.DraftsToOpen++
		case drafts.StatusOpened:
			p.DraftsOpened++
		}
	}
	for jid, d := range st.Done {
		if d.Until != nil && d.Until.After(now) && d.Until.Before(now.Add(digestSnooze)) {
			p.SnoozesEnding = append(p.SnoozesEnding, digestSnoozeEnd{Name: firstNonEmpty(s.NameOf(ctx, jid), store.Phone(jid), jid), At: *d.Until})
		}
	}
	sort.Slice(p.SnoozesEnding, func(i, j int) bool { return p.SnoozesEnding[i].At.Before(p.SnoozesEnding[j].At) })

	names := make([]string, 0, len(st.Campaigns))
	for n := range st.Campaigns {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c := st.Campaigns[n]
		rows, err := progress(ctx, s, st, c, now)
		if err != nil {
			return p, err
		}
		p.Campaigns = append(p.Campaigns, funnelOf(c, rows, now))
	}
	return p, nil
}

// longestWaiting is the n conversations that have waited longest, oldest
// first. It leaves the slice it is given as it was.
func longestWaiting(asks []digestAsk, n int) []digestAsk {
	out := append([]digestAsk(nil), asks...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last.Before(*out[j].Last) })
	return out[:min(len(out), n)]
}

func renderDigest(w io.Writer, p digestPage) {
	fmt.Fprintf(w, "Digest, %s", p.Now.Local().Format("Monday 2 Jan 15:04"))
	switch {
	case p.SnapshotAge == nil:
	case *p.SnapshotAge >= int(digestAge.Minutes()):
		fmt.Fprintf(w, " (snapshot %d h old: run wa refresh first)", *p.SnapshotAge/60)
	default:
		fmt.Fprintf(w, " (snapshot %d min old)", *p.SnapshotAge)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w)

	line := func(label, text string) { fmt.Fprintf(w, "%-17s %s\n", label, text) }
	waiting := fmt.Sprintf("%d conversations wait for you since %s; %d for more than 2 days", p.Waiting, date(&p.Since), p.Stale)
	if p.Waiting == 1 {
		waiting = fmt.Sprintf("1 conversation waits for you since %s; %d for more than 2 days", date(&p.Since), p.Stale)
	}
	if p.Hidden > 0 {
		waiting += fmt.Sprintf(" (%d more marked done or snoozed)", p.Hidden)
	}
	line("WAITING FOR YOU", waiting+": wa inbox")
	for _, a := range p.Longest {
		name := a.Name
		if a.Kind == store.KindGroup {
			name += " (group)"
		}
		fmt.Fprintf(w, "  %3d days  %s (%s)\n", a.Days, name, strings.Join(a.Why, ", "))
	}
	if p.PromisesOpen > 0 {
		line("YOU PROMISED", fmt.Sprintf("%d open promises in the last 60 days: wa promises", p.PromisesOpen))
	}
	if p.NotAnswering > 0 {
		line("NOT ANSWERING", fmt.Sprintf("%d people have not answered your last message (3 to 60 days old): wa followup", p.NotAnswering))
	}
	if p.DraftsToOpen+p.DraftsOpened > 0 {
		text := fmt.Sprintf("%d to open: wa draft open --next", p.DraftsToOpen)
		if p.DraftsOpened > 0 {
			text += fmt.Sprintf("; %d opened and not seen sent: wa refresh && wa draft sync", p.DraftsOpened)
		}
		line("DRAFTS", text)
	}
	for i, e := range p.SnoozesEnding {
		label := ""
		if i == 0 {
			label = "SNOOZE ENDING"
		}
		line(label, fmt.Sprintf("%s, %s", e.Name, e.At.Local().Format("Mon 15:04")))
	}
	for i, f := range p.Campaigns {
		label := ""
		if i == 0 {
			label = "CAMPAIGNS"
		}
		text := fmt.Sprintf("%s: %d people, %d to open, %d sent, %d answered", f.Name, f.People, f.ToOpen, f.Sent+f.OtherWords, f.Answered)
		if f.NoAnswer > 0 {
			text += fmt.Sprintf(", %d quiet for 3 days or more", f.NoAnswer)
		}
		line(label, text)
	}
}
