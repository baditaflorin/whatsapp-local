package main

// wa today: what to do next, in one ranked list. It is the one queue that the
// page's Today tab, the notices and the MCP server share, so they cannot
// disagree: it merges what the other commands already find (who waits for a
// reply, who asked to join a group, drafts to open, snoozes that ended, what
// you promised, who has not answered) into one row per chat, most pressing
// first. It only reads the snapshot and the state file.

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
	commands["today"] = command{
		usage: "  wa today  [--limit N] [--json]  what to do next, one ranked list: answered join requests,\n" +
			"                                  ended snoozes, replies you owe, drafts to open, promises,\n" +
			"                                  people who have not answered (default 30 rows)\n",
		run: runToday,
	}
}

// The kinds of a row; Kind is the most pressing one a chat has.
const (
	todayAnswered = "answered" // someone you asked to join a group answered
	todaySnooze   = "snooze"   // a snooze you set has ended
	todayReply    = "reply"    // they wrote last, replied to you, mentioned you, or you marked it unread
	todayJoin     = "join"     // someone asked to join a group and you have not written to them
	todayDraft    = "draft"    // a draft waits to be opened
	todayPromise  = "promise"  // you said you would, and have not written since
	todayFollow   = "follow"   // they have not answered your last message
)

// How pressing each source is; a row takes its largest and a little more for
// each further source. The gaps keep an answer you were waiting for above a
// reply someone else is waiting for, whatever their age.
const (
	scoreAnswered = 150
	scoreSnooze   = 100 // a reminder you set: above any reply (at most 99), below an answer
	scoreReplyDM  = 60
	scoreReplyGrp = 40
	scoreJoinNew  = 55
	scoreDraft    = 50
	scoreDraftOld = 25 // opened in WhatsApp, not seen sent
	scorePromise  = 35
	scoreFollow   = 15

	scoreMention = 15 // they replied to you or @mentioned you
	scoreUnread  = 10 // you marked it unread
	scoreAgeCap  = 14 // one point per day of waiting, up to this many
	scoreExtra   = 5  // for each further source

	todayDefaultLimit = 30
	todayPromises     = 60 * 24 * time.Hour // how far back an open promise counts
	todayFollowFrom   = 60 * 24 * time.Hour
	todayFollowAfter  = 3 * 24 * time.Hour // a message unanswered this long is a follow-up
	todaySnoozeShows  = 48 * time.Hour     // an ended snooze stays on the list this long
	todayRequests     = 30 * 24 * time.Hour
	todayTextLen      = 140
)

type todayDraftRef struct {
	ID       int           `json:"id"`
	Status   drafts.Status `json:"status"`
	Text     string        `json:"text"`
	Campaign string        `json:"campaign,omitempty"`
}

// todayRow is one chat that needs you, and why.
type todayRow struct {
	Kind  string         `json:"kind"`
	Kinds []string       `json:"kinds"`
	Chat  string         `json:"chat"`
	JID   string         `json:"jid"`
	Phone string         `json:"phone,omitempty"`
	Group bool           `json:"group,omitempty"` // a group has no link of its own to open
	Why   []string       `json:"why"`
	Since *time.Time     `json:"since,omitempty"`
	Days  int            `json:"days"`
	Text  string         `json:"text,omitempty"` // what asks, on one line
	Draft *todayDraftRef `json:"draft,omitempty"`
	Links []string       `json:"links,omitempty"`
	Score int            `json:"score"`
	// Suggestion is a reply a Claude session proposed on request (wa suggest).
	Suggestion *todaySuggestion `json:"suggestion,omitempty"`
	// LinkKinds is what the host of each link is, in the order of Links.
	LinkKinds []linkKind `json:"link_kinds,omitempty"`
}

type todayPage struct {
	Now         time.Time      `json:"now"`
	SnapshotAge *int           `json:"snapshot_age_minutes,omitempty"`
	Total       int            `json:"total"`
	Need        int            `json:"need"`   // Total less the people who have not answered you: what is yours to do
	Counts      map[string]int `json:"counts"` // chats per kind, before the limit
	Rows        []todayRow     `json:"rows"`
}

// todayEvent is something new that is worth a notice, with a key that is the
// same for the same thing the next time.
type todayEvent struct {
	Kind string // todayAnswered or todaySnooze
	Key  string
}

func runToday(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, _, _ time.Time) error {
	if len(pos) != 0 {
		return fmt.Errorf("%w: wa today [--limit N] [--json]", errUsage)
	}
	if o.limit < 0 {
		return fmt.Errorf("%w: --limit is a positive number", errUsage)
	}
	page, _, err := gatherToday(ctx, s, dir, time.Now(), or(o.limit, todayDefaultLimit))
	if err != nil {
		return err
	}
	if o.json {
		return writeJSON(w, page)
	}
	head := fmt.Sprintf("%d chats need you", page.Need)
	if page.Need == 1 {
		head = "1 chat needs you"
	}
	if n := page.Counts[todayFollow]; n > 0 {
		head += fmt.Sprintf(", and %d have not answered you", n)
	}
	if len(page.Rows) < page.Total {
		head += fmt.Sprintf("; the top %d are shown", len(page.Rows))
	}
	fmt.Fprintln(w, head)
	return table(w, []string{"DAYS", "KIND", "WHO", "WHY", "DRAFT", "TEXT"}, len(page.Rows), func(i int) []string {
		r := page.Rows[i]
		who := r.Chat
		if r.Group {
			who += " (group)"
		}
		dr := ""
		if r.Draft != nil {
			dr = fmt.Sprintf("#%d %s", r.Draft.ID, r.Draft.Status)
		}
		return []string{fmt.Sprint(r.Days), r.Kind, who, strings.Join(r.Why, ", "), dr, oneLine(r.Text, 60)}
	})
}

// todayBuilder merges the sources into one row per chat.
type todayBuilder struct {
	rows map[string]*todayRow
	now  time.Time
}

func (b *todayBuilder) add(kind, jid string, r todayRow, score int) {
	r.Kind, r.Kinds, r.JID, r.Score = kind, []string{kind}, jid, score
	r.Group = store.KindOf(jid) == store.KindGroup
	if r.Since != nil {
		r.Days = max(0, int(b.now.Sub(*r.Since).Hours()/24))
	}
	cur, ok := b.rows[jid]
	if !ok {
		b.rows[jid] = &r
		return
	}
	// Another source for a chat that is on the list: keep the more pressing
	// one's kind, text and age, and gather the reasons and the draft.
	for _, k := range cur.Kinds {
		if k == kind {
			return
		}
	}
	cur.Kinds = append(cur.Kinds, kind)
	cur.Why = appendNew(cur.Why, r.Why...)
	cur.Links = appendNew(cur.Links, r.Links...)
	if cur.Draft == nil {
		cur.Draft = r.Draft
	}
	if cur.Phone == "" {
		cur.Phone = r.Phone
	}
	if r.Score > cur.Score {
		cur.Kind, cur.Text, cur.Since, cur.Days = r.Kind, r.Text, r.Since, r.Days
		cur.Score = r.Score + scoreExtra
	} else {
		cur.Score += scoreExtra
	}
}

func appendNew(dst []string, vs ...string) []string {
	for _, v := range vs {
		found := false
		for _, d := range dst {
			if d == v {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, v)
		}
	}
	return dst
}

func todayDraftOf(st *drafts.State, jid string, openOnly bool) *todayDraftRef {
	d, ok := st.Latest(jid)
	if !ok || (openOnly && !d.Open()) {
		return nil
	}
	return &todayDraftRef{ID: d.ID, Status: d.Status, Text: d.Text, Campaign: d.Campaign}
}

func ageScore(days int) int { return min(days, scoreAgeCap) }

// gatherToday is the ranked list (the top limit rows; 0 is all of them) and
// the new things in it that deserve a notice.
func gatherToday(ctx context.Context, s *store.Store, dir string, now time.Time, limit int) (todayPage, []todayEvent, error) {
	page := todayPage{Now: now, Counts: map[string]int{}, Rows: []todayRow{}}
	if m, err := snapshot.ReadManifest(dir); err == nil && m != nil {
		mins := int(now.Sub(m.CreatedAt).Minutes())
		page.SnapshotAge = &mins
	}
	st, err := drafts.Load(drafts.DefaultPath())
	if err != nil {
		return page, nil, err
	}
	b := &todayBuilder{rows: map[string]*todayRow{}, now: now}
	var events []todayEvent

	// Replies you owe.
	asks, err := s.Inbox(ctx, now.AddDate(0, 0, -30))
	if err != nil {
		return page, nil, err
	}
	for _, a := range asks {
		canon := s.Canon(ctx, a.Chat.JID)
		if st.Hidden(canon, a.Last.Time, now) {
			continue
		}
		score := scoreReplyDM
		if a.Chat.Kind == store.KindGroup {
			score = scoreReplyGrp
		}
		for _, why := range a.Why {
			switch why {
			case store.WhyReplied, store.WhyMentioned:
				score += scoreMention
			case store.WhyMarkedRead:
				score += scoreUnread
			}
		}
		text := oneLine(messageText(a.Last), todayTextLen)
		if a.Last.Sender != "" && a.Chat.Kind == store.KindGroup {
			text = oneLine(a.Last.Sender+": "+messageText(a.Last), todayTextLen)
		}
		row := todayRow{Chat: a.Chat.Name, Phone: a.Phone, Why: append([]string(nil), a.Why...), Since: a.Last.Time,
			Text: text, Draft: todayDraftOf(st, canon, true)}
		b.add(todayReply, canon, row, score+ageScore(daysSince(a.Last.Time, now)))
	}

	// People who asked to join a group.
	reqs, _, err := requestRows(ctx, s, st, store.RequestFilter{Since: now.Add(-todayRequests)}, now, false)
	if err != nil {
		return page, nil, err
	}
	for _, r := range reqs {
		row := todayRow{Chat: firstNonEmpty(r.Name, r.Phone, r.JID), Phone: r.Phone, Links: r.Links,
			Draft: todayDraftOf(st, r.JID, true)}
		switch r.State {
		case stateAnswered:
			row.Why = []string{"answered your request to join " + r.Group}
			row.Since = r.TheyWrote
			row.Text = strings.Join(r.Links, " ")
			if row.Text == "" {
				row.Text = "they answered: read it and decide"
			}
			b.add(todayAnswered, r.JID, row, scoreAnswered+ageScore(r.DaysWaiting))
			if r.TheyWrote != nil {
				events = append(events, todayEvent{Kind: todayAnswered, Key: fmt.Sprintf("answered:%s:%d", r.JID, r.TheyWrote.Unix())})
			}
		case stateNew, stateDrafted:
			row.Why = []string{"asked to join " + r.Group + ", " + r.State}
			row.Since = r.Time
			score := scoreJoinNew
			if r.State == stateDrafted {
				score = scoreDraft
			}
			b.add(todayJoin, r.JID, row, score+ageScore(r.DaysWaiting))
		case stateOpened:
			row.Why = []string{"asked to join " + r.Group + ", draft opened"}
			row.Since = r.Time
			b.add(todayJoin, r.JID, row, scoreDraftOld+ageScore(r.DaysWaiting))
		}
	}

	// Snoozes that ended.
	for jid, d := range st.Done {
		if d.Until == nil || d.Until.After(now) || now.Sub(*d.Until) > todaySnoozeShows {
			continue
		}
		row := todayRow{Chat: firstNonEmpty(s.NameOf(ctx, jid), store.Phone(jid), jid), Phone: store.Phone(jid),
			Why: []string{"snooze ended"}, Since: d.Until, Draft: todayDraftOf(st, jid, true)}
		b.add(todaySnooze, jid, row, scoreSnooze)
		events = append(events, todayEvent{Kind: todaySnooze, Key: fmt.Sprintf("snooze:%s:%d", jid, d.Until.Unix())})
	}

	// Drafts that wait to be opened, or were opened and not seen sent.
	for _, d := range st.Drafts {
		if d.Status != drafts.StatusDraft && d.Status != drafts.StatusOpened {
			continue
		}
		if latest, ok := st.Latest(d.ChatJID); !ok || latest.ID != d.ID {
			continue // a newer draft for this chat is the one to show
		}
		score, why := scoreDraft, fmt.Sprintf("draft #%d waits to be opened", d.ID)
		if d.Status == drafts.StatusOpened {
			score, why = scoreDraftOld, fmt.Sprintf("draft #%d opened, not seen sent", d.ID)
		}
		created := d.Created
		row := todayRow{Chat: d.Chat, Phone: d.Phone, Why: []string{why}, Since: &created, Text: oneLine(d.Text, todayTextLen),
			Draft: &todayDraftRef{ID: d.ID, Status: d.Status, Text: d.Text, Campaign: d.Campaign}}
		b.add(todayDraft, d.ChatJID, row, score)
	}

	// What you promised and have not followed up.
	ps, err := s.Promises(ctx, store.PromiseFilter{Since: now.Add(-todayPromises)})
	if err != nil {
		return page, nil, err
	}
	for _, p := range ps {
		if p.State != store.PromiseOpen {
			continue
		}
		canon := s.Canon(ctx, p.ChatJID)
		if st.Hidden(canon, p.Time, now) {
			continue
		}
		row := todayRow{Chat: p.Chat, Phone: store.Phone(canon), Why: []string{"you promised"}, Since: p.Time,
			Text: oneLine(messageText(p.Message), todayTextLen), Draft: todayDraftOf(st, canon, true)}
		b.add(todayPromise, canon, row, scorePromise+ageScore(daysSince(p.Time, now)/2))
	}

	// People who have not answered you.
	quiet, err := s.Waiting(ctx, store.WaitFilter{FromMe: true, Since: now.Add(-todayFollowFrom), Until: now.Add(-todayFollowAfter)})
	if err != nil {
		return page, nil, err
	}
	for _, q := range quiet {
		canon := s.Canon(ctx, q.Chat.JID)
		if st.Hidden(canon, q.Last.Time, now) {
			continue
		}
		row := todayRow{Chat: q.Chat.Name, Phone: q.Phone, Why: []string{"no answer to your last message"}, Since: q.Last.Time,
			Text: oneLine(messageText(q.Last), todayTextLen), Draft: todayDraftOf(st, canon, true)}
		b.add(todayFollow, canon, row, scoreFollow+ageScore(daysSince(q.Last.Time, now))/2)
	}

	all := make([]todayRow, 0, len(b.rows))
	for _, r := range b.rows {
		attachSuggestion(r, st)
		r.LinkKinds = classifyLinks(r.Links)
		all = append(all, *r)
		page.Counts[r.Kind]++
	}
	sort.SliceStable(all, func(i, j int) bool {
		a, c := all[i], all[j]
		switch {
		case a.Score != c.Score:
			return a.Score > c.Score
		case a.Since != nil && c.Since != nil && !a.Since.Equal(*c.Since):
			return a.Since.Before(*c.Since)
		}
		return a.JID < c.JID
	})
	page.Total = len(all)
	page.Need = page.Total - page.Counts[todayFollow]
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	page.Rows = all
	return page, events, nil
}

func daysSince(t *time.Time, now time.Time) int {
	if t == nil {
		return 0
	}
	return max(0, int(now.Sub(*t).Hours()/24))
}
