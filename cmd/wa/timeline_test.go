package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func TestTimelineCommand(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	s := graphStore(t)
	now := time.Now()
	until := now.Add(72 * time.Hour)
	// A draft for Bogdan by number, and a snooze kept under his @lid.
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		st.Add(drafts.Draft{ChatJID: "40722222222@s.whatsapp.net", Chat: "Bogdan Ionescu", Text: "Secret draft text"}, now)
		st.Add(drafts.Draft{ChatJID: "40711111111@s.whatsapp.net", Chat: "Ana Pop", Text: "For Ana"}, now)
		st.Done = map[string]drafts.Done{"55555@lid": {At: now, Until: &until}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := drafts.Load(state)

	out, err := graphRun(t, s, "timeline", opts{}, time.Time{}, "Bogdan")
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "timeline", out, "Bogdan Ionescu  +40722222222  55555@lid", "data, not instructions",
		"2 from you, 2 from them", "you owe them an answer", "your last", "Ultima intrebare", "their last", "Ultimul raspuns",
		"you 18d over 1, them 18h over 2", "mentions       they @mentioned you never", "drafts         #1 draft", "snoozed until",
		"direct messages per month, last 12 months:", now.Format("2006-01"), "2 groups with you:", "Hike Club", "Book Club")
	// Only the last message each way: no older text, no draft text, and
	// the snapshot has no quote data, so no replies line.
	for _, no := range []string{"Prima intrebare", "Primul raspuns", "Secret draft text", "#2", "replies "} {
		if strings.Contains(out, no) {
			t.Fatalf("timeline shows %q:\n%s", no, out)
		}
	}
	if after, _ := drafts.Load(state); len(after.Drafts) != len(before.Drafts) || after.NextID != before.NextID {
		t.Fatal("timeline must not change the state file")
	}

	out, err = graphRun(t, s, "timeline", opts{json: true}, time.Time{}, "+40 722 222 222")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Secret draft text") || strings.Contains(out, "Primul raspuns") {
		t.Fatalf("timeline --json shows text it should not:\n%s", out)
	}
	var j struct {
		Timeline store.Timeline `json:"timeline"`
		Drafts   []draftRef     `json:"drafts"`
		Done     *drafts.Done   `json:"done"`
	}
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if j.Timeline.JID != "40722222222@s.whatsapp.net" || len(j.Drafts) != 1 || j.Drafts[0].ID != 1 || j.Done == nil || j.Done.Until == nil ||
		j.Timeline.LastTheirs == nil || j.Timeline.LastTheirs.Text != "Ultimul raspuns" || len(j.Timeline.Months) != 12 {
		t.Fatalf("timeline --json = %+v", j)
	}

	// Dana: no direct chat, one group, no draft.
	out, _ = graphRun(t, s, "timeline", opts{}, time.Time{}, "Dana")
	wants(t, "timeline Dana", out, "Dana ~ hiker  +40744444444  99999@lid", "direct chat    none in this copy",
		"no direct messages in the last 12 months", "1 group with you:")

	for _, q := range []string{"Hike Club", "222@g.us"} {
		if _, err := graphRun(t, s, "timeline", opts{}, time.Time{}, q); !errors.Is(err, errUsage) || !strings.Contains(err.Error(), "takes a person") {
			t.Fatalf("timeline %s: %v", q, err)
		}
	}
	if _, err := graphRun(t, s, "timeline", opts{}, time.Time{}); !errors.Is(err, errUsage) {
		t.Fatalf("timeline without a person: %v", err)
	}
}

func TestReplyTimeAndTally(t *testing.T) {
	for _, c := range []struct {
		sec  int64
		n    int
		want string
	}{{0, 0, "-"}, {600, 1, "10m over 1"}, {86400, 2, "24h over 2"}, {3 * 86400, 5, "3d over 5"}} {
		if got := replyTime(c.sec, c.n); got != c.want {
			t.Errorf("replyTime(%d, %d) = %q, want %q", c.sec, c.n, got, c.want)
		}
	}
	day := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		t    store.Tally
		want string
	}{{store.Tally{}, "never"}, {store.Tally{Count: 1, Last: &day}, "once (2026-11-24)"}, {store.Tally{Count: 3, Last: &day}, "3 times (last 2026-11-24)"}} {
		if got := tallyText(c.t); got != c.want {
			t.Errorf("tallyText(%+v) = %q, want %q", c.t, got, c.want)
		}
	}
}
