package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const proofToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

var keyRE = regexp.MustCompile(`[0-9a-f]{64}`)

func TestAdminProofAnswersOnlyToTheKeyHolder(t *testing.T) {
	srv := newAdminServer(proofToken, 8765)
	get := func(target, host string, mod func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Host = host
		if mod != nil {
			mod(req)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	nonce := "00112233445566778899aabbccddeeff"
	w := get("/?probe="+nonce, "127.0.0.1:8765", nil)
	if w.Code != http.StatusNoContent || w.Header().Get("X-Wa-Proof") != adminProof(proofToken, nonce) {
		t.Fatalf("probe: %d %v", w.Code, w.Header())
	}
	if len(w.Result().Cookies()) != 0 || w.Body.Len() != 0 {
		t.Error("a probe sets a cookie or says something")
	}
	if strings.Contains(w.Header().Get("X-Wa-Proof"), proofToken) {
		t.Error("the proof is the key")
	}
	// A proof for another nonce, or another key, is different.
	if adminProof(proofToken, nonce) == adminProof(proofToken, "ffeeddccbbaa99887766554433221100") || adminProof(proofToken, nonce) == adminProof(strings.Repeat("f", 64), nonce) {
		t.Error("the proof does not depend on both")
	}
	if w := get("/?probe="+nonce, "localhost:8765", nil); w.Code != http.StatusNoContent {
		t.Errorf("localhost: %d", w.Code)
	}
	// The probe is no way around the other checks.
	if w := get("/?probe="+nonce, "evil.example:8765", nil); w.Code != http.StatusForbidden {
		t.Errorf("another host: %d", w.Code)
	}
	if w := get("/?probe="+nonce, "127.0.0.1:8765", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); w.Code != http.StatusForbidden {
		t.Errorf("cross-site: %d", w.Code)
	}
	post := httptest.NewRequest(http.MethodPost, "/?probe="+nonce, nil)
	post.Host = "127.0.0.1:8765"
	pw := httptest.NewRecorder()
	srv.ServeHTTP(pw, post)
	if pw.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", pw.Code)
	}
	// A nonce that is not 16 to 64 lower-case hex digits is refused, so the
	// page cannot be asked to hash what a page chose.
	for _, bad := range []string{"short", "ZZZZZZZZZZZZZZZZZZZZ", "00112233445566778899AABBCCDDEEFF", strings.Repeat("a", 65), "0011223344556677%0a"} {
		if w := get("/?probe="+bad, "127.0.0.1:8765", nil); w.Code != http.StatusBadRequest || w.Header().Get("X-Wa-Proof") != "" {
			t.Errorf("nonce %q: %d %v", bad, w.Code, w.Header())
		}
	}
	// The probe is only on the root path, and without it the root wants the key.
	if w := get("/api/status?probe="+nonce, "127.0.0.1:8765", nil); w.Code != http.StatusUnauthorized || w.Header().Get("X-Wa-Proof") != "" {
		t.Errorf("/api with a probe: %d", w.Code)
	}
	if w := get("/", "127.0.0.1:8765", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("root without the key: %d", w.Code)
	}
}

// adminProbe against a real server, a wrong key, and things that are not wa admin.
func TestAdminProbe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	var mu sync.Mutex
	var seen []string
	real := newAdminServer(proofToken, port)
	hs := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String()+" "+r.Header.Get("Cookie")+" "+r.UserAgent())
		mu.Unlock()
		real.ServeHTTP(w, r)
	})}
	go hs.Serve(ln)
	defer hs.Close()
	ctx := context.Background()
	if !adminProbe(ctx, port, proofToken) {
		t.Fatal("the probe does not recognise its own page")
	}
	if adminProbe(ctx, port, strings.Repeat("f", 64)) {
		t.Error("a page with another key is taken for this one")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, s := range seen {
		if strings.Contains(s, proofToken) {
			t.Errorf("the key crossed the connection: %s", s)
		}
	}

	// Something else on the port: it answers 204 with no proof, or a page.
	for name, h := range map[string]http.HandlerFunc{
		"204 without proof": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) },
		"a page":            func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "hello") },
		"a fixed proof": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Wa-Proof", adminProof(proofToken, "00000000000000000000000000000000"))
			w.WriteHeader(http.StatusNoContent)
		},
		"proof echo": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Wa-Proof", r.URL.Query().Get("probe"))
			w.WriteHeader(http.StatusNoContent)
		},
	} {
		other := httptest.NewServer(h)
		p, _ := strconv.Atoi(strings.TrimPrefix(other.URL, "http://127.0.0.1:"))
		if adminProbe(ctx, p, proofToken) {
			t.Errorf("%s is taken for wa admin", name)
		}
		other.Close()
	}
	// Nothing listening, and a server that never answers.
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	fp := free.Addr().(*net.TCPAddr).Port
	free.Close()
	if adminProbe(ctx, fp, proofToken) {
		t.Error("an empty port answers")
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	sp, _ := strconv.Atoi(strings.TrimPrefix(slow.URL, "http://127.0.0.1:"))
	start := time.Now()
	if adminProbe(ctx, sp, proofToken) || time.Since(start) > 4*time.Second {
		t.Errorf("a silent server: %v", time.Since(start))
	}
}

func TestAdminPlist(t *testing.T) {
	text := adminPlist("/Users/x/.local/bin/wa", 8765, false)
	d := xml.NewDecoder(strings.NewReader(text))
	for {
		if _, err := d.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("not well-formed: %v\n%s", err, text)
		}
	}
	for _, want := range []string{
		"<string>" + adminLabel + "</string>", "<key>RunAtLoad</key>\n\t<true/>", "<key>SuccessfulExit</key>\n\t\t<false/>",
		"<key>ThrottleInterval</key>\n\t<integer>60</integer>", "<key>ProcessType</key>\n\t<string>Standard</string>", "admin.log",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the plist lacks %q:\n%s", want, text)
		}
	}
	if got := strings.Join(plistProgram(text), " "); got != "/Users/x/.local/bin/wa admin --service --port 8765" {
		t.Errorf("program %q", got)
	}
	if got := strings.Join(plistProgram(adminPlist("/b/wa", 9000, true)), " "); got != "/b/wa admin --service --port 9000 --quiet" {
		t.Errorf("quiet program %q", got)
	}
	// A person waits on this page: at Background priority on a busy Mac one page
	// load took a minute and a call timed out (measured 2026-12-14).
	if strings.Contains(text, "Background") || strings.Contains(text, "LowPriorityIO") || strings.Contains(text, "<key>Nice</key>") {
		t.Error("the page's agent runs at a background priority")
	}
	if keyRE.MatchString(text) {
		t.Error("something that looks like a key is in the plist")
	}
	// It is not the snapshot agent, and it has no way to take a snapshot.
	if adminLabel == "com.baditaflorin.whatsapp-local.snapshot" || strings.Contains(text, "wa-snapshot") || strings.Contains(text, "StartInterval") {
		t.Error("the page's agent touches the snapshot job")
	}
}

// installEnv: a private home (the agent's log folder is made there), the fake
// launchd and a state directory.
func installEnv(t *testing.T) (*fakeLaunchd, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	f, agents := useFakeLaunchd(t)
	t.Setenv("WA_STATE_FILE", filepath.Join(t.TempDir(), "state", "state.json"))
	oldProbe, oldTries := adminProbe, adminInstallTries
	t.Cleanup(func() { adminProbe, adminInstallTries = oldProbe, oldTries })
	adminProbe = func(context.Context, int, string) bool { return true }
	return f, agents
}

func TestAdminInstallUninstall(t *testing.T) {
	f, agents := installEnv(t)
	plist := filepath.Join(agents, adminLabel+".plist")

	out, err := runCmd(t, "admin", "install")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "always on at http://127.0.0.1:8765/") || !strings.Contains(out, "counts only") || !strings.Contains(out, "08:00 to 22:00") {
		t.Errorf("install said %q", out)
	}
	if keyRE.MatchString(out) || strings.Contains(out, "?t=") {
		t.Errorf("install printed the key: %q", out)
	}
	b, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	prog := plistProgram(string(b))
	if len(prog) != 5 || prog[1] != "admin" || prog[2] != "--service" || prog[3] != "--port" || prog[4] != "8765" {
		t.Errorf("program %q", prog)
	}
	if f.state[adminLabel] != "loaded" {
		t.Errorf("the agent is %q", f.state[adminLabel])
	}
	if fi, _ := os.Stat(filepath.Dir(adminLogPath())); fi == nil || !strings.HasPrefix(adminLogPath(), os.Getenv("HOME")) {
		t.Error("the log folder was not made under the home directory")
	}
	// The key exists now, private, and was not printed.
	keyFile := filepath.Join(filepath.Dir(os.Getenv("WA_STATE_FILE")), adminTokenFile)
	if fi, err := os.Stat(keyFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", fi, err)
	}

	// Another port, no notices.
	out, err = runCmd(t, "admin", "install", "--port", "8800", "--quiet")
	if err != nil || !strings.Contains(out, ":8800/") || !strings.Contains(out, "no desktop notices") {
		t.Errorf("quiet install: %q %v", out, err)
	}
	b, _ = os.ReadFile(plist)
	if got := strings.Join(plistProgram(string(b)), " "); !strings.HasSuffix(got, "admin --service --port 8800 --quiet") {
		t.Errorf("program %q", got)
	}
	// Usage.
	for _, args := range [][]string{{"install", "--port", "70000"}, {"install", "--port", "-1"}, {"install", "extra"}, {"bogus"}, {"install", "uninstall"}} {
		if _, err := runCmd(t, "admin", args...); !errors.Is(err, errUsage) {
			t.Errorf("wa admin %v: %v", args, err)
		}
	}

	// The install itself refuses a port that is not one, whoever calls it.
	for _, port := range []int{-1, 65536} {
		if err := adminInstall(context.Background(), io.Discard, opts{port: port}); !errors.Is(err, errUsage) {
			t.Errorf("adminInstall with port %d: %v", port, err)
		}
	}

	// Uninstall removes the agent and the plist, and keeps the key.
	out, err = runCmd(t, "admin", "uninstall")
	if err != nil || !strings.Contains(out, "off") {
		t.Errorf("uninstall: %q %v", out, err)
	}
	if _, err := os.Stat(plist); err == nil {
		t.Error("the plist is still there")
	}
	if f.state[adminLabel] != "" {
		t.Errorf("the agent is still %q", f.state[adminLabel])
	}
	if _, err := os.Stat(keyFile); err != nil {
		t.Error("uninstall removed the key")
	}
	if _, err := runCmd(t, "admin", "uninstall"); err != nil {
		t.Errorf("uninstall twice: %v", err)
	}
	// It never touches the snapshot agent.
	for _, c := range f.calls {
		if strings.Contains(strings.Join(c, " "), "snapshot") {
			t.Errorf("launchctl %v", c)
		}
	}
}

func TestAdminInstallPortThatDoesNotAnswer(t *testing.T) {
	f, _ := installEnv(t)
	adminProbe = func(context.Context, int, string) bool { return false }
	adminInstallTries = 2
	start := time.Now()
	_, err := runCmd(t, "admin", "install")
	if err == nil || !strings.Contains(err.Error(), "does not answer") || !strings.Contains(err.Error(), "admin.log") {
		t.Errorf("a page that never comes up: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Error("it waited far too long")
	}
	if f.state[adminLabel] != "loaded" {
		t.Error("the agent should stay loaded so launchd can retry it")
	}
	// A cancelled run stops asking.
	adminInstallTries = 25
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := adminInstall(ctx, io.Discard, opts{}); err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestAdminInstallRefusedByPlutil(t *testing.T) {
	f, agents := installEnv(t)
	plutilLint = func(context.Context, string) error { return errors.New("bad plist") }
	if _, err := runCmd(t, "admin", "install"); err == nil || !strings.Contains(err.Error(), "bad plist") {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(agents, adminLabel+".plist")); err == nil {
		t.Error("an invalid plist was written")
	}
	if f.state[adminLabel] != "" {
		t.Error("an invalid plist was loaded")
	}
}

// The three ways wa admin starts: with a terminal (the key is not printed, the
// browser gets it), --print (the key is printed, nothing opens) and as the
// service (neither: its log is a file).
func TestRunAdminKeyHygiene(t *testing.T) {
	var omu sync.Mutex
	var openedList []string
	oldOpen, oldNotices, oldEvery := adminOpen, adminNoticesRun, adminNoticeEvery
	defer func() { adminOpen, adminNoticesRun, adminNoticeEvery = oldOpen, oldNotices, oldEvery }()
	adminOpen = func(link string) { omu.Lock(); openedList = append(openedList, link); omu.Unlock() }
	opened := func() []string { omu.Lock(); defer omu.Unlock(); return append([]string(nil), openedList...) }
	forget := func() { omu.Lock(); openedList = nil; omu.Unlock() }
	waitOpened := func(n int) {
		for i := 0; i < 200 && len(opened()) < n; i++ {
			time.Sleep(10 * time.Millisecond)
		}
	}
	var noticeCalls atomic.Int32
	noticed := make(chan time.Duration, 4)
	adminNoticesRun = func(_ context.Context, _ string, every time.Duration, _ io.Writer) {
		noticeCalls.Add(1)
		noticed <- every
	}
	adminUseFake(t, func(_ context.Context, _ string, _ []string, w io.Writer) error { io.WriteString(w, `{}`); return nil })
	t.Setenv("WA_STATE_FILE", filepath.Join(t.TempDir(), "state", "state.json"))

	free := func() int {
		l, _ := net.Listen("tcp", "127.0.0.1:0")
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	start := func(o opts) (*lockedBuffer, context.CancelFunc, chan error) {
		ctx, cancel := context.WithCancel(context.Background())
		out := &lockedBuffer{}
		done := make(chan error, 1)
		go func() { done <- runAdmin(ctx, out, nil, t.TempDir(), nil, o, time.Time{}, time.Time{}) }()
		for i := 0; i < 200; i++ {
			time.Sleep(10 * time.Millisecond)
			if out.String() != "" {
				break
			}
		}
		return out, cancel, done
	}
	stop := func(cancel context.CancelFunc, done chan error) {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("stopping: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("wa admin did not stop")
		}
	}

	// In a terminal.
	port := free()
	out, cancel, done := start(opts{port: port})
	waitOpened(1)
	shown := out.String()
	if !strings.Contains(shown, "http://127.0.0.1:"+strconv.Itoa(port)+"/ ") || keyRE.MatchString(shown) || strings.Contains(shown, "?t=") {
		t.Errorf("terminal: %q", shown)
	}
	if got := opened(); len(got) != 1 || !strings.Contains(got[0], ":"+strconv.Itoa(port)+"/?t=") || !strings.Contains(got[0], adminKeyOnDisk(t)) {
		t.Errorf("the browser got %v", got)
	}
	// Starting it again while the first runs: it says so, opens the page with the
	// key, and does not fail. With --print it prints the link and opens nothing.
	var again bytes.Buffer
	if err := runAdmin(context.Background(), &again, nil, "", nil, opts{port: port}, time.Time{}, time.Time{}); err != nil {
		t.Errorf("a second wa admin: %v", err)
	}
	if !strings.Contains(again.String(), "already running") || keyRE.MatchString(again.String()) || len(opened()) != 2 {
		t.Errorf("second: %q, opened %d", again.String(), len(opened()))
	}
	again.Reset()
	if err := runAdmin(context.Background(), &again, nil, "", nil, opts{port: port, print: true}, time.Time{}, time.Time{}); err != nil {
		t.Errorf("a second wa admin --print: %v", err)
	}
	if !strings.Contains(again.String(), "already running") || !keyRE.MatchString(again.String()) || len(opened()) != 2 {
		t.Errorf("second --print: %q, opened %d", again.String(), len(opened()))
	}
	// The service never takes the port from a page that has it: launchd retries.
	err := runAdmin(context.Background(), io.Discard, nil, "", nil, opts{port: port, service: true}, time.Time{}, time.Time{})
	if err == nil || !strings.Contains(err.Error(), "port") {
		t.Errorf("a service on a busy port: %v", err)
	}
	stop(cancel, done)
	if noticeCalls.Load() != 0 {
		t.Error("a page in a terminal shows desktop notices")
	}

	// --print.
	forget()
	port = free()
	out, cancel, done = start(opts{port: port, print: true})
	time.Sleep(100 * time.Millisecond)
	if !keyRE.MatchString(out.String()) || !strings.Contains(out.String(), "?t=") || len(opened()) != 0 {
		t.Errorf("--print: %q, opened %v", out.String(), opened())
	}
	stop(cancel, done)

	// The service: no key, no browser, and the notices, unless --quiet.
	port = free()
	out, cancel, done = start(opts{port: port, service: true})
	time.Sleep(100 * time.Millisecond)
	if keyRE.MatchString(out.String()) || strings.Contains(out.String(), "?t=") || strings.Contains(out.String(), "http") || len(opened()) != 0 {
		t.Errorf("service: %q, opened %v", out.String(), opened())
	}
	if !strings.Contains(out.String(), "always-on") {
		t.Errorf("service: %q", out.String())
	}
	select {
	case every := <-noticed:
		if every != oldEvery {
			t.Errorf("notices every %v", every)
		}
	case <-time.After(2 * time.Second):
		t.Error("the service did not start the notices")
	}
	stop(cancel, done)
	port = free()
	noticeCalls.Store(0)
	_, cancel, done = start(opts{port: port, service: true, quiet: true})
	time.Sleep(100 * time.Millisecond)
	stop(cancel, done)
	if noticeCalls.Load() != 0 {
		t.Error("--quiet still starts the notices")
	}
}

// Something that is not wa admin holds the port: nothing is opened, so the key
// is never put in a link to it, and the error says so.
func TestRunAdminPortHeldBySomethingElse(t *testing.T) {
	var opened atomic.Int32
	oldOpen := adminOpen
	defer func() { adminOpen = oldOpen }()
	adminOpen = func(string) { opened.Add(1) }
	t.Setenv("WA_STATE_FILE", filepath.Join(t.TempDir(), "state", "state.json"))
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer other.Close()
	port, _ := strconv.Atoi(strings.TrimPrefix(other.URL, "http://127.0.0.1:"))
	var out bytes.Buffer
	err := runAdmin(context.Background(), &out, nil, "", nil, opts{port: port}, time.Time{}, time.Time{})
	if err == nil || !strings.Contains(err.Error(), "another wa admin") || opened.Load() != 0 || keyRE.MatchString(out.String()+err.Error()) {
		t.Errorf("squatter: %v, opened %d, said %q", err, opened.Load(), out.String())
	}
}

func TestAdminDoctorRouteReadsOnly(t *testing.T) {
	for _, name := range []string{"today", "doctor"} {
		rt, ok := adminRoutes[name]
		if !ok || rt.cmd != name || len(rt.verb) != 0 {
			t.Errorf("route %s: %+v", name, rt)
		}
		argv, err := rt.argv(map[string][]string{})
		if err != nil || argv[0] != name || argv[1] != "--json" {
			t.Errorf("route %s argv %v %v", name, argv, err)
		}
		if _, err := rt.argv(map[string][]string{"x": {"1"}}); !errors.Is(err, errUsage) {
			t.Errorf("route %s takes a parameter: %v", name, err)
		}
	}
	if got, _ := adminRoutes["today"].argv(nil); strings.Join(got, "|") != "today|--json|--limit|100" {
		t.Errorf("today argv %v", got)
	}
}
