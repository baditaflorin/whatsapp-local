package drafts

// The pace ledger: when wa opened a chat with someone who has never written
// to you. Starting many conversations with people who did not write first,
// fast, is what gets a WhatsApp account reported and restricted, even when you
// press Send yourself each time. WhatsApp publishes no number, so the limits
// below are cautious guesses of ours, and the ledger sees only what goes
// through wa: opening WhatsApp yourself, or another tool, is not in it.
//
// It lives in the state file so that it works with no snapshot and under the
// lock Update already takes: two wa processes cannot both pass the last free
// place.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Opening is one time wa opened a chat with a new person. Who is a short hash
// of the number: the ledger must tell people apart, not know who they are.
type Opening struct {
	At  time.Time `json:"at"`
	Who string    `json:"who"`
}

// PaceLimits is how many new people wa opens a chat with, and how fast.
type PaceLimits struct {
	Hour, Day int           // most different people in any hour, in any 24 hours
	Gap       time.Duration // least time between two different people
}

// DefaultPace is wa's pace. WhatsApp publishes no numbers; these are cautious
// guesses, chosen so that a person working through a list by hand, reading
// each message before pressing Send, stays well inside them.
var DefaultPace = PaceLimits{Hour: 8, Day: 25, Gap: time.Minute}

// PaceKeep is how long an opening stays in the ledger. A day is all the
// limits need; the rest feeds the per-day counts of `wa pace`.
const PaceKeep = 7 * 24 * time.Hour

// PaceKey is the ledger's name for a number: the first eight bytes of the
// SHA-256 of its digits. It is empty when there are no digits.
func PaceKey(phone string) string {
	var d strings.Builder
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			d.WriteRune(r)
		}
	}
	if d.Len() == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(d.String()))
	return hex.EncodeToString(sum[:8])
}

// PaceCount is how many different new people wa opened a chat with in the
// last hour and the last 24 hours, and when the newest opening was (zero when
// there is none in 24 hours).
type PaceCount struct {
	Hour, Day int
	Last      time.Time
}

// paceIn is the openings in the window ending now, oldest first, one per
// person (the earliest).
func (st *State) paceIn(now time.Time, window time.Duration) []Opening {
	since := now.Add(-window)
	first := map[string]Opening{}
	for _, o := range st.Pace {
		if !o.At.After(since) {
			continue
		}
		if p, ok := first[o.Who]; !ok || o.At.Before(p.At) {
			first[o.Who] = o
		}
	}
	out := make([]Opening, 0, len(first))
	for _, o := range first {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].Who < out[j].Who
	})
	return out
}

// PaceCount counts the ledger at now.
func (st *State) PaceCount(now time.Time) PaceCount {
	day := st.paceIn(now, 24*time.Hour)
	c := PaceCount{Day: len(day), Hour: len(st.paceIn(now, time.Hour))}
	for _, o := range st.Pace {
		if o.At.After(c.Last) && o.At.After(now.Add(-24*time.Hour)) {
			c.Last = o.At
		}
	}
	return c
}

// PaceRefusal says why a chat may not open yet and when it may.
type PaceRefusal struct {
	Why   string // "hour", "day" or "gap"
	Count int    // different people so far in that window
	Limit int    // the most in it; for "gap", the seconds to wait
	Free  time.Time
	Last  time.Time // the newest opening, for "gap"
	Now   time.Time
}

const paceTimeFormat = "2006-01-02 15:04"

func (r *PaceRefusal) Error() string {
	const why = "many conversations with people who never wrote to you, started fast, is what gets a WhatsApp account " +
		"reported and restricted, even when you press Send yourself each time"
	next := fmt.Sprintf("The next one can open at %s; --force opens it now", r.Free.Local().Format(paceTimeFormat))
	switch r.Why {
	case "gap":
		return fmt.Sprintf("the last new chat opened %d seconds ago and wa waits %d seconds between two people who never "+
			"wrote to you, so that they do not arrive in a burst. %s", int(r.Now.Sub(r.Last).Seconds()), r.Limit, next)
	case "hour":
		return fmt.Sprintf("%d chats with people who never wrote to you were opened in the last hour and wa opens at most %d an hour: %s. %s",
			r.Count, r.Limit, why, next)
	default:
		return fmt.Sprintf("%d chats with people who never wrote to you were opened in the last 24 hours and wa opens at most %d a day: %s. %s",
			r.Count, r.Limit, why, next)
	}
}

// PaceCheck is nil when wa may open a chat with who now, else why not and
// when. Someone already opened in the last 24 hours is not another new
// person, so they pass. When several limits hold, the one that lasts longest
// is the one reported.
func (st *State) PaceCheck(who string, now time.Time, l PaceLimits) *PaceRefusal {
	day := st.paceIn(now, 24*time.Hour)
	for _, o := range day {
		if o.Who == who {
			return nil
		}
	}
	var worst *PaceRefusal
	consider := func(r PaceRefusal) {
		if worst == nil || r.Free.After(worst.Free) {
			worst = &r
		}
	}
	if l.Day > 0 && len(day) >= l.Day {
		consider(PaceRefusal{Why: "day", Count: len(day), Limit: l.Day, Free: day[len(day)-l.Day].At.Add(24 * time.Hour), Now: now})
	}
	hour := st.paceIn(now, time.Hour)
	if l.Hour > 0 && len(hour) >= l.Hour {
		consider(PaceRefusal{Why: "hour", Count: len(hour), Limit: l.Hour, Free: hour[len(hour)-l.Hour].At.Add(time.Hour), Now: now})
	}
	if l.Gap > 0 && len(day) > 0 {
		if last := day[len(day)-1].At; now.Sub(last) < l.Gap {
			consider(PaceRefusal{Why: "gap", Limit: int(l.Gap.Seconds()), Last: last, Free: last.Add(l.Gap), Now: now})
		}
	}
	return worst
}

// PaceRecord notes that a chat with who opened at now. Someone already noted
// in the last 24 hours is not noted twice. Notes older than PaceKeep go.
func (st *State) PaceRecord(who string, now time.Time) {
	seen := false
	for _, o := range st.paceIn(now, 24*time.Hour) {
		if o.Who == who {
			seen = true
			break
		}
	}
	keep := make([]Opening, 0, len(st.Pace)+1)
	for _, o := range st.Pace {
		if o.At.After(now.Add(-PaceKeep)) {
			keep = append(keep, o)
		}
	}
	if !seen {
		keep = append(keep, Opening{At: now, Who: who})
	}
	st.Pace = keep
}

// PaceDay is how many new people wa opened a chat with on one local day.
type PaceDay struct {
	Day   string `json:"day"` // 2006-01-02, local time
	Count int    `json:"count"`
}

// PaceDays counts the ledger by local day, oldest first.
func (st *State) PaceDays() []PaceDay {
	by := map[string]int{}
	for _, o := range st.Pace {
		by[o.At.Local().Format("2006-01-02")]++
	}
	out := make([]PaceDay, 0, len(by))
	for d, n := range by {
		out = append(out, PaceDay{Day: d, Count: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	return out
}
