package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/demo"
	"github.com/baditaflorin/whatsapp-local/internal/drafts"
)

// demoWorld points this test at a fresh invented world, as `wa admin --demo`
// does, and returns a function that runs a wa command the way the page does.
func demoWorld(t *testing.T) func(cmd string, args ...string) string {
	t.Helper()
	run, _ := demoWorldFull(t)
	return run
}

// demoWorldFull is demoWorld and the world's own files, for the tests that
// need to know what in it is sensitive.
func demoWorldFull(t *testing.T) (func(cmd string, args ...string) string, demo.World) {
	t.Helper()
	world, restore, err := demoSetup(filepath.Join(t.TempDir(), "world"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
	return func(cmd string, args ...string) string {
		t.Helper()
		var b bytes.Buffer
		if err := demoRun(context.Background(), cmd, args, &b); err != nil {
			t.Fatalf("%s %v: %v", cmd, args, err)
		}
		return b.String()
	}, world
}

// Every route the page calls works on the invented files and answers JSON.
func TestDemoEveryRouteAnswers(t *testing.T) {
	run := demoWorld(t)
	for _, name := range adminRouteNames() {
		q := url.Values{}
		switch name {
		case "thread":
			q.Set("chat", "Maya")
		case "search":
			q.Set("text", "retreat")
		}
		argv, err := adminRoutes[name].argv(q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out := run(argv[0], argv[1:]...)
		if !json.Valid([]byte(out)) {
			t.Errorf("%s: not JSON: %.200s", name, out)
		}
		if strings.TrimSpace(out) == "null" || strings.TrimSpace(out) == "[]" || strings.TrimSpace(out) == "{}" {
			t.Errorf("%s: the page would show nothing (%s)", name, strings.TrimSpace(out))
		}
	}
}

// Today shows each kind of row, so each can be shown in a demo.
func TestDemoTodayShowsEachKind(t *testing.T) {
	run := demoWorld(t)
	var page todayPage
	if err := json.Unmarshal([]byte(run("today", "--json", "--limit", "100")), &page); err != nil {
		t.Fatal(err)
	}
	has := func(chat, kind string) {
		t.Helper()
		for _, r := range page.Rows {
			if r.Chat != chat {
				continue
			}
			for _, k := range r.Kinds {
				if k == kind {
					return
				}
			}
			t.Errorf("%s is on Today as %v, want %s among them", chat, r.Kinds, kind)
			return
		}
		t.Errorf("%s is not on Today (want %s); the rows: %s", chat, kind, todayNames(page))
	}
	has("Amara Okafor", todayAnswered)
	has("Chloe Dubois", todaySnooze)
	has("Maya Lindqvist", todayReply)
	has("Jonas Weber", todayReply)
	has("Alpine Retreat 2027", todayReply)
	has("Sofia Alvarez", todayJoin)
	has("Henrik Aalto", todayJoin)
	has("Priya Raman", todayPromise)
	has("Tomás Ferreira", todayFollow)
	if page.Need < 6 || page.Need > 15 {
		t.Errorf("%d to do: enough to fill a screen, not so many that it looks like a mess", page.Need)
	}
	// Old chats that nothing is waiting on stay off Today. Ravi and Elena are
	// in it only because of a hike draft; Oliver has nothing at all.
	for _, r := range page.Rows {
		switch r.Chat {
		case "Oliver Grant":
			t.Errorf("%s is an old, quiet chat and should not be on Today", r.Chat)
		case "Ravi Patel", "Elena Petrova":
			if len(r.Kinds) != 1 || r.Kinds[0] != todayDraft {
				t.Errorf("%s is on Today as %v, want only the draft", r.Chat, r.Kinds)
			}
		}
	}
}

func todayNames(p todayPage) string {
	var n []string
	for _, r := range p.Rows {
		n = append(n, r.Chat+":"+strings.Join(r.Kinds, "+"))
	}
	return strings.Join(n, ", ")
}

// Join requests, drafts, promises and the suggestion are there too.
func TestDemoOtherTabsHaveContent(t *testing.T) {
	run := demoWorld(t)
	var req struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal([]byte(run("requests", "--json")), &req); err != nil || req.Total < 3 {
		t.Errorf("join requests: %d (%v)", req.Total, err)
	}
	var ds []drafts.Draft
	if err := json.Unmarshal([]byte(run("draft", "ls", "--json", "--all")), &ds); err != nil || len(ds) < 6 {
		t.Errorf("drafts: %d (%v)", len(ds), err)
	}
	var ps []json.RawMessage
	if err := json.Unmarshal([]byte(run("promises", "--json", "--limit", "100")), &ps); err != nil || len(ps) < 1 {
		t.Errorf("promises: %d (%v)", len(ps), err)
	}
	var chats []json.RawMessage
	if err := json.Unmarshal([]byte(run("chats", "--json")), &chats); err != nil || len(chats) < 8 {
		t.Errorf("chats: %d (%v)", len(chats), err)
	}
}

// What a recording must never show: a number outside the reserved range, or
// anything that belongs to this Mac.
func TestDemoShowsNothingReal(t *testing.T) {
	run := demoWorld(t)
	home, _ := os.UserHomeDir()
	phone := regexp.MustCompile(`\d{11,}`)
	jidDigits := regexp.MustCompile(`\d+@(g\.us|broadcast|newsletter)`)
	var all strings.Builder
	for _, name := range adminRouteNames() {
		q := url.Values{}
		switch name {
		case "thread":
			q.Set("chat", "Alpine")
		case "search":
			q.Set("text", "the")
		}
		argv, _ := adminRoutes[name].argv(q)
		all.WriteString(run(argv[0], argv[1:]...))
	}
	out := jidDigits.ReplaceAllString(all.String(), "")
	for _, n := range phone.FindAllString(out, -1) {
		if !strings.HasPrefix(n, "447700900") {
			t.Errorf("a number outside +44 7700 900xxx: %s", n)
		}
	}
	for _, bad := range []string{home, "/Users/", "Library/Application Support"} {
		if bad != "" && strings.Contains(all.String(), bad) {
			t.Errorf("the demo output mentions %q", bad)
		}
	}
}

// status and doctor would describe this Mac, so the demo makes them up.
func TestDemoStatusAndDoctorAreMadeUp(t *testing.T) {
	run := demoWorld(t)
	var rep doctorReport
	out := run("doctor", "--json")
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.Counts[checkOK] != len(rep.Checks) || len(rep.Checks) < 8 {
		t.Errorf("doctor: %+v", rep)
	}
	st := run("status", "--json")
	var s struct {
		Dir      string `json:"dir"`
		Manifest struct {
			CreatedAt time.Time `json:"created_at"`
			SourceDir string    `json:"source_dir"`
		} `json:"manifest"`
		Schedule int `json:"schedule_minutes"`
	}
	if err := json.Unmarshal([]byte(st), &s); err != nil {
		t.Fatal(err)
	}
	if s.Dir != "demo" || s.Manifest.SourceDir != "demo" || s.Schedule != 30 {
		t.Errorf("status: %s", st)
	}
	if age := time.Since(s.Manifest.CreatedAt); age < 3*time.Minute || age > 6*time.Minute {
		t.Errorf("the copy looks %v old, want about 4 minutes", age)
	}
	// And a real command still goes through the real code.
	if got := run("schema", "--json"); !strings.Contains(got, "ZWACHATSESSION") {
		t.Errorf("schema did not read the invented database: %.200s", got)
	}
}

// The demo page has its own key and cookie: cookies ignore ports, so sharing
// the name would replace the key of the real page on the same address.
func TestDemoServerHasItsOwnCookie(t *testing.T) {
	adminUseFake(t, func(_ context.Context, _ string, _ []string, w io.Writer) error {
		io.WriteString(w, `{"ok":1}`)
		return nil
	})
	demo := newAdminServer(adminTestToken, 8765)
	demo.cookie, demo.demo = adminDemoCookie, true
	real := newAdminServer(adminTestToken, 8765)

	get := func(srv *adminServer, cookie, target string) (int, string, []*http.Cookie) {
		rec := adminGet(t, srv, target, func(r *http.Request) {
			r.Header.Del("Cookie")
			if cookie != "" {
				r.AddCookie(&http.Cookie{Name: cookie, Value: adminTestToken})
			}
		})
		return rec.Code, rec.Body.String(), rec.Result().Cookies()
	}
	if code, body, _ := get(demo, adminDemoCookie, "/"); code != 200 || !strings.Contains(body, adminDemoMeta) {
		t.Errorf("the demo page: %d, marker present: %v", code, strings.Contains(body, adminDemoMeta))
	}
	if code, body, _ := get(real, adminCookie, "/"); code != 200 || strings.Contains(body, adminDemoMeta) {
		t.Errorf("the real page: %d, carries the demo marker: %v", code, strings.Contains(body, adminDemoMeta))
	}
	if code, _, _ := get(demo, adminCookie, "/api/digest"); code == 200 {
		t.Error("the real page's cookie opens the demo")
	}
	if code, _, _ := get(real, adminDemoCookie, "/api/digest"); code == 200 {
		t.Error("the demo cookie opens the real page")
	}
	_, _, cs := get(demo, "", "/?t="+adminTestToken)
	if len(cs) != 1 || cs[0].Name != adminDemoCookie {
		t.Errorf("the demo link sets %v, want one cookie named %s", cs, adminDemoCookie)
	}
}

// The page asks to be shown as a demo only by the marker, and never opens
// WhatsApp then: read from the source, as the other page tests do.
func TestDemoPageNeverLaunchesWhatsApp(t *testing.T) {
	js, err := adminPage.ReadFile("adminpage/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	if !strings.Contains(src, `document.querySelector('meta[name="wa-demo"]')`) {
		t.Error("the page does not read the demo marker")
	}
	if !strings.Contains(adminDemoMeta, `name="wa-demo"`) {
		t.Errorf("the server marker is %s", adminDemoMeta)
	}
	// Each of the two places that navigate says what it would have opened, in the
	// demo, before it navigates.
	for _, c := range []struct{ fn, guard string }{
		{"async function openDraft(", "if (demo) { flash('ok', DEMO_OPENED); return; }"},
		{"async function openChat(", "if (demo) { flash('ok', DEMO_OPENED_CHAT); return; }"},
	} {
		i := strings.Index(src, c.fn)
		if i < 0 {
			t.Fatalf("no %s", c.fn)
		}
		body := src[i : i+strings.Index(src[i:], "\n}\n")]
		g, l := strings.Index(body, c.guard), strings.Index(body, "location.href = url;")
		if g < 0 || l < 0 || g > l {
			t.Errorf("%s: %q must come before the navigation (at %d and %d)", c.fn, c.guard, g, l)
		}
	}
	if n := strings.Count(src, "location.href = "); n != 2 {
		t.Errorf("%d places navigate, want 2: each needs a demo guard above", n)
	}
	if !strings.Contains(src, "'DEMO · '") || !strings.Contains(src, "demo-banner") {
		t.Error("the demo page has no banner or tab title")
	}
}

// wa admin --demo, start to finish: it prints its own link, serves the
// invented chats, keeps what you do in its own folder and puts everything
// back when it stops.
func TestRunAdminDemo(t *testing.T) {
	var opened []string
	oldOpen := adminOpen
	adminOpen = func(link string) { opened = append(opened, link) }
	defer func() { adminOpen = oldOpen }()
	t.Setenv("WA_SNAPSHOT_DIR", "/real/snapshot")
	t.Setenv("WA_STATE_FILE", "/real/state.json")

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	ctx, cancel := context.WithCancel(context.Background())
	out := &lockedBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- runAdmin(ctx, out, nil, "", nil, opts{port: port, print: true, demo: true}, time.Time{}, time.Time{})
	}()

	var link string
	for i := 0; i < 200 && link == ""; i++ {
		time.Sleep(25 * time.Millisecond)
		link = regexp.MustCompile(`http://127\.0\.0\.1:\d+/\?t=[0-9a-f]{64}`).FindString(out.String())
	}
	if link == "" {
		t.Fatalf("no link printed: %q", out.String())
	}
	if !strings.Contains(link, ":"+strconv.Itoa(port)+"/") {
		t.Errorf("link %s is not on port %d", link, port)
	}
	if !strings.Contains(out.String(), "invented") {
		t.Errorf("the start text does not say the data is invented: %q", out.String())
	}
	state, snap := os.Getenv("WA_STATE_FILE"), os.Getenv("WA_SNAPSHOT_DIR")
	for _, p := range []string{state, snap} {
		if p == "" || strings.HasPrefix(p, "/real") || !strings.Contains(p, "wa-demo-") {
			t.Errorf("while the demo runs, %q is not in its own temporary folder", p)
		}
	}

	jar := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := jar.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].Name != adminDemoCookie {
		t.Fatalf("the link sets %v", cookies)
	}
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	get := func(path string) string {
		req, _ := http.NewRequest(http.MethodGet, base+path, nil)
		req.AddCookie(cookies[0])
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != 200 {
			t.Fatalf("GET %s: %d %s", path, r.StatusCode, b)
		}
		return string(b)
	}
	if page := get("/"); !strings.Contains(page, adminDemoMeta) {
		t.Error("the page does not carry the demo marker")
	}
	if today := get("/api/today"); !strings.Contains(today, "Maya Lindqvist") {
		t.Errorf("Today does not show the invented people: %.300s", today)
	}
	if doc := get("/api/doctor"); strings.Contains(doc, "/Users/") {
		t.Errorf("doctor describes this Mac: %.300s", doc)
	}
	if len(opened) != 0 {
		t.Errorf("--print must not open a browser, but opened %v", opened)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stopped with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the demo did not stop")
	}
	if os.Getenv("WA_STATE_FILE") != "/real/state.json" || os.Getenv("WA_SNAPSHOT_DIR") != "/real/snapshot" {
		t.Error("the environment was not put back")
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Errorf("the demo's state file is still there after stopping: %v", err)
	}
	if _, err := os.Stat(snap); !os.IsNotExist(err) {
		t.Errorf("the demo's snapshot folder is still there after stopping: %v", err)
	}
}

func TestAdminDemoTakesNoWords(t *testing.T) {
	err := runAdmin(context.Background(), io.Discard, nil, "", []string{"install"}, opts{demo: true}, time.Time{}, time.Time{})
	if err == nil || !strings.Contains(err.Error(), "--demo") {
		t.Errorf("wa admin install --demo: %v", err)
	}
}
