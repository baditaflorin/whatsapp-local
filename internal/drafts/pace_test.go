package drafts

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var paceNow = time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)

// paceState has one person opened at each of the given ages before paceNow.
func paceState(ages ...time.Duration) *State {
	st := &State{NextID: 1}
	for i, a := range ages {
		st.Pace = append(st.Pace, Opening{At: paceNow.Add(-a), Who: string(rune('a' + i))})
	}
	return st
}

func TestPaceKey(t *testing.T) {
	a, b := PaceKey("+40 711 111 111"), PaceKey("40711111111")
	if a == "" || a != b {
		t.Fatalf("the same number, typed two ways: %q and %q", a, b)
	}
	if len(a) != 16 || strings.Contains(a, "711") {
		t.Errorf("%q should be 16 hex characters with no digits of the number", a)
	}
	if PaceKey("+40 711 111 112") == a {
		t.Error("two numbers share a key")
	}
	if PaceKey("") != "" || PaceKey("Ana") != "" {
		t.Error("no digits must give no key")
	}
}

func TestPaceCheckLimits(t *testing.T) {
	l := PaceLimits{Hour: 3, Day: 5, Gap: time.Minute}
	m := time.Minute
	for _, c := range []struct {
		name string
		st   *State
		who  string
		why  string        // "" when it passes
		free time.Duration // from paceNow, when refused
	}{
		{"empty", paceState(), "z", "", 0},
		{"under every limit", paceState(30*m, 90*m), "z", "", 0},
		{"gap: opened 20 s ago", paceState(20 * time.Second), "z", "gap", 40 * time.Second},
		{"gap passes after a minute", paceState(61 * time.Second), "z", "", 0},
		{"hour: 3 in the hour, the oldest 50 m ago", paceState(10*m, 30*m, 50*m), "z", "hour", 10 * m},
		{"hour passes when the third is 61 m old", paceState(10*m, 30*m, 61*m), "z", "", 0},
		{"day: 5 in 24 h, the oldest 23 h ago", paceState(2*time.Hour, 3*time.Hour, 5*time.Hour, 8*time.Hour, 23*time.Hour), "z", "day", time.Hour},
		{"day: 6 (after --force), the 2nd oldest frees it", paceState(2*time.Hour, 3*time.Hour, 5*time.Hour, 8*time.Hour, 22*time.Hour, 23*time.Hour), "z", "day", 2 * time.Hour},
		{"older than a day does not count", paceState(25*time.Hour, 26*time.Hour, 27*time.Hour, 28*time.Hour, 29*time.Hour, 30*time.Hour), "z", "", 0},
		{"the same person again is not another new person", paceState(10*m, 30*m, 50*m), "b", "", 0},
		{"the longest limit is the one reported", paceState(20*time.Second, 30*m, 50*m), "z", "hour", 10 * m},
	} {
		r := c.st.PaceCheck(c.who, paceNow, l)
		switch {
		case c.why == "" && r != nil:
			t.Errorf("%s: refused: %v", c.name, r)
		case c.why != "" && r == nil:
			t.Errorf("%s: passed, want %s", c.name, c.why)
		case c.why != "" && (r.Why != c.why || !r.Free.Equal(paceNow.Add(c.free))):
			t.Errorf("%s: %s free in %v, want %s in %v", c.name, r.Why, r.Free.Sub(paceNow), c.why, c.free)
		}
	}
}

func TestPaceNoLimitsMeansNoRefusal(t *testing.T) {
	st := paceState(time.Second, 2*time.Second, 3*time.Second, 4*time.Second, 5*time.Second, 6*time.Second, 7*time.Second, 8*time.Second, 9*time.Second)
	if r := st.PaceCheck("z", paceNow, PaceLimits{}); r != nil {
		t.Errorf("zero limits refused: %v", r)
	}
}

func TestPaceRefusalSaysWhyAndWhen(t *testing.T) {
	l := PaceLimits{Hour: 2, Day: 5, Gap: time.Minute}
	r := paceState(10*time.Minute, 20*time.Minute).PaceCheck("z", paceNow, l)
	if r == nil {
		t.Fatal("passed")
	}
	msg := r.Error()
	free := paceNow.Add(40 * time.Minute).Local().Format("2006-01-02 15:04")
	for _, w := range []string{"2 chats with people who never wrote to you", "at most 2 an hour", "reported and restricted", "next one can open at " + free, "--force"} {
		if !strings.Contains(msg, w) {
			t.Errorf("hour message misses %q: %s", w, msg)
		}
	}
	g := paceState(20*time.Second).PaceCheck("z", paceNow, l)
	if g == nil || !strings.Contains(g.Error(), "20 seconds ago") || !strings.Contains(g.Error(), "waits 60 seconds") {
		t.Errorf("gap message: %v", g)
	}
	d := paceState(time.Hour, 2*time.Hour, 3*time.Hour, 4*time.Hour, 5*time.Hour).PaceCheck("z", paceNow, l)
	if d == nil || !strings.Contains(d.Error(), "5 chats") || !strings.Contains(d.Error(), "at most 5 a day") {
		t.Errorf("day message: %v", d)
	}
}

func TestPaceRecordCountsDistinctPeopleAndPrunes(t *testing.T) {
	st := paceState(30*time.Minute, 8*24*time.Hour, 3*24*time.Hour)
	st.PaceRecord("new", paceNow)
	if len(st.Pace) != 3 { // the 8-day-old one is gone, the 3-day one stays for the per-day counts
		t.Fatalf("after record: %+v", st.Pace)
	}
	st.PaceRecord("a", paceNow) // "a" is in the ledger 30 minutes ago: not noted twice
	st.PaceRecord("new", paceNow.Add(time.Hour))
	if len(st.Pace) != 3 {
		t.Fatalf("the same people again: %+v", st.Pace)
	}
	// Someone last opened three days ago is a new opening today.
	st.PaceRecord("c", paceNow)
	if len(st.Pace) != 4 {
		t.Fatalf("a person from three days ago: %+v", st.Pace)
	}
	c := st.PaceCount(paceNow)
	if c.Hour != 3 || c.Day != 3 || !c.Last.Equal(paceNow) {
		t.Errorf("count = %+v, want 3 in the hour, 3 in the day, newest now", c)
	}
}

func TestPaceDays(t *testing.T) {
	noon := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	st := &State{Pace: []Opening{
		{At: noon.AddDate(0, 0, -2), Who: "a"}, {At: noon, Who: "b"}, {At: noon.Add(time.Hour), Who: "c"},
	}}
	days := st.PaceDays()
	if len(days) != 2 || days[0].Day >= days[1].Day {
		t.Fatalf("days = %+v, want two, oldest first", days)
	}
	if days[0].Count != 1 || days[1].Count != 2 {
		t.Errorf("days = %+v, want 1 then 2", days)
	}
}

// The ledger rides in the state file: an old file loads, a file with no
// openings does not grow a key, and what is written holds no number.
func TestPaceInTheStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if _, err := Update(path, func(st *State) error {
		st.Add(Draft{ChatJID: "40711111111@s.whatsapp.net", Phone: "+40711111111", Text: "hi"}, paceNow)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(mustLoad(t, path))
	if strings.Contains(string(b), `"pace"`) {
		t.Errorf("a state with no openings has a pace key: %s", b)
	}
	if _, err := Update(path, func(st *State) error {
		st.PaceRecord(PaceKey("+40711111112"), paceNow)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st := mustLoad(t, path)
	if len(st.Pace) != 1 || st.Pace[0].Who != PaceKey("+40711111112") || !st.Pace[0].At.Equal(paceNow) {
		t.Fatalf("pace after reload: %+v", st.Pace)
	}
	var raw struct{ Pace []map[string]any }
	b, _ = json.Marshal(st)
	if err := json.Unmarshal(b, &raw); err != nil || len(raw.Pace) != 1 || len(raw.Pace[0]) != 2 {
		t.Errorf("a ledger entry should be just a time and a key: %s", b)
	}
	// The draft's own number is in the file (drafts hold numbers); the number
	// that was only recorded in the ledger must not be.
	if strings.Contains(string(b), "40711111112") {
		t.Errorf("the ledger holds a number: %s", b)
	}
}

func mustLoad(t *testing.T, path string) *State {
	t.Helper()
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Two wa processes cannot both take the last free place: the check and the
// record happen under the state file's lock.
func TestPaceCheckAndRecordUnderTheLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	l := PaceLimits{Day: 3}
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted := 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			who := string(rune('a' + i))
			_, err := Update(path, func(st *State) error {
				if r := st.PaceCheck(who, paceNow, l); r != nil {
					return r
				}
				st.PaceRecord(who, paceNow)
				return nil
			})
			if err == nil {
				mu.Lock()
				admitted++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if got := len(mustLoad(t, path).Pace); admitted != 3 || got != 3 {
		t.Errorf("admitted %d, ledger holds %d, want 3 and 3", admitted, got)
	}
}
