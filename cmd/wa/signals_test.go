package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// signalsStore: Ana (tagged "retreat") wrote to you 5 days ago; you wrote
// to Bogdan 40 days ago; Dana, known only by an @lid, is in a group with
// both and never wrote to you directly.
func signalsStore(t *testing.T) *store.Store {
	return psTestStore(t, []string{
		`INSERT INTO ZWACHATSESSION VALUES
			(1, '40711111111@s.whatsapp.net', 'Ana Pop', ` + daysAgo(5) + `, 0, NULL),
			(2, '40722222222@s.whatsapp.net', 'Bogdan Ionescu', ` + daysAgo(40) + `, 0, NULL),
			(3, '111@g.us', 'Survival Week 2027', ` + daysAgo(2) + `, 0, NULL)`,
		`INSERT INTO ZWAGROUPMEMBER VALUES (1, 3, '40711111111@s.whatsapp.net', NULL, NULL, 0, 1),
			(2, 3, '40722222222@s.whatsapp.net', NULL, NULL, 0, 1), (3, 3, '99999@lid', NULL, NULL, 0, 1)`,
		`INSERT INTO ZWAPROFILEPUSHNAME VALUES (1, '99999@lid', 'Dana ~ hiker')`,
		`INSERT INTO ZWAMESSAGE VALUES
			(1, 1, 0, ` + daysAgo(5) + `, '40711111111@s.whatsapp.net', 'Vii la plimbare?', 0, NULL),
			(2, 2, 1, ` + daysAgo(40) + `, NULL, 'Salut Bogdan', 0, NULL),
			(3, 3, 0, ` + daysAgo(2) + `, '111@g.us', 'Cine vine?', 0, 3)`,
	}, []string{
		`INSERT INTO ZWAADDRESSBOOKCONTACT VALUES (1, '40711111111@s.whatsapp.net', 'Ana Pop retreat', NULL),
			(2, '40722222222@s.whatsapp.net', 'Bogdan Ionescu', NULL)`,
	})
}

func TestSignalsCommand(t *testing.T) {
	s := signalsStore(t)
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("WA_STATE_FILE", state)
	now := time.Now()
	until := now.AddDate(0, 0, 3)
	if _, err := drafts.Update(state, func(st *drafts.State) error {
		st.Add(drafts.Draft{ChatJID: "40711111111@s.whatsapp.net", Chat: "Ana Pop", Text: "Da, vin cu drag"}, now)
		st.Drafts[0].Status = drafts.StatusOpened
		st.Done = map[string]drafts.Done{"40722222222@s.whatsapp.net": {At: now, Until: &until}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	do := func(o opts, pos ...string) (string, error) {
		t.Helper()
		since, err := parseWhen(o.since)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		err = runSignals(ctx, &b, s, "", pos, o, since, time.Time{})
		return b.String(), err
	}
	rows := func(o opts) []map[string]any {
		t.Helper()
		o.json = true
		out, err := do(o)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"Vii la plimbare", "Salut Bogdan", "Cine vine", "Da, vin"} {
			if strings.Contains(out, text) {
				t.Fatalf("signals carry message or draft text %q:\n%s", text, out)
			}
		}
		var rs []map[string]any
		if err := json.Unmarshal([]byte(out), &rs); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return rs
	}

	rs := rows(opts{})
	if len(rs) != 3 {
		t.Fatalf("rows = %v", rs)
	}
	ana, bogdan, dana := rs[0], rs[1], rs[2]
	if ana["name"] != "Ana Pop retreat" || ana["direct_in_30d"] != 1.0 || ana["owes"] != "you" || ana["wrote_last"] != "them" ||
		ana["draft_id"] != 1.0 || ana["draft_status"] != "opened" || ana["shared_groups"] != 1.0 || ana["phone"] != "+40711111111" ||
		ana["tag_match"] != nil || ana["done_at"] != nil {
		t.Errorf("Ana = %v", ana)
	}
	if bogdan["direct_out_30d"] != 0.0 || bogdan["direct_out_90d"] != 1.0 || bogdan["owes"] != "them" ||
		bogdan["snoozed_until"] == nil || bogdan["done_at"] == nil || bogdan["draft_id"] != nil {
		t.Errorf("Bogdan = %v", bogdan)
	}
	if dana["jid"] != "99999@lid" || dana["owes"] != "none" || dana["last_direct"] != nil || dana["shared_groups"] != 1.0 {
		t.Errorf("Dana = %v", dana)
	}

	if rs := rows(opts{tag: "RETREAT"}); len(rs) != 1 || rs[0]["name"] != "Ana Pop retreat" || rs[0]["tag_match"] != true {
		t.Errorf("--tag retreat = %v", rs)
	}
	if out, _ := do(opts{json: true, tag: "retreat", not: "ana"}); strings.TrimSpace(out) != "[]" {
		t.Errorf("--tag retreat --not ana = %q, want an empty list", out)
	}
	if rs := rows(opts{since: "10d"}); len(rs) != 1 || rs[0]["name"] != "Ana Pop retreat" {
		t.Errorf("--since 10d = %v", rs)
	}
	if rs := rows(opts{limit: 2}); len(rs) != 2 {
		t.Errorf("--json --limit 2 = %v", rs)
	}
	for _, o := range []opts{{not: "ana"}, {tag: "("}, {tag: "x", not: "["}} {
		if _, err := do(o); !errors.Is(err, errUsage) {
			t.Errorf("%+v: %v, want a usage error", o, err)
		}
	}
	if _, err := do(opts{}, "Ana"); !errors.Is(err, errUsage) {
		t.Errorf("a positional argument: %v", err)
	}

	out, err := do(opts{})
	if err != nil {
		t.Fatal(err)
	}
	psWants(t, "table", out, "3 people; 2 with direct messages in the last 365 days; you owe 1 an answer, 1 owe you one",
		"@mentions of you are not counted", "you owe", "they owe", "draft #1 opened", "snoozed to "+date(&until), "0/1")
	out, _ = do(opts{limit: 1, tag: "retreat"})
	psWants(t, "table", out, `1 person named like "retreat"`)
	out, _ = do(opts{limit: 1})
	psWants(t, "table --limit 1", out, "most recent 1 shown")
}

func TestSignalMark(t *testing.T) {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	until := at.AddDate(0, 0, 9)
	for _, c := range []struct {
		r    signalRow
		want string
	}{
		{signalRow{}, ""},
		{signalRow{DraftID: 3, DraftStatus: "draft"}, "draft #3 draft"},
		{signalRow{DoneAt: &at}, "done 2026-12-01"},
		{signalRow{DraftID: 4, DraftStatus: "opened", DoneAt: &at, SnoozedUntil: &until}, "draft #4 opened, snoozed to 2026-12-10"},
	} {
		if got := signalMark(c.r); got != c.want {
			t.Errorf("signalMark = %q, want %q", got, c.want)
		}
	}
	for owes, want := range map[string]string{store.SignalYou: "you owe", store.SignalThem: "they owe", store.SignalNone: ""} {
		if got := signalOwes(owes); got != want {
			t.Errorf("signalOwes(%q) = %q, want %q", owes, got, want)
		}
	}
}
