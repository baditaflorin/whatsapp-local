package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func TestIntroCommand(t *testing.T) {
	t.Setenv("WA_STATE_FILE", filepath.Join(t.TempDir(), "state.json"))
	s := graphStore(t)
	// Bogdan is in Hike Club and Book Club. Ana is in both, writes in Book
	// Club and talks to you; Dana is only in Hike Club.
	out, err := graphRun(t, s, "intro", opts{}, time.Time{}, "Bogdan")
	if err != nil {
		t.Fatal(err)
	}
	wants(t, "intro", out, "2 people share a group with Bogdan Ionescu (+40722222222) and could introduce you",
		"ranked by", "NAME", "GROUPS WITH THEM", "YOUR DIRECT MSGS (365d)", "LAST TALKED", "WHERE")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[3], "Ana Pop") || !strings.HasPrefix(lines[4], "Dana ~ hiker") {
		t.Fatalf("intro rows:\n%s", out)
	}
	if f := strings.Fields(lines[3]); f[2] != "+40711111111" || f[3] != "2" || f[4] != "2" || !strings.Contains(lines[3], "Book Club, Hike Club") {
		t.Fatalf("Ana's row = %q", lines[3])
	}
	if strings.Contains(out, "Bogdan Ionescu  ") || strings.Contains(out, "40700000000") {
		t.Fatalf("intro lists the person or you:\n%s", out)
	}

	out, _ = graphRun(t, s, "intro", opts{limit: 1}, time.Time{}, "55555@lid")
	wants(t, "intro --limit 1", out, "2 people share a group", "best 1 shown", "Ana Pop")
	if strings.Contains(out, "Dana") {
		t.Fatalf("intro --limit 1:\n%s", out)
	}

	out, err = graphRun(t, s, "intro", opts{json: true}, time.Time{}, "Bogdan")
	if err != nil {
		t.Fatal(err)
	}
	var j struct {
		Total      int               `json:"total"`
		Connectors []store.Connector `json:"connectors"`
	}
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if j.Total != 2 || j.Connectors[0].WritesIn != 1 || j.Connectors[0].Score <= j.Connectors[1].Score {
		t.Fatalf("intro --json = %+v", j)
	}

	// Ana's other contacts in her groups: Bogdan and Dana, nobody else.
	out, _ = graphRun(t, s, "intro", opts{}, time.Time{}, "Ana Pop")
	wants(t, "intro Ana", out, "2 people share a group with Ana Pop", "Bogdan Ionescu", "Dana ~ hiker")

	if _, err := graphRun(t, s, "intro", opts{}, time.Time{}, "Book Club"); !errors.Is(err, errUsage) {
		t.Fatalf("intro of a group: %v", err)
	}
	if _, err := graphRun(t, s, "intro", opts{}, time.Time{}, "Ana", "Dana"); !errors.Is(err, errUsage) {
		t.Fatalf("intro of two people: %v", err)
	}
}
