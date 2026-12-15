package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// campaignDrafts is "first-name:text" for each draft of a campaign, in order.
func campaignDrafts(t *testing.T, state, name string) []string {
	t.Helper()
	st, err := drafts.Load(state)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range st.Drafts {
		if d.Campaign == name {
			out = append(out, strings.Fields(d.Chat)[0]+":"+d.Text)
		}
	}
	return out
}

func TestCampaignAdd(t *testing.T) {
	s := outreachStore(t)
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	add := func(o opts, pos ...string) string {
		t.Helper()
		out, err := outreachRun(s, "campaign", o, append([]string{"add"}, pos...)...)
		if err != nil {
			t.Fatalf("campaign add %v %+v: %v", pos, o, err)
		}
		return out
	}

	out := add(opts{text: "Bună {first}! Vii în mai?", tag: "retreat"}, "walk")
	wants(t, "first add", out, "campaign walk: 5 new draft(s), 5 people in it now",
		"draft #1 for Ana Pop Retreat 2025 +40711111111: Bună Ana! Vii în mai?",
		"skipped 1: cold", "wa draft open --next --campaign walk")
	if got := strings.Join(campaignDrafts(t, state, "walk"), "|"); got !=
		"Ana:Bună Ana! Vii în mai?|Bogdan:Bună Bogdan! Vii în mai?|Filip:Bună Filip! Vii în mai?|Hana:Bună Hana! Vii în mai?|Ion:Bună Ion! Vii în mai?" {
		t.Fatalf("walk drafts = %s", got)
	}

	// The same again adds nobody: everyone is in, Eva still cold.
	out = add(opts{text: "Bună {first}! Vii în mai?", tag: "retreat"}, "walk")
	wants(t, "re-run", out, "campaign walk: 0 new draft(s), 5 people in it now", "skipped 5: already in this campaign", "skipped 1: cold")
	if strings.Contains(out, "nothing is sent") {
		t.Fatalf("no new drafts, no next step:\n%s", out)
	}
	// --cold adds Eva, with the round's own text.
	out = add(opts{tag: "retreat", cold: true}, "walk")
	wants(t, "--cold", out, "1 new draft(s), 6 people", "Bună Eva! Vii în mai?")
	// The group's members: Cora is new, Lia has no number.
	out = add(opts{group: "Walk 2027"}, "walk")
	wants(t, "--group", out, "1 new draft(s), 7 people", "Bună Cora!", "skipped 4: already in this campaign", "skipped 1: no number")
	// People by name or number: Cora twice is one person; Gina has no name.
	out = add(opts{}, "walk", "+40716666666", "Cora", "+40 713 333 333")
	wants(t, "persons", out, "0 new draft(s)", "skipped 1: already in this campaign", "skipped 1: no name")
	if _, err := outreachRun(s, "campaign", opts{}, "add", "walk", "Ana Pop", "Walk 2027"); !errors.Is(err, errUsage) || !strings.Contains(err.Error(), "is a group") {
		t.Fatalf("a group as a recipient: %v", err)
	}
	if n := len(campaignDrafts(t, state, "walk")); n != 7 {
		t.Fatalf("walk has %d drafts, want 7", n)
	}
	st, _ := drafts.Load(state)
	c := st.Campaigns["walk"]
	if len(c.People) != 7 || c.People[0] != "40711111111@s.whatsapp.net" || c.Text != "Bună {first}! Vii în mai?" || c.Created.IsZero() {
		t.Fatalf("campaign record = %+v", c)
	}

	// A new round naming one person twice makes one draft; a template
	// names itself on the drafts.
	add(opts{text: "Salut {name}"}, "duo", "Ana Pop", "+40711111111")
	if got := campaignDrafts(t, state, "duo"); len(got) != 1 || got[0] != "Ana:Salut Ana Pop Retreat 2025" {
		t.Fatalf("duo drafts = %v", got)
	}
	outreachDraftTemplate(t, s, "walk", "Hei {first}!")
	add(opts{template: "walk", group: "Walk 2027"}, "tpl")
	st, _ = drafts.Load(state)
	for _, d := range st.Drafts {
		if d.Campaign == "tpl" && (d.Template != "walk" || !strings.HasPrefix(d.Text, "Hei ")) {
			t.Fatalf("template draft = %+v", d)
		}
	}
	if st.Campaigns["tpl"].Template != "walk" {
		t.Fatalf("tpl = %+v", st.Campaigns["tpl"])
	}

	for _, bad := range []struct {
		o   opts
		pos []string
	}{
		{opts{text: "a"}, []string{"none"}},                                     // no recipients named
		{opts{text: "a", tag: "retreat", group: "Walk 2027"}, []string{"none"}}, // two sources
		{opts{text: "a", group: "Walk 2027", not: "x"}, []string{"none"}},       // --not without --tag
		{opts{text: "a", template: "walk", tag: "retreat"}, []string{"none"}},   // text and template
		{opts{tag: "retreat"}, []string{"none"}},                                // a new round needs text
		{opts{text: "a", tag: "retreat"}, []string{"two words"}},                // name needs quotes
		{opts{text: "a", tag: "("}, []string{"none"}},                           // not a pattern
		{opts{text: "  ", tag: "retreat"}, []string{"none"}},                    // empty text
		{opts{text: "a", tag: "retreat"}, nil},                                  // no name
	} {
		_, err := outreachRun(s, "campaign", bad.o, append([]string{"add"}, bad.pos...)...)
		if !errors.Is(err, errUsage) {
			t.Errorf("campaign add %v %+v: %v, want a usage error", bad.pos, bad.o, err)
		}
	}
	if st, _ := drafts.Load(state); st.Campaigns["none"].Name != "" || len(st.Campaigns) != 3 {
		t.Fatalf("a refused add made a campaign: %v", st.Campaigns)
	}
	if _, err := outreachRun(s, "campaign", opts{}, "nope"); !errors.Is(err, errUsage) {
		t.Fatalf("unknown verb: %v", err)
	}
}

// outreachDraftTemplate saves a template through wa template add.
func outreachDraftTemplate(t *testing.T, s *store.Store, name, text string) {
	t.Helper()
	var b bytes.Buffer
	if err := runReply(context.Background(), &b, s, "", "template", []string{"add", name}, opts{text: text}, time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func TestCampaignSameTextGuard(t *testing.T) {
	s := outreachStore(t)
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	// Five people may get one text word for word.
	if _, err := outreachRun(s, "campaign", opts{text: "Salut tuturor", tag: "retreat"}, "add", "flyer"); err != nil {
		t.Fatal(err)
	}
	// A sixth, added later, is one too many: the round counts as a whole.
	_, err := outreachRun(s, "campaign", opts{tag: "retreat", cold: true}, "add", "flyer")
	if err == nil || !strings.Contains(err.Error(), "6 people would get it word for word") || !strings.Contains(err.Error(), "reported and banned") {
		t.Fatalf("sixth person: %v", err)
	}
	if n := len(campaignDrafts(t, state, "flyer")); n != 5 {
		t.Fatalf("a refused add wrote drafts: %d", n)
	}
	if _, err := outreachRun(s, "campaign", opts{tag: "retreat", cold: true, force: true}, "add", "flyer"); err != nil {
		t.Fatalf("--force: %v", err)
	}
	if _, err := outreachRun(s, "campaign", opts{text: "Salut tuturor", tag: "retreat", cold: true}, "add", "flyer2"); err == nil {
		t.Fatal("six at once should be refused")
	}
	for i, text := range []string{"Salut {first}", "Dragă {name}"} {
		out, err := outreachRun(s, "campaign", opts{text: text, tag: "retreat", cold: true}, "add", fmt.Sprint("named", i))
		if err != nil || !strings.Contains(out, "6 new draft(s)") {
			t.Fatalf("%q names each person: %q, %v", text, out, err)
		}
	}
	for _, c := range []struct {
		text          string
		total, adding int
		force, ok     bool
	}{
		{"same", 5, 5, false, true},
		{"same", 6, 1, false, false},
		{"same", 6, 0, false, true}, // nothing new, nothing to refuse
		{"same", 60, 60, true, true},
		{"Hi {first}", 60, 60, false, true},
		{"Hi {name}", 60, 60, false, true},
		{"Hi {First}", 60, 60, false, false},
	} {
		if err := sameTextGuard(c.text, c.total, c.adding, c.force); (err == nil) != c.ok {
			t.Errorf("sameTextGuard(%q, %d, %d, %v) = %v", c.text, c.total, c.adding, c.force, err)
		}
	}
}

func TestPlanCampaign(t *testing.T) {
	in := drafts.Campaign{Name: "walk", People: []string{"in@s.whatsapp.net"}}
	rs := []recipient{
		{JID: "me@s.whatsapp.net", Name: "Me", Phone: "+1", Me: true, Groups: 3, Talked: true},
		{JID: "in@s.whatsapp.net", Name: "In", Phone: "+2", Talked: true},
		{JID: "lid@lid", Name: "Lid", Groups: 1},
		{JID: "anon@s.whatsapp.net", Phone: "+3", Talked: true},
		{JID: "cold@s.whatsapp.net", Name: "Cold One", Phone: "+4"},
		{JID: "talked@s.whatsapp.net", Name: "Talked Once", Phone: "+5", Talked: true},
		{JID: "group@s.whatsapp.net", Name: "Group Mate", Phone: "+6", Groups: 1},
		{JID: "talked@s.whatsapp.net", Name: "Talked Again", Phone: "+5", Talked: true},
	}
	summary := func(made []drafts.Draft, skips []skipped) string {
		var parts []string
		for _, d := range made {
			parts = append(parts, d.ChatJID+"="+d.Text+"/"+d.Campaign+"/"+d.Template)
		}
		for _, s := range skips {
			parts = append(parts, s.JID+" skipped: "+s.Reason)
		}
		return strings.Join(parts, "\n")
	}
	made, skips := planCampaign(in, "walk", "Hi {first}", "tmpl", rs, false)
	want := strings.Join([]string{
		"talked@s.whatsapp.net=Hi Talked/walk/tmpl",
		"group@s.whatsapp.net=Hi Group/walk/tmpl",
		"me@s.whatsapp.net skipped: " + skipYou,
		"in@s.whatsapp.net skipped: " + skipAlready,
		"lid@lid skipped: " + skipNoNumber,
		"anon@s.whatsapp.net skipped: " + skipNoName,
		"cold@s.whatsapp.net skipped: " + skipCold,
	}, "\n")
	if got := summary(made, skips); got != want {
		t.Fatalf("plan =\n%s\nwant\n%s", got, want)
	}
	made, skips = planCampaign(in, "walk", "Hi all", "", rs, true)
	if len(made) != 4 || len(skips) != 3 || made[0].ChatJID != "anon@s.whatsapp.net" || made[1].ChatJID != "cold@s.whatsapp.net" {
		t.Fatalf("--cold and a text without names:\n%s", summary(made, skips))
	}
}

func TestOpenCapCheck(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	state := func(opened ...time.Duration) *drafts.State {
		st := &drafts.State{NextID: 1}
		for _, ago := range opened {
			at := now.Add(-ago)
			st.Add(drafts.Draft{Campaign: "walk"}, now)
			d := &st.Drafts[len(st.Drafts)-1]
			d.Opened, d.Status = &at, drafts.StatusSent
		}
		return st
	}
	hours := func(n int, first time.Duration) []time.Duration {
		var out []time.Duration
		for i := 0; i < n; i++ {
			out = append(out, first+time.Duration(i)*time.Minute)
		}
		return out
	}
	camp, plain := &drafts.Draft{Campaign: "walk"}, &drafts.Draft{}
	for _, c := range []struct {
		name   string
		opened []time.Duration
		d      *drafts.Draft
		force  bool
		want   string // "" is allowed
	}{
		{"24 in a day", hours(24, time.Hour), camp, false, ""},
		{"25 in a day", hours(25, time.Hour), camp, false, "25 campaign drafts were opened in the last 24 hours"},
		{"30 forced earlier", hours(30, time.Hour), camp, false, "30 campaign drafts"},
		{"forced", hours(25, time.Hour), camp, true, ""},
		{"not a campaign draft", hours(25, time.Hour), plain, false, ""},
		{"one is 24h old", append(hours(24, time.Hour), 24*time.Hour), camp, false, ""},
		{"one is 23h59 old", append(hours(24, time.Hour), 24*time.Hour-time.Minute), camp, false, "25 campaign drafts"},
	} {
		err := openCapCheck(state(c.opened...), c.d, now, c.force)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// 25 opened 1h..1h24m ago: the oldest leaves the window in 22h36m. With
	// 30, the sixth oldest must leave first.
	err := openCapCheck(state(hours(25, time.Hour)...), camp, now, false)
	if frees := now.Add(-time.Hour - 24*time.Minute + 24*time.Hour).Local().Format("2006-01-02 15:04"); err == nil || !strings.Contains(err.Error(), "next one can open at "+frees) {
		t.Fatalf("25: %v, want it free at %s", err, frees)
	}
	err = openCapCheck(state(hours(30, time.Hour)...), camp, now, false)
	if frees := now.Add(-time.Hour - 24*time.Minute + 24*time.Hour).Local().Format("2006-01-02 15:04"); err == nil || !strings.Contains(err.Error(), "next one can open at "+frees) {
		t.Fatalf("30: %v, want it free at %s", err, frees)
	}
}

func TestDraftOpenCampaign(t *testing.T) {
	s := outreachStore(t)
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	var opened []string
	old := deliverDraft
	deliverDraft = func(ctx context.Context, tg target, text string) (string, error) {
		opened = append(opened, tg.Phone+" "+text)
		return "typed in", nil
	}
	t.Cleanup(func() { deliverDraft = old })
	open := func(o opts, pos ...string) (string, error) {
		var b bytes.Buffer
		err := runReply(context.Background(), &b, s, "", "draft", append([]string{"open"}, pos...), o, time.Time{})
		return b.String(), err
	}

	if _, err := outreachRun(s, "campaign", opts{text: "Bună {first}!", tag: "retreat"}, "add", "walk"); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := runReply(context.Background(), &b, s, "", "draft", []string{"add", "Cora"}, opts{text: "Salut"}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	// #1-#5 are walk's (Ana, Bogdan, Filip, Hana, Ion), #6 is Cora's own.
	// 24 more campaign drafts were opened in the last day.
	now := time.Now()
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		for i := 0; i < 24; i++ {
			at := now.Add(-time.Hour - time.Duration(i)*time.Minute)
			d := st.Add(drafts.Draft{ChatJID: fmt.Sprintf("4079%07d@s.whatsapp.net", i), Phone: "+1", Campaign: "old"}, now)
			x, _ := st.Find(d.ID)
			x.Status, x.Opened = drafts.StatusSent, &at
		}
		st.Campaigns["old"] = drafts.Campaign{Name: "old"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// The 25th opens; it is Ana's, the oldest of walk.
	out, err := open(opts{next: true, campaign: "walk"})
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "25th", out, "draft #1: typed in", "4 more in campaign walk: wa draft open --next --campaign walk")
	if len(opened) != 1 || opened[0] != "+40711111111 Bună Ana!" {
		t.Fatalf("opened = %v", opened)
	}
	// The 26th is refused, by --next or by number; --print still prints.
	if _, err := open(opts{next: true, campaign: "walk"}); err == nil || !strings.Contains(err.Error(), "25 campaign drafts were opened") {
		t.Fatalf("26th: %v", err)
	}
	if _, err := open(opts{}, "3"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("26th by number: %v", err)
	}
	if out, err := open(opts{next: true, campaign: "walk", print: true}); err != nil || !strings.HasPrefix(out, "whatsapp://send?phone=40712222222") {
		t.Fatalf("--print under the cap = %q, %v", out, err)
	}
	// A draft outside campaigns is not capped; --force goes past the cap.
	if _, err := open(opts{}, "6"); err != nil {
		t.Fatalf("Cora's own draft: %v", err)
	}
	if _, err := open(opts{next: true, campaign: "walk", force: true}); err != nil {
		t.Fatalf("--force: %v", err)
	}
	if want := "+40711111111 Bună Ana!|+40713333333 Salut|+40712222222 Bună Bogdan!"; strings.Join(opened, "|") != want {
		t.Fatalf("opened = %v, want %s", opened, want)
	}
	st, _ := drafts.Load(state)
	for id, want := range map[int]drafts.Status{1: drafts.StatusOpened, 2: drafts.StatusOpened, 3: drafts.StatusDraft, 6: drafts.StatusOpened} {
		if d, _ := st.Find(id); d.Status != want || (want == drafts.StatusOpened) != (d.Opened != nil) {
			t.Errorf("draft #%d = %s opened %v, want %s", id, d.Status, d.Opened, want)
		}
	}

	if _, err := open(opts{next: true, campaign: "nope"}); err == nil || !strings.Contains(err.Error(), "no campaign") {
		t.Fatalf("unknown campaign: %v", err)
	}
	if _, err := open(opts{campaign: "old", force: true}, "3"); err == nil || !strings.Contains(err.Error(), "not in campaign old") {
		t.Fatalf("a draft of another campaign: %v", err)
	}
	if out, err := open(opts{next: true, campaign: "old"}); err != nil || !strings.Contains(out, "no draft waits to be opened in campaign old") {
		t.Fatalf("nothing left = %q, %v", out, err)
	}
}

func TestCampaignLsShowDrop(t *testing.T) {
	s := outreachStore(t)
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	if out, err := outreachRun(s, "campaign", opts{}, "ls"); err != nil || !strings.Contains(out, "no campaigns yet") {
		t.Fatalf("empty ls = %q, %v", out, err)
	}
	if out, err := outreachRun(s, "campaign", opts{json: true}, "ls"); err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("empty ls --json = %q, %v", out, err)
	}
	for _, a := range []struct {
		o    opts
		name string
	}{{opts{text: "Bună {first}!", tag: "retreat", cold: true}, "walk"}, {opts{group: "Walk 2027"}, "walk"}, {opts{text: "Hei {first}", tag: "Ana Pop"}, "duo"}} {
		if _, err := outreachRun(s, "campaign", a.o, "add", a.name); err != nil {
			t.Fatal(err)
		}
	}
	// walk: #1 Ana, #2 Bogdan, #3 Eva, #4 Filip, #5 Hana, #6 Ion, #7 Cora; duo: #8 Ana.
	at := func(d, h int) *time.Time { t := time.Date(2026, 11, d, h, 0, 0, 0, time.UTC); return &t }
	hourAgo := time.Now().Add(-time.Hour)
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		set := func(id int, status drafts.Status, opened, sent *time.Time) {
			d, _ := st.Find(id)
			d.Status, d.Opened, d.Sent = status, opened, sent
		}
		set(1, drafts.StatusSent, at(17, 9), at(17, 10))  // Ana wrote on the 18th: answered
		set(2, drafts.StatusSent, at(19, 9), at(19, 10))  // Bogdan never wrote: no answer
		set(4, drafts.StatusOpened, &hourAgo, nil)        // Filip: opened, not seen sent
		set(5, drafts.StatusReplied, at(9, 9), at(9, 10)) // Hana: other words, no answer
		set(6, drafts.StatusDropped, nil, nil)            // Ion
		set(8, drafts.StatusSent, at(18, 12), at(18, 13)) // Ana in duo: after her message, no answer
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	out, err := outreachRun(s, "campaign", opts{json: true}, "ls")
	if err != nil {
		t.Fatal(err)
	}
	var fs []funnel
	if err := json.Unmarshal([]byte(out), &fs); err != nil {
		t.Fatal(err)
	}
	if len(fs) != 2 {
		t.Fatalf("ls = %+v", fs)
	}
	for i, want := range []funnel{
		{Name: "walk", People: 7, ToOpen: 2, Opened: 1, Sent: 2, OtherWords: 1, Answered: 1, NoAnswer: 2, Dropped: 1},
		{Name: "duo", People: 1, Sent: 1, NoAnswer: 1},
	} {
		got := fs[i]
		got.Created = time.Time{}
		if got != want {
			t.Errorf("funnel %d = %+v\nwant %+v", i, got, want)
		}
	}
	out, err = outreachRun(s, "campaign", opts{}, "ls")
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "ls", out, "NO ANSWER 3D+", "walk", "duo", "1 draft(s) opened but not seen sent: if you sent them, run wa refresh && wa draft sync first")

	out, err = outreachRun(s, "campaign", opts{json: true}, "show", "walk")
	if err != nil {
		t.Fatal(err)
	}
	var shown struct {
		People []progressRow `json:"people"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatal(err)
	}
	rows := shown.People
	if len(rows) != 7 || rows[0].Answered == nil || !rows[0].Answered.Equal(*at(18, 12)) || rows[0].Waiting != nil {
		t.Fatalf("Ana in walk = %+v", rows[0])
	}
	if rows[1].Answered != nil || rows[1].Waiting == nil || *rows[1].Waiting != int(time.Since(*at(19, 10)).Hours()/24) {
		t.Fatalf("Bogdan in walk = %+v", rows[1])
	}
	if rows[3].Status != drafts.StatusOpened || rows[3].Sent != nil || rows[3].Waiting != nil {
		t.Fatalf("Filip in walk = %+v", rows[3])
	}
	out, err = outreachRun(s, "campaign", opts{}, "show", "walk")
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "show", out, "campaign walk, made ", "7 people: 2 to open, 1 opened, 2 sent, 1 in other words; 1 answered, 2 no answer after 3 days; 1 dropped",
		"DAYS WAITING", "Ana Pop Retreat 2025", "wa refresh && wa draft sync")
	if _, err := outreachRun(s, "campaign", opts{}, "show", "nope"); err == nil {
		t.Fatal("show of an unknown campaign should fail")
	}

	out, err = outreachRun(s, "campaign", opts{}, "drop", "walk")
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "drop", out, "campaign walk: 3 draft(s) not sent dropped, 3 sent kept")
	st, _ := drafts.Load(state)
	for id, want := range map[int]drafts.Status{1: drafts.StatusSent, 2: drafts.StatusSent, 3: drafts.StatusDropped, 4: drafts.StatusDropped,
		5: drafts.StatusReplied, 6: drafts.StatusDropped, 7: drafts.StatusDropped, 8: drafts.StatusSent} {
		if d, _ := st.Find(id); d.Status != want {
			t.Errorf("after drop, #%d is %s, want %s", id, d.Status, want)
		}
	}
	if len(st.Campaigns["walk"].People) != 7 {
		t.Fatalf("drop must keep the record: %+v", st.Campaigns["walk"])
	}
	if _, err := outreachRun(s, "campaign", opts{}, "drop", "nope"); err == nil {
		t.Fatal("dropping an unknown campaign should fail")
	}
	for _, bad := range [][]string{nil, {"ls", "x"}, {"show"}, {"drop"}, {"add"}} {
		if _, err := outreachRun(s, "campaign", opts{}, bad...); !errors.Is(err, errUsage) {
			t.Errorf("campaign %v: %v, want a usage error", bad, err)
		}
	}
}
