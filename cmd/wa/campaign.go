package main

// wa campaign: a round of outreach. One draft each for the people a tag, a
// group or a list names, made from one text with their names filled in.
// You open them one at a time (wa draft open --next --campaign NAME), read
// each in WhatsApp and press Send yourself, at most openCap a day. Nothing
// here sends.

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
	commands["campaign"] = command{
		usage: "  wa campaign add NAME (--text T|- | --template T)\n" +
			"             (--tag P [--not P] | --group G | --requests G | PERSON...) [--cold] [--force]\n" +
			"                                  a round of outreach: one draft per person,\n" +
			"                                  {first} and {name} filled in; skips you,\n" +
			"                                  people already in it and people you never\n" +
			"                                  wrote with nor share a group with (--cold);\n" +
			"                                  --requests G: those waiting to be let into G\n" +
			"                                  (they wrote first, so never cold)\n" +
			"  wa campaign ls                  each round: to open, opened, sent, answered,\n" +
			"                                  no answer after 3 days, dropped\n" +
			"  wa campaign show NAME           one line per person of the round\n" +
			"  wa campaign drop NAME           drop its drafts not sent yet, keep the rest\n" +
			"  wa draft open --next --campaign NAME [--force]\n" +
			"                                  the round's next draft; at most 25 a day\n",
		run: runCampaign,
	}
}

const (
	// openCap is how many campaign drafts wa types into WhatsApp in 24
	// hours before it wants --force: many new chats in one day is what
	// gets an account reported and banned.
	openCap = 25
	// sameTextMax is how many people may get one text word for word (no
	// {first} or {name} in it) before wa wants --force.
	sameTextMax = 5
	// quietAfter is how long a silence after your message must last to
	// count as no answer.
	quietAfter = 3 * 24 * time.Hour
)

// campaignNameRE is a name that needs no quotes on the command line.
var campaignNameRE = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]*$`)

// deliverDraft is deliver; tests replace it, so that no test opens WhatsApp.
var deliverDraft = deliver

// Why campaign add leaves someone out.
const (
	skipYou      = "you"
	skipAlready  = "already in this campaign"
	skipNoNumber = "no number, so no link opens their chat"
	skipNoName   = "no name for {first} or {name}"
	skipCold     = "cold: never a direct message and no shared group (--cold adds them)"
	// Only --requests: people waiting to be let in who are no longer new.
	skipWritten = "you wrote to them or they wrote back already (wa requests)"
	skipDrafted = "a draft for them waits already (wa draft ls)"
	skipDone    = "marked done (wa requests --all)"
)

var skipOrder = []string{skipYou, skipAlready, skipWritten, skipDrafted, skipDone, skipNoNumber, skipNoName, skipCold}

// recipient is someone a campaign may write to.
type recipient struct {
	JID    string // canonical: the number JID when it is known
	Name   string
	Phone  string
	Me     bool
	Groups int64 // groups you share
	Talked bool  // a direct message either way, ever
	// Asked is that they asked to join a group of yours: they reached out
	// first, so a message from you is an answer, not a cold one.
	Asked bool
	// Reason, when set, leaves them out whatever else is true.
	Reason string
}

// skipped is someone campaign add left out, and why.
type skipped struct {
	JID    string `json:"jid"`
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason"`
}

func runCampaign(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, since, until time.Time) error {
	statePath := drafts.DefaultPath()
	now := time.Now()
	if len(pos) == 0 {
		return fmt.Errorf("%w: wa campaign add|ls|show|drop", errUsage)
	}
	verb, args := pos[0], pos[1:]
	switch verb {
	case "add":
		if len(args) == 0 {
			return fmt.Errorf("%w: %s", errUsage, addUsage)
		}
		return campaignAdd(ctx, w, s, statePath, args[0], args[1:], now, o, since)
	case "ls", "list":
		if len(args) != 0 {
			return fmt.Errorf("%w: wa campaign ls [--json]", errUsage)
		}
		return campaignLs(ctx, w, s, statePath, now, o)
	case "show":
		if len(args) != 1 {
			return fmt.Errorf("%w: wa campaign show NAME [--json]", errUsage)
		}
		return campaignShow(ctx, w, s, statePath, args[0], now, o)
	case "drop":
		if len(args) != 1 {
			return fmt.Errorf("%w: wa campaign drop NAME", errUsage)
		}
		return campaignDrop(w, statePath, args[0], now, o)
	}
	return fmt.Errorf("%w: wa campaign add|ls|show|drop, not %q", errUsage, verb)
}

const addUsage = "wa campaign add NAME (--text T|- | --template T) (--tag P [--not P] | --group G | --requests G | PERSON...) [--cold] [--force]"

func campaignAdd(ctx context.Context, w io.Writer, s *store.Store, statePath, name string, persons []string, now time.Time, o opts, since time.Time) error {
	if !campaignNameRE.MatchString(name) {
		return fmt.Errorf("%w: campaign name %q: letters, digits, '.', '_' and '-' only, so it needs no quotes", errUsage, name)
	}
	sources := 0
	for _, on := range []bool{o.tag != "", o.group != "", o.requests != "", len(persons) > 0} {
		if on {
			sources++
		}
	}
	if sources != 1 {
		return fmt.Errorf("%w: give one of --tag P, --group G, --requests G or PERSON...: %s", errUsage, addUsage)
	}
	if o.not != "" && o.tag == "" {
		return fmt.Errorf("%w: --not goes with --tag", errUsage)
	}
	if o.text != "" && o.template != "" {
		return fmt.Errorf("%w: --text or --template, not both", errUsage)
	}
	text, err := readText(o.text)
	if err != nil {
		return err
	}
	if o.text != "" && strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: the text is empty", errUsage)
	}
	if o.since == "" {
		since = now.AddDate(0, 0, -30)
	}
	rs, err := recipients(ctx, s, persons, o, since, statePath, now)
	if err != nil {
		return err
	}
	var made []drafts.Draft
	var skips []skipped
	var c drafts.Campaign
	if _, err := drafts.Update(statePath, func(st *drafts.State) error {
		var exists bool
		c, exists = st.Campaigns[name]
		body, tmpl := text, o.template
		switch {
		case o.template != "":
			var ok bool
			if body, ok = st.Templates[o.template]; !ok {
				return fmt.Errorf("no template %q (wa template ls)", o.template)
			}
		case body == "" && exists:
			body, tmpl = c.Text, c.Template // a re-run keeps the round's text
		case body == "":
			return fmt.Errorf("%w: a new campaign needs its text: --text T, --text - or --template NAME", errUsage)
		}
		made, skips = planCampaign(c, name, body, tmpl, rs, o.cold)
		if err := sameTextGuard(body, len(c.People)+len(made), len(made), o.force); err != nil {
			return err
		}
		if len(made) == 0 {
			return nil
		}
		if !exists {
			c = drafts.Campaign{Name: name, Created: now}
		}
		c.Text, c.Template = body, tmpl
		for i := range made {
			made[i] = st.Add(made[i], now)
			c.People = append(c.People, made[i].ChatJID)
		}
		if st.Campaigns == nil {
			st.Campaigns = map[string]drafts.Campaign{}
		}
		st.Campaigns[name] = c
		return nil
	}); err != nil {
		return err
	}
	next := "wa draft open --next --campaign " + name
	if o.json {
		return writeJSON(w, map[string]any{"campaign": name, "people": len(c.People), "drafts": made, "skipped": skips, "next": next})
	}
	fmt.Fprintf(w, "campaign %s: %d new draft(s), %s in it now\n", name, len(made), people(len(c.People)))
	for i, d := range made {
		if i == 10 {
			fmt.Fprintf(w, "  ... and %d more (wa campaign show %s)\n", len(made)-i, name)
			break
		}
		fmt.Fprintf(w, "  draft #%d for %s %s: %s\n", d.ID, d.Chat, d.Phone, oneLine(d.Text, 60))
	}
	counts := map[string]int{}
	for _, sk := range skips {
		counts[sk.Reason]++
	}
	for _, r := range skipOrder {
		if n := counts[r]; n > 0 {
			fmt.Fprintf(w, "skipped %d: %s\n", n, r)
		}
	}
	if len(made) > 0 {
		fmt.Fprintf(w, "nothing is sent: `%s` types the next one into WhatsApp and you press Send (at most %d a day)\n", next, openCap)
	}
	return nil
}

// recipients are the people --tag, --group or the PERSON arguments name, in
// that order, with what campaign add needs to know about each.
func recipients(ctx context.Context, s *store.Store, persons []string, o opts, since time.Time, statePath string, now time.Time) ([]recipient, error) {
	ps, err := s.People(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	groups := map[string]int64{}
	for _, p := range ps {
		groups[p.JID] = p.CommonGroups
	}
	ds, err := s.Directs(ctx)
	if err != nil {
		return nil, err
	}
	me := s.Me()
	var rs []recipient
	add := func(jid, name, phone string, isMe bool) {
		d := ds[jid]
		rs = append(rs, recipient{JID: jid, Name: name, Phone: phone, Me: isMe || (me != "" && jid == me),
			Groups: groups[jid], Talked: d.Mine != nil || d.Theirs != nil})
	}
	if o.requests != "" {
		g, err := s.FindChat(ctx, o.requests, store.KindGroup)
		if err != nil {
			return nil, err
		}
		st, err := drafts.Load(statePath)
		if err != nil {
			return nil, err
		}
		reqs, _, err := requestRows(ctx, s, st, store.RequestFilter{ChatID: g.ID, Since: since}, now, true)
		if err != nil {
			return nil, err
		}
		// Only the new ones get a draft: not someone you wrote to, who wrote
		// back, who has a draft or whom you marked done.
		for _, r := range reqs {
			add(r.JID, r.Name, r.Phone, false)
			x := &rs[len(rs)-1]
			x.Asked = true
			switch {
			case r.Done:
				x.Reason = skipDone
			case r.State == stateAsked || r.State == stateAnswered:
				x.Reason = skipWritten
			case r.State == stateDrafted || r.State == stateOpened:
				x.Reason = skipDrafted
			}
		}
		return rs, nil
	}
	switch {
	case o.tag != "":
		re, err := tagRE("--tag", o.tag)
		if err != nil {
			return nil, err
		}
		not, err := tagRE("--not", o.not)
		if err != nil {
			return nil, err
		}
		tagged, err := s.Tagged(ctx, re, not)
		if err != nil {
			return nil, err
		}
		for _, p := range tagged {
			add(p.JID, p.Name, p.Phone, false)
		}
	case o.group != "":
		g, err := s.FindChat(ctx, o.group, store.KindGroup)
		if err != nil {
			return nil, err
		}
		ms, err := s.Members(ctx, g, false)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			add(s.Canon(ctx, m.JID), m.Name, m.Phone, m.Me)
		}
	default:
		for _, q := range persons {
			t, err := resolveTarget(ctx, s, q)
			if err != nil {
				return nil, err
			}
			if t.Kind != store.KindPerson {
				return nil, fmt.Errorf("%w: %q is a %s: a campaign writes to people one by one (--group drafts for each member)", errUsage, q, t.Kind)
			}
			add(t.JID, t.Name, t.Phone, false)
		}
	}
	return rs, nil
}

// planCampaign is the drafts campaign add makes, one per person not left
// out, and who is left out and why. Someone named twice counts once.
func planCampaign(c drafts.Campaign, name, text, tmpl string, rs []recipient, cold bool) ([]drafts.Draft, []skipped) {
	var made []drafts.Draft
	var skips []skipped
	seen := map[string]bool{}
	for _, r := range rs {
		if seen[r.JID] {
			continue
		}
		seen[r.JID] = true
		body, ok := drafts.Fill(text, r.Name)
		reason := ""
		switch {
		case r.Me:
			reason = skipYou
		case c.Has(r.JID):
			reason = skipAlready
		case r.Reason != "":
			reason = r.Reason
		case r.Phone == "" && !r.Asked: // a requester's draft goes to the clipboard
			reason = skipNoNumber
		case !ok:
			reason = skipNoName
		case !cold && !r.Talked && r.Groups == 0 && !r.Asked:
			reason = skipCold
		}
		if reason != "" {
			skips = append(skips, skipped{JID: r.JID, Name: r.Name, Reason: reason})
			continue
		}
		made = append(made, drafts.Draft{ChatJID: r.JID, Chat: firstNonEmpty(r.Name, r.Phone, r.JID), Phone: r.Phone,
			Text: body, Template: tmpl, Campaign: name})
	}
	return made, skips
}

// sameTextGuard refuses to give one text, word for word, to more than
// sameTextMax people of a campaign (the ones in it already count) unless
// forced.
func sameTextGuard(text string, total, adding int, force bool) error {
	if force || adding == 0 || total <= sameTextMax || strings.Contains(text, "{first}") || strings.Contains(text, "{name}") {
		return nil
	}
	return fmt.Errorf("the text has neither {first} nor {name}, so %d people would get it word for word: "+
		"the same text to many people is what gets WhatsApp accounts reported and banned, even when you press Send "+
		"yourself each time. Put {first} in it, or use --force", total)
}

// openCapCheck refuses to type a campaign draft into WhatsApp once openCap
// campaign drafts were opened in the last 24 hours, unless forced, and says
// when the next one may open. Drafts outside campaigns are not counted.
func openCapCheck(st *drafts.State, d *drafts.Draft, now time.Time, force bool) error {
	if d.Campaign == "" || force {
		return nil
	}
	opens := st.CampaignOpens(now.Add(-24 * time.Hour))
	if len(opens) < openCap {
		return nil
	}
	frees := opens[len(opens)-openCap].Add(24 * time.Hour)
	return fmt.Errorf("%d campaign drafts were opened in the last 24 hours and wa opens at most %d a day: "+
		"many new chats in one day is what gets a WhatsApp account reported and banned. "+
		"The next one can open at %s; --force opens it now", len(opens), openCap, frees.Local().Format("2006-01-02 15:04"))
}

// campaignLeft says how many drafts of d's campaign wait after d, and how
// to open the next one.
func campaignLeft(w io.Writer, st *drafts.State, d *drafts.Draft) {
	if d.Campaign == "" {
		return
	}
	n := 0
	for _, x := range st.Drafts {
		if x.Campaign == d.Campaign && x.Status == drafts.StatusDraft && x.ID != d.ID {
			n++
		}
	}
	if n > 0 {
		fmt.Fprintf(w, "%d more in campaign %s: wa draft open --next --campaign %s\n", n, d.Campaign, d.Campaign)
	}
}

// progressRow is where one person of a campaign stands.
type progressRow struct {
	Name     string        `json:"name"`
	Phone    string        `json:"phone,omitempty"`
	JID      string        `json:"jid"`
	Draft    int           `json:"draft,omitempty"`
	Status   drafts.Status `json:"status"`
	Opened   *time.Time    `json:"opened,omitempty"`
	Sent     *time.Time    `json:"sent,omitempty"`
	Answered *time.Time    `json:"answered,omitempty"` // their first message after yours
	Waiting  *int          `json:"days_waiting,omitempty"`
}

// progress is the people of a campaign in the order they were added, each
// with their draft and, once you wrote (sent or in other words), whether
// they wrote back in a direct chat.
func progress(ctx context.Context, s *store.Store, st *drafts.State, c drafts.Campaign, now time.Time) ([]progressRow, error) {
	latest := map[string]drafts.Draft{}
	for _, d := range st.Drafts {
		if d.Campaign == c.Name {
			latest[d.ChatJID] = d
		}
	}
	rows := make([]progressRow, 0, len(c.People))
	for _, jid := range c.People {
		d, ok := latest[jid]
		if !ok {
			rows = append(rows, progressRow{JID: jid, Name: s.NameOf(ctx, jid), Phone: store.Phone(jid), Status: "-"})
			continue
		}
		r := progressRow{Name: d.Chat, Phone: d.Phone, JID: jid, Draft: d.ID, Status: d.Status, Opened: d.Opened}
		if d.Sent != nil && (d.Status == drafts.StatusSent || d.Status == drafts.StatusReplied) {
			r.Sent = d.Sent
			a, err := s.FirstFrom(ctx, jid, *d.Sent)
			if err != nil {
				return nil, err
			}
			r.Answered = a
			if a == nil {
				days := int(now.Sub(*d.Sent).Hours() / 24)
				r.Waiting = &days
			}
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// funnel counts a campaign's people by how far each got.
type funnel struct {
	Name       string    `json:"name"`
	Created    time.Time `json:"created"`
	People     int       `json:"people"`
	ToOpen     int       `json:"to_open"`      // drafts not opened yet
	Opened     int       `json:"opened"`       // typed into WhatsApp, not seen sent
	Sent       int       `json:"sent"`         // sent as written
	OtherWords int       `json:"other_words"`  // you wrote something else after opening it
	Answered   int       `json:"answered"`     // they wrote after your message
	NoAnswer   int       `json:"no_answer_3d"` // no answer 3 days or more after it
	Dropped    int       `json:"dropped"`
}

func funnelOf(c drafts.Campaign, rows []progressRow, now time.Time) funnel {
	f := funnel{Name: c.Name, Created: c.Created, People: len(rows)}
	for _, r := range rows {
		switch r.Status {
		case drafts.StatusDraft:
			f.ToOpen++
		case drafts.StatusOpened:
			f.Opened++
		case drafts.StatusSent:
			f.Sent++
		case drafts.StatusReplied:
			f.OtherWords++
		case drafts.StatusDropped:
			f.Dropped++
		}
		switch {
		case r.Answered != nil:
			f.Answered++
		case r.Sent != nil && now.Sub(*r.Sent) >= quietAfter:
			f.NoAnswer++
		}
	}
	return f
}

// syncNote asks for wa draft sync when drafts were opened and not seen sent.
func syncNote(w io.Writer, opened int) {
	if opened > 0 {
		fmt.Fprintf(w, "%d draft(s) opened but not seen sent: if you sent them, run wa refresh && wa draft sync first\n", opened)
	}
}

func campaignLs(ctx context.Context, w io.Writer, s *store.Store, statePath string, now time.Time, o opts) error {
	st, err := drafts.Load(statePath)
	if err != nil {
		return err
	}
	cs := make([]drafts.Campaign, 0, len(st.Campaigns))
	for _, c := range st.Campaigns {
		cs = append(cs, c)
	}
	sort.Slice(cs, func(i, j int) bool {
		if !cs[i].Created.Equal(cs[j].Created) {
			return cs[i].Created.Before(cs[j].Created)
		}
		return cs[i].Name < cs[j].Name
	})
	fs := make([]funnel, 0, len(cs))
	opened := 0
	for _, c := range cs {
		rows, err := progress(ctx, s, st, c, now)
		if err != nil {
			return err
		}
		f := funnelOf(c, rows, now)
		opened += f.Opened
		fs = append(fs, f)
	}
	if o.json {
		return writeJSON(w, fs)
	}
	if len(fs) == 0 {
		fmt.Fprintln(w, `no campaigns yet: wa campaign add NAME --text "Bună {first}! ..." --tag PATTERN`)
		return nil
	}
	err = table(w, []string{"NAME", "MADE", "PEOPLE", "TO OPEN", "OPENED", "SENT", "OTHER WORDS", "ANSWERED", "NO ANSWER 3D+", "DROPPED"}, len(fs), func(i int) []string {
		f := fs[i]
		return []string{f.Name, date(&f.Created), itoa(int64(f.People)), itoa(int64(f.ToOpen)), itoa(int64(f.Opened)), itoa(int64(f.Sent)),
			itoa(int64(f.OtherWords)), itoa(int64(f.Answered)), itoa(int64(f.NoAnswer)), itoa(int64(f.Dropped))}
	})
	syncNote(w, opened)
	return err
}

func campaignShow(ctx context.Context, w io.Writer, s *store.Store, statePath, name string, now time.Time, o opts) error {
	st, err := drafts.Load(statePath)
	if err != nil {
		return err
	}
	c, ok := st.Campaigns[name]
	if !ok {
		return fmt.Errorf("no campaign %q (wa campaign ls)", name)
	}
	rows, err := progress(ctx, s, st, c, now)
	if err != nil {
		return err
	}
	f := funnelOf(c, rows, now)
	if o.json {
		return writeJSON(w, map[string]any{"campaign": c, "funnel": f, "people": rows})
	}
	fmt.Fprintf(w, "campaign %s, made %s, %s: %d to open, %d opened, %d sent, %d in other words; %d answered, %d no answer after 3 days; %d dropped\n",
		c.Name, date(&c.Created), people(f.People), f.ToOpen, f.Opened, f.Sent, f.OtherWords, f.Answered, f.NoAnswer, f.Dropped)
	err = table(w, []string{"NAME", "PHONE", "DRAFT", "STATUS", "OPENED", "SENT", "ANSWERED", "DAYS WAITING"}, len(rows), func(i int) []string {
		r := rows[i]
		dr, days := "", ""
		if r.Draft > 0 {
			dr = fmt.Sprintf("#%d", r.Draft)
		}
		if r.Waiting != nil {
			days = fmt.Sprint(*r.Waiting)
		}
		return []string{firstNonEmpty(r.Name, r.JID), r.Phone, dr, string(r.Status), datetime(r.Opened), datetime(r.Sent), datetime(r.Answered), days}
	})
	syncNote(w, f.Opened)
	return err
}

func campaignDrop(w io.Writer, statePath, name string, now time.Time, o opts) error {
	var dropped, kept int
	if _, err := drafts.Update(statePath, func(st *drafts.State) error {
		if _, ok := st.Campaigns[name]; !ok {
			return fmt.Errorf("no campaign %q (wa campaign ls)", name)
		}
		for i := range st.Drafts {
			d := &st.Drafts[i]
			switch {
			case d.Campaign != name:
			case d.Open():
				d.Status, d.Updated = drafts.StatusDropped, now
				dropped++
			case d.Status == drafts.StatusSent || d.Status == drafts.StatusReplied:
				kept++
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if o.json {
		return writeJSON(w, map[string]any{"campaign": name, "dropped": dropped, "sent_kept": kept})
	}
	fmt.Fprintf(w, "campaign %s: %d draft(s) not sent dropped, %d sent kept; the campaign stays (wa campaign show %s)\n", name, dropped, kept, name)
	return nil
}
