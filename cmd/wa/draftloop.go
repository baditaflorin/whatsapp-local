package main

// Drafts that settle by themselves. A draft goes from draft to opened (you
// opened it in WhatsApp) to sent or replied (the snapshot shows it), and only
// `wa refresh && wa draft sync` moved it on. The loop of the always-on page now
// runs that same draftSync after each new snapshot, in this process, so the
// page and `wa today` stop showing a draft as waiting once you sent it.
//
// It adds no way to write the state file: draftSync changes it through
// drafts.Update (a lock and one rename), as the terminal does, and writes
// nothing when no draft changed. A look that finds no new snapshot, or no
// waiting draft, opens nothing and writes nothing. It says no name, no text and
// no chat: one line with a count when drafts moved on, and no desktop notice.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// The parts of the sync step that tests replace: the manifest of the newest
// snapshot, how the snapshot is opened, and the sync itself.
var (
	draftManifest  = snapshot.ReadManifest
	draftStoreOpen = store.Open
	draftSyncRun   = draftSync
)

// draftWatch is what the loop remembers between looks. Memory is enough: a
// restart syncs once more, which changes nothing that was already settled.
type draftWatch struct {
	synced  time.Time // when the snapshot was taken that the drafts were last synced against
	lastErr string    // the failure last logged, until a look succeeds
}

// syncDraftsAfterSnapshot runs draftSync once for each new snapshot, when at
// least one draft waits, and remembers the snapshot's time in *synced only
// after the sync worked. It returns how many drafts moved on.
//
// The manifest is read before the snapshot is opened, so the time remembered is
// never newer than the copy that was read. A snapshot that cannot be opened is
// not reported here: the notices of the same look say so, and the sync tries
// again at the next one.
func syncDraftsAfterSnapshot(ctx context.Context, dir string, synced *time.Time, now time.Time) (int, error) {
	m, err := draftManifest(dir)
	if err != nil {
		return 0, err
	}
	if m == nil || !m.CreatedAt.After(*synced) {
		return 0, nil
	}
	statePath := drafts.DefaultPath()
	st, err := drafts.Load(statePath)
	if err != nil {
		return 0, err
	}
	if len(st.List(false)) == 0 {
		return 0, nil
	}
	s, err := draftStoreOpen(ctx, dir)
	if err != nil {
		return 0, nil
	}
	defer s.Close()
	// draftSync says how many it changed in its JSON; nothing is printed.
	var out bytes.Buffer
	if err := draftSyncRun(ctx, &out, s, dir, statePath, now, opts{json: true}); err != nil {
		return 0, err
	}
	var res struct {
		Changed int `json:"changed"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		return 0, fmt.Errorf("draft sync: %w", err)
	}
	*synced = m.CreatedAt
	return res.Changed, nil
}

// step is one look at the drafts: a failure is logged once however many looks
// it lasts, and a batch of changes is one line with a count.
func (w *draftWatch) step(ctx context.Context, dir string, now time.Time, log io.Writer) {
	moved, err := syncDraftsAfterSnapshot(ctx, dir, &w.synced, now)
	switch {
	case ctx.Err() != nil:
		// shutting down: a query cut off is not a failure
	case err != nil:
		if msg := err.Error(); msg != w.lastErr {
			fmt.Fprintf(log, "%s notices: drafts: %v\n", time.Now().Format(time.RFC3339), err)
			w.lastErr = msg
		}
	default:
		w.lastErr = ""
		if moved > 0 {
			fmt.Fprintf(log, "%s notices: %s moved on\n", time.Now().Format(time.RFC3339), countNoun(moved, "draft", "drafts"))
		}
	}
}

// draftsUnseenAfter is how long a draft opened in WhatsApp may go unseen sent
// before wa doctor says so.
const draftsUnseenAfter = 3 * 24 * time.Hour

// draftsCheck is the "drafts" line of wa doctor: whether drafts opened in
// WhatsApp were never seen sent for more than three days. It reads the state
// file and writes nothing, and it says counts only. ok is false when the state
// file cannot be read: the "state file" check says that.
func draftsCheck(statePath string, now time.Time) (check, bool) {
	st, err := drafts.Load(statePath)
	if err != nil {
		return check{}, false
	}
	n := 0
	for _, d := range st.Drafts {
		if d.Status != drafts.StatusOpened {
			continue
		}
		at := d.Updated
		if d.Opened != nil {
			at = *d.Opened
		}
		if now.Sub(at) > draftsUnseenAfter {
			n++
		}
	}
	if n == 0 {
		return check{"drafts", checkOK, "no opened draft has gone unseen for more than 3 days", ""}, true
	}
	return check{"drafts", checkWarn, countNoun(n, "opened draft", "opened drafts") + " not seen sent for 3+ days",
		"run wa refresh, then wa draft sync; if you did not send them, drop them"}, true
}
