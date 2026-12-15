package main

// wa admin --demo: the same page on invented people, numbers and chats, for
// showing it, filming it or trying it out. It never reads your chats: it
// writes a made-up snapshot and state file (internal/demo) into a private
// temporary folder, points this process at them (WA_SNAPSHOT_DIR and
// WA_STATE_FILE, which every wa command already honours) before anything is
// read, serves the page on its own port with its own key and cookie, and
// deletes the folder when it stops. A restart starts the story again from the
// beginning, so a live demo can be repeated.
//
// Two answers are made up in full because the real ones describe this Mac and
// not your chats: `status` (a path, the real schedule) and `doctor` (the real
// launchd agents and file paths, which include your user name). Everything
// else is the real code reading the invented files, so what the page does
// here is what it does for you. Opening a chat in WhatsApp is the one thing
// that does not happen: the page says what it would have opened.

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/demo"
	"github.com/baditaflorin/whatsapp-local/internal/paths"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
)

const (
	adminDemoPort   = 8766
	adminDemoCookie = "wa_demo"
	// adminDemoMeta is what the page looks for to know it shows invented data.
	adminDemoMeta = `<meta name="wa-demo" content="1">`
)

// demoSetup writes the invented world under root and points this process at it.
// The returned function puts the environment back.
func demoSetup(root string, now time.Time) (demo.World, func(), error) {
	world, err := demo.Build(root, now)
	if err != nil {
		return demo.World{}, nil, fmt.Errorf("demo data: %w", err)
	}
	undo := []func(){}
	for k, v := range map[string]string{"WA_SNAPSHOT_DIR": world.SnapshotDir, "WA_STATE_FILE": world.StateFile} {
		old, had := os.LookupEnv(k)
		os.Setenv(k, v)
		undo = append(undo, func() {
			if had {
				os.Setenv(k, old)
			} else {
				os.Unsetenv(k)
			}
		})
	}
	return world, func() {
		for _, u := range undo {
			u()
		}
	}, nil
}

// demoRun runs a wa command for the demo page: the real command on the
// invented files, except the two answers that would describe this Mac.
func demoRun(ctx context.Context, cmd string, args []string, w io.Writer) error {
	switch cmd {
	case "status":
		m, err := snapshot.ReadManifest(paths.DefaultSnapshotDir())
		if err != nil {
			return err
		}
		return writeJSON(w, map[string]any{"dir": "demo", "manifest": m, "last_error": nil, "schedule_minutes": 30})
	case "doctor":
		return writeJSON(w, demoDoctor())
	}
	return run(ctx, cmd, args, w)
}

// demoDoctor is a healthy report about an imaginary setup.
func demoDoctor() doctorReport {
	cs := []check{
		{"snapshot", checkOK, "taken 4 min ago, 3 files", ""},
		{"last copy", checkOK, "no failure since the last good copy", ""},
		{"snapshot opens", checkOK, "read-only", ""},
		{"schedule", checkOK, "a snapshot every 30 minutes", ""},
		{"wa-snapshot", checkOK, "version 0.2.0", ""},
		{"state file", checkOK, "invented drafts, done marks and rounds", ""},
		{"drafts", checkOK, "no opened draft has gone unseen for more than 3 days", ""},
		{"folders", checkOK, "private to you", ""},
		{"admin key", checkOK, "private to you", ""},
		{"page", checkOK, "demo page: invented people, nothing real is read", ""},
	}
	rep := doctorReport{OK: true, Counts: map[string]int{checkOK: len(cs), checkWarn: 0, checkFail: 0}, Checks: cs}
	return rep
}

func runAdminDemo(ctx context.Context, w io.Writer, o opts) error {
	root, err := os.MkdirTemp("", "wa-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	_, restore, err := demoSetup(filepath.Join(root, "world"), time.Now())
	if err != nil {
		return err
	}
	defer restore()
	prev := adminRun
	adminRun = demoRun
	defer func() { adminRun = prev }()

	token, err := adminToken(root)
	if err != nil {
		return err
	}
	port := or(o.port, adminDemoPort)
	ln, err := adminListen(port)
	if err != nil {
		return fmt.Errorf("port %d: %v (is a demo already running? try --port N)", port, err)
	}
	got := ln.Addr().(*net.TCPAddr).Port
	srv := newAdminServer(token, got)
	srv.cookie, srv.demo, srv.private = adminDemoCookie, true, o.private
	link := fmt.Sprintf("http://127.0.0.1:%d/?t=%s", got, token)
	fmt.Fprintf(w, "wa admin --demo: invented people, numbers and chats only; your own chats are not read.\n")
	if o.private {
		fmt.Fprintf(w, "The private view is on as well: even these invented names and messages are hidden, to show what it looks like.\n")
	}
	if o.print {
		fmt.Fprintf(w, "open %s\n", link)
	} else {
		fmt.Fprintf(w, "opening http://127.0.0.1:%d/ (wa admin --demo --print shows the link). Ctrl-C stops it and forgets what you did.\n", got)
		adminOpen(link)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return adminServe(ctx, ln, srv)
}
