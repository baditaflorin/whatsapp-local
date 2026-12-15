package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// wa draft opened ID: the page's record that a draft's link was clicked. It
// changes the state file and nothing else.
func TestDraftOpened(t *testing.T) {
	s, dir := replyStore(t)
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	c := cli{t, s, dir, state}
	c.must("draft", opts{text: "Salut"}, "add", "Ana Pop") // #1
	c.must("draft", opts{text: "Bună"}, "add", "Popescu")  // #2
	c.must("draft", opts{text: "Hei"}, "add", "Dana")      // #3
	c.must("draft", opts{text: "Pa"}, "add", "111@g.us")   // #4, a group
	c.must("draft", opts{text: "Ciao"}, "add", "Ana Pop")  // #5
	load := func() *drafts.State {
		st, err := drafts.Load(state)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	raw := func() string {
		b, err := os.ReadFile(state)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// A draft that waits becomes opened, now.
	if d, _ := load().Find(1); d.Status != drafts.StatusDraft || d.Opened != nil {
		t.Fatalf("draft #1 before: %+v", d)
	}
	before := time.Now()
	out := c.must("draft", opts{}, "opened", "1")
	wants(t, "opened", out, "draft #1 marked opened", "nothing was opened or sent")
	d, _ := load().Find(1)
	if d.Status != drafts.StatusOpened || d.Opened == nil || d.Opened.Before(before) || d.Opened.After(time.Now()) || d.Updated.Before(before) {
		t.Fatalf("draft #1 after: %+v", d)
	}
	if d.Sent != nil || d.Text != "Salut" || d.Chat != "Ana Pop" {
		t.Errorf("only the status and the time change: %+v", d)
	}
	wants(t, "ls", c.must("draft", opts{}, "ls"), "#1", "opened")
	// The others are as they were.
	for id := 2; id <= 5; id++ {
		if d, _ := load().Find(id); d.Status != drafts.StatusDraft || d.Opened != nil {
			t.Errorf("draft #%d changed: %+v", id, d)
		}
	}

	// Again: it stays as it is, and says so.
	was := *d
	out = c.must("draft", opts{}, "opened", "#1")
	wants(t, "opened again", out, "draft #1 was marked opened already")
	if again, _ := load().Find(1); !reflect.DeepEqual(*again, was) {
		t.Errorf("an opened draft changed: %+v -> %+v", was, *again)
	}
	// One opened earlier (by wa draft open, say) keeps its earlier time.
	early := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	drafts.Update(state, func(st *drafts.State) error {
		d, _ := st.Find(1)
		d.Opened = &early
		return nil
	})
	c.must("draft", opts{}, "opened", "1")
	if d, _ := load().Find(1); d.Opened == nil || !d.Opened.Equal(early) {
		t.Errorf("the time of the first opening was replaced: %+v", d)
	}

	// Sent, replied, dropped and unknown ones are a usage error and change nothing.
	drafts.Update(state, func(st *drafts.State) error {
		for id, status := range map[int]drafts.Status{2: drafts.StatusSent, 3: drafts.StatusReplied, 4: drafts.StatusDropped} {
			d, _ := st.Find(id)
			d.Status = status
		}
		return nil
	})
	snapshot := raw()
	for id, status := range map[string]string{"2": "sent", "3": "replied", "4": "dropped"} {
		_, err := c.do("draft", opts{}, "opened", id)
		if !errors.Is(err, errUsage) || !strings.Contains(err.Error(), "is "+status) || !strings.Contains(err.Error(), "#"+id) {
			t.Errorf("draft #%s is %s: %v", id, status, err)
		}
	}
	_, err := c.do("draft", opts{}, "opened", "99")
	if !errors.Is(err, errUsage) || !strings.Contains(err.Error(), "no draft #99") {
		t.Errorf("an unknown draft: %v", err)
	}
	for _, args := range [][]string{nil, {"1", "2"}, {"x"}, {"0"}, {"-3"}, {""}} {
		if _, err := c.do("draft", opts{}, append([]string{"opened"}, args...)...); !errors.Is(err, errUsage) {
			t.Errorf("wa draft opened %q: %v", args, err)
		}
	}
	if raw() != snapshot {
		t.Error("a refused wa draft opened changed the state file")
	}

	// The verb is in the usage lines.
	if _, err := c.do("draft", opts{}); err == nil || !strings.Contains(err.Error(), "opened") {
		t.Errorf("wa draft: %v", err)
	}
	if _, err := c.do("draft", opts{}, "nope"); err == nil || !strings.Contains(err.Error(), "opened") {
		t.Errorf("wa draft nope: %v", err)
	}
	if !strings.Contains(helpText(), "wa draft opened ID") {
		t.Error("wa help does not list wa draft opened")
	}
}

// What opened is for: wa draft sync calls a draft "replied in other words"
// only when it was opened, and the time of the opening is what it compares
// your messages with.
func TestDraftOpenedIsWhatSyncNeeds(t *testing.T) {
	s, dir := replyStore(t)
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	c := cli{t, s, dir, state}
	c.must("draft", opts{text: "Unu"}, "add", "Ana Pop") // #1, never opened
	c.must("draft", opts{text: "Doi"}, "add", "Ana Pop") // #2, opened by the page
	c.must("draft", opts{}, "opened", "2")
	st, err := drafts.Load(state)
	if err != nil {
		t.Fatal(err)
	}
	one, _ := st.Find(1)
	two, _ := st.Find(2)
	after := two.Opened.Add(time.Minute)
	before := two.Opened.Add(-time.Hour)
	other := func(at time.Time) []store.Message {
		return []store.Message{{FromMe: true, Time: &at, Text: "Altceva"}}
	}
	if status, _ := syncStatus(*one, other(after)); status != "" {
		t.Errorf("a draft that was never opened: %q", status)
	}
	if status, at := syncStatus(*two, other(after)); status != drafts.StatusReplied || at == nil || !at.Equal(after) {
		t.Errorf("a draft the page opened, answered in other words after it: %q %v", status, at)
	}
	if status, _ := syncStatus(*two, other(before)); status != "" {
		t.Errorf("something you wrote long before the draft was opened: %q", status)
	}
	// Its own text is sent, opened or not.
	at := after
	if status, _ := syncStatus(*two, []store.Message{{FromMe: true, Time: &at, Text: "Doi"}}); status != drafts.StatusSent {
		t.Errorf("the draft's own text: %q", status)
	}
}
