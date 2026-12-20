package main

import (
	"bytes"
	"context"
	"encoding/json"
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

const (
	adminTestToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	adminTestHost  = "127.0.0.1:8765"
)

// adminUseFake replaces the runner behind /api for one test.
func adminUseFake(t *testing.T, fn func(ctx context.Context, cmd string, args []string, w io.Writer) error) {
	t.Helper()
	old := adminRun
	adminRun = fn
	t.Cleanup(func() { adminRun = old })
}

// adminGet is a GET to the server the way the browser sends it: its own Host
// and, unless the test says otherwise, the key cookie.
func adminGet(t *testing.T, srv *adminServer, target string, mod ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Host = adminTestHost
	req.AddCookie(&http.Cookie{Name: adminCookie, Value: adminTestToken})
	for _, m := range mod {
		m(req)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestAdminRouteArgv(t *testing.T) {
	cases := []struct {
		route, query, want string // want is argv joined by "|", or "!text" for an error that has text
	}{
		{"status", "", "status|--json"},
		{"schema", "", "schema|--json"},
		{"digest", "", "digest|--json"},
		{"daily", "", "daily|--json|--since|30d"},
		{"inbox", "", "inbox|--json|--limit|100"},
		{"followup", "", "followup|--json|--limit|50"},
		{"unread", "", "unread|--json|--limit|50"},
		{"requests", "", "requests|--json"},
		{"today", "", "today|--json|--limit|100"},
		{"doctor", "", "doctor|--json"},
		{"drafts", "", "draft|ls|--json"},
		{"campaigns", "", "campaign|ls|--json"},
		{"chats", "", "chats|--json"},
		{"chats", "kind=group&query=-x+y&limit=20", "chats|--json|--kind=group|--query=-x y|--limit=20"},
		{"chats", "limit=200", "chats|--json|--limit=200"},
		{"chats", "kind=status", "!kind is one of"},
		{"chats", "kind=group&kind=person", "!given 2 times"},
		{"chats", "limit=0", "!1 to 200"},
		{"chats", "limit=201", "!1 to 200"},
		{"chats", "limit=abc", "!1 to 200"},
		{"chats", "limit=-3", "!1 to 200"},
		{"chats", "since=1d", `!no parameter "since"`},
		{"chats", "query=" + strings.Repeat("x", 201), "!at most 200"},
		{"chats", "query=" + strings.Repeat("é", 200), "chats|--json|--query=" + strings.Repeat("é", 200)},
		{"chats", "query=a%0Ab", "!one line"},
		{"thread", "chat=Hiking+Club&limit=5", "thread|--json|--limit=5|--|Hiking Club"},
		{"thread", "chat=-x", "thread|--json|--|-x"},
		{"thread", "chat=%2D%2Djson", "thread|--json|--|--json"},
		{"thread", "", "!chat is needed"},
		{"thread", "limit=5", "!chat is needed"},
		{"search", "text=walk+the+dog&limit=10", "search|--json|--limit=10|--|walk the dog"},
		{"search", "text=-walk", "search|--json|--|-walk"},
		{"search", "text=walk&since=30d&limit=200", "search|--json|--since=30d|--limit=200|--|walk"},
		{"search", "text=walk&since=-1d", "!since is one of"},
		{"search", "text=walk&since=7d&since=30d", "!given 2 times"},
		{"promises", "", "promises|--json|--limit|100"},
		{"promises", "all=1", `!no parameter "all"`},
		{"search", "", "!text is needed"},
		{"status", "x=1", `!no parameter "x"`},
	}
	for _, c := range cases {
		q, err := parseQuery(c.query)
		if err != nil {
			t.Fatal(c, err)
		}
		argv, err := adminRoutes[c.route].argv(q)
		if strings.HasPrefix(c.want, "!") {
			if err == nil || !errors.Is(err, errUsage) || !strings.Contains(err.Error(), c.want[1:]) {
				t.Errorf("%s?%s: want an error with %q, got %v / %v", c.route, c.query, c.want[1:], argv, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s?%s: %v", c.route, c.query, err)
			continue
		}
		if got := strings.Join(argv, "|"); got != c.want {
			t.Errorf("%s?%s:\n got %s\nwant %s", c.route, c.query, got, c.want)
		}
	}
}

func parseQuery(q string) (map[string][]string, error) {
	req, err := http.NewRequest(http.MethodGet, "http://x/?"+q, nil)
	if err != nil {
		return nil, err
	}
	return req.URL.Query(), nil
}

// The page may GET these commands and no other: each only reads. (What it may
// change is the seven actions of admin_acts.go, pinned in admin_acts_test.go;
// a POST to any of these routes is a 405, checked there and below.)
func TestAdminRoutesOnlyRead(t *testing.T) {
	readOnly := map[string]bool{
		"status": true, "schema": true, "digest": true, "daily": true, "inbox": true, "followup": true, "unread": true,
		"requests": true, "draft ls": true, "campaign ls": true, "chats": true, "thread": true, "search": true,
		"today": true, "doctor": true, "promises": true,
	}
	for _, name := range adminRouteNames() {
		rt := adminRoutes[name]
		full := strings.TrimSpace(rt.cmd + " " + strings.Join(rt.verb, " "))
		if !readOnly[full] {
			t.Errorf("route %s runs %q, which is not on the read-only list", name, full)
		}
		for _, f := range rt.fixed {
			if strings.Contains(f, "force") || strings.Contains(f, "all") {
				t.Errorf("route %s fixes %q", name, f)
			}
		}
	}
	if len(adminRoutes) != len(readOnly) {
		t.Errorf("%d routes for %d read-only commands", len(adminRoutes), len(readOnly))
	}
}

func TestAdminSecurity(t *testing.T) {
	adminUseFake(t, func(_ context.Context, cmd string, _ []string, w io.Writer) error {
		io.WriteString(w, `{"ok":true}`)
		return nil
	})
	srv := newAdminServer(adminTestToken, 8765)
	noCookie := func(r *http.Request) { r.Header.Del("Cookie") }
	hostIs := func(h string) func(*http.Request) { return func(r *http.Request) { r.Host = h } }
	fetch := func(site string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", site) }
	}

	// Who may ask.
	for _, c := range []struct {
		name   string
		target string
		mod    []func(*http.Request)
		want   int
	}{
		{"page with the key", "/", nil, 200},
		{"script", "/app.js", nil, 200},
		{"styles", "/app.css", nil, 200},
		{"api", "/api/digest", nil, 200},
		{"localhost is its own name", "/api/digest", []func(*http.Request){hostIs("localhost:8765")}, 200},
		{"another host (DNS rebinding)", "/api/digest", []func(*http.Request){hostIs("evil.example:8765")}, 403},
		{"the right host on another port", "/api/digest", []func(*http.Request){hostIs("127.0.0.1:9999")}, 403},
		{"no host port", "/api/digest", []func(*http.Request){hostIs("127.0.0.1")}, 403},
		{"the machine's name", "/", []func(*http.Request){hostIs("mac.local:8765")}, 403},
		{"no key: page", "/", []func(*http.Request){noCookie}, 401},
		{"no key: script", "/app.js", []func(*http.Request){noCookie}, 401},
		{"no key: api", "/api/digest", []func(*http.Request){noCookie}, 401},
		{"the key in the query does not open the api", "/api/digest?t=" + adminTestToken, []func(*http.Request){noCookie}, 401},
		{"the key in the query on another path", "/app.js?t=" + adminTestToken, []func(*http.Request){noCookie}, 401},
		{"wrong key cookie", "/api/digest", []func(*http.Request){noCookie, func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: adminCookie, Value: adminTestToken[:63] + "0"})
		}}, 401},
		{"a prefix of the key", "/api/digest", []func(*http.Request){noCookie, func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: adminCookie, Value: adminTestToken[:10]})
		}}, 401},
		{"an empty key", "/api/digest", []func(*http.Request){noCookie, func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: adminCookie, Value: ""})
		}}, 401},
		{"from another site", "/api/digest", []func(*http.Request){fetch("cross-site")}, 403},
		{"from a sibling site", "/api/digest", []func(*http.Request){fetch("same-site")}, 403},
		{"from the page itself", "/api/digest", []func(*http.Request){fetch("same-origin")}, 200},
		{"typed in the address bar", "/", []func(*http.Request){fetch("none")}, 200},
		{"no such path", "/nope", nil, 404},
		{"no such data", "/api/nope", nil, 404},
		{"no such data, key but no path", "/api/", nil, 404},
	} {
		rec := adminGet(t, srv, c.target, c.mod...)
		if rec.Code != c.want {
			t.Errorf("%s: %s gave %d, want %d: %s", c.name, c.target, rec.Code, c.want, strings.TrimSpace(rec.Body.String()))
		}
		// Whatever the answer, it carries the protective headers.
		for k, v := range map[string]string{"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY"} {
			if got := rec.Header().Get(k); got != v {
				t.Errorf("%s: header %s = %q, want %q", c.name, k, got, v)
			}
		}
		if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") ||
			strings.Contains(rec.Header().Get("Content-Security-Policy"), "unsafe-inline") {
			t.Errorf("%s: content security policy %q", c.name, rec.Header().Get("Content-Security-Policy"))
		}
	}

	// A route that reads answers GET and HEAD only: anything that writes is a 405.
	for _, name := range adminRouteNames() {
		for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
			req := httptest.NewRequest(m, "/api/"+name, strings.NewReader("x"))
			req.Host = adminTestHost
			req.AddCookie(&http.Cookie{Name: adminCookie, Value: adminTestToken})
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("%s /api/%s: %d, Allow %q", m, name, rec.Code, rec.Header().Get("Allow"))
			}
		}
	}
	head := httptest.NewRequest(http.MethodHead, "/api/digest", nil)
	head.Host = adminTestHost
	head.AddCookie(&http.Cookie{Name: adminCookie, Value: adminTestToken})
	if rec := httptest.NewRecorder(); func() int { srv.ServeHTTP(rec, head); return rec.Code }() != 200 {
		t.Errorf("HEAD is a read")
	}

	// The link's key becomes a cookie and leaves the address bar.
	rec := adminGet(t, srv, "/?t="+adminTestToken, noCookie)
	loc := rec.Header().Get("Location")
	set := rec.Header().Get("Set-Cookie")
	if rec.Code != http.StatusSeeOther || loc != "/" || strings.Contains(loc, adminTestToken) {
		t.Errorf("the key link redirects to %q (%d)", loc, rec.Code)
	}
	for _, want := range []string{adminCookie + "=" + adminTestToken, "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(set, want) {
			t.Errorf("cookie %q lacks %q", set, want)
		}
	}
	for _, bad := range []string{"/?t=wrong", "/?t=" + adminTestToken[:63], "/?t=" + adminTestToken + "0"} {
		rec := adminGet(t, srv, bad, noCookie)
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s: %d, cookie %q", bad, rec.Code, rec.Header().Get("Set-Cookie"))
		}
	}
	// A wrong key in the link does not log out a good cookie.
	if rec := adminGet(t, srv, "/?t=wrong"); rec.Code != http.StatusUnauthorized {
		t.Errorf("a wrong key in the link is wrong even with a cookie: %d", rec.Code)
	}
	// The cross-site rule comes before the key link.
	if rec := adminGet(t, srv, "/?t="+adminTestToken, noCookie, fetch("cross-site")); rec.Code != http.StatusForbidden || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("a key link from another site: %d, cookie %q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
	// Pages are what they say they are.
	for path, typ := range map[string]string{"/": "text/html", "/app.js": "text/javascript", "/app.css": "text/css", "/api/digest": "application/json"} {
		if got := adminGet(t, srv, path).Header().Get("Content-Type"); !strings.HasPrefix(got, typ) {
			t.Errorf("%s is %q, want %s", path, got, typ)
		}
	}
	if body := adminGet(t, srv, "/").Body.String(); !strings.Contains(body, "<title>WhatsApp") || !strings.Contains(body, `src="/app.js"`) {
		t.Errorf("the page is not the page: %.80s", body)
	}
}

func TestAdminAPI(t *testing.T) {
	srv := newAdminServer(adminTestToken, 8765)
	var calls [][]string
	var mu sync.Mutex
	adminUseFake(t, func(_ context.Context, cmd string, args []string, w io.Writer) error {
		mu.Lock()
		calls = append(calls, append([]string{cmd}, args...))
		mu.Unlock()
		switch cmd {
		case "digest":
			io.WriteString(w, `{"waiting":2}`)
		case "requests":
			return errors.New("the snapshot is gone")
		case "daily":
			return errUsage
		case "schema":
			io.WriteString(w, "not json at all")
		case "inbox":
			panic("boom")
		case "followup":
			io.WriteString(w, strings.Repeat(" ", adminMaxBody+1))
		default:
			io.WriteString(w, "[]")
		}
		return nil
	})
	// What the runner is asked.
	rec := adminGet(t, srv, "/api/digest")
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"waiting":2}` {
		t.Fatalf("digest: %d %s", rec.Code, rec.Body.String())
	}
	if got := strings.Join(calls[0], "|"); got != "digest|--json" {
		t.Errorf("digest ran %s", got)
	}
	calls = nil
	rec = adminGet(t, srv, "/api/thread?chat=-x&limit=5")
	if rec.Code != 200 || len(calls) != 1 || strings.Join(calls[0], "|") != "thread|--json|--limit=5|--|-x" {
		t.Errorf("thread: %d %v", rec.Code, calls)
	}
	// What goes wrong goes back as JSON with the right status, and a bad
	// request never reaches the runner.
	for _, c := range []struct {
		target string
		code   int
		text   string
	}{
		{"/api/requests", 502, "the snapshot is gone"},
		{"/api/daily", 400, "usage"},
		{"/api/schema", 502, "did not print JSON"},
		{"/api/inbox", 502, "boom"},
		{"/api/followup", 413, "too much"},
		{"/api/chats?kind=nope", 400, "kind is one of"},
		{"/api/thread", 400, "chat is needed"},
	} {
		calls = nil
		rec := adminGet(t, srv, c.target)
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Errorf("%s: %v: %s", c.target, err, rec.Body.String())
			continue
		}
		if rec.Code != c.code || !strings.Contains(body["error"], c.text) || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
			t.Errorf("%s: %d %q (%s), want %d with %q", c.target, rec.Code, body["error"], rec.Header().Get("Content-Type"), c.code, c.text)
		}
		if c.code == 400 && strings.Contains(c.target, "kind=") && len(calls) != 0 {
			t.Errorf("%s reached the runner: %v", c.target, calls)
		}
	}
}

// Many requests at once run at most adminMaxParallel commands at once.
func TestAdminParallel(t *testing.T) {
	srv := newAdminServer(adminTestToken, 8765)
	var now, peak atomic.Int64
	adminUseFake(t, func(_ context.Context, _ string, _ []string, w io.Writer) error {
		n := now.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		now.Add(-1)
		io.WriteString(w, "{}")
		return nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := adminGet(t, srv, "/api/digest"); rec.Code != 200 {
				t.Errorf("%d", rec.Code)
			}
		}()
	}
	wg.Wait()
	if p := peak.Load(); p > 3 || p < 2 { // 3 is what the page needs to load quickly and the Mac can bear
		t.Errorf("peak %d commands at once, want 2 to 3", p)
	}
}

func TestAdminToken(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state", "dir")
	a, err := adminToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(a) {
		t.Fatalf("the key is 32 random bytes in hex: %q", a)
	}
	path := filepath.Join(dir, adminTokenFile)
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", fi, err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("key directory: %v %v", fi, err)
	}
	if b, err := adminToken(dir); err != nil || b != a {
		t.Errorf("the key stays the same between runs: %q then %q (%v)", a, b, err)
	}
	for _, junk := range []string{"", "short", strings.Repeat("z", 64), a + "00"} {
		os.WriteFile(path, []byte(junk), 0o600)
		b, err := adminToken(dir)
		if err != nil || b == junk || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(b) {
			t.Errorf("a key file with %q is replaced by a good key, got %q (%v)", junk, b, err)
		}
	}
	c, _ := adminToken(filepath.Join(t.TempDir(), "other"))
	if c == a {
		t.Error("two directories got the same key")
	}
}

func TestAdminListensOnLoopbackOnly(t *testing.T) {
	ln, err := adminListen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if ip := ln.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() || ip.IsUnspecified() {
		t.Errorf("listening on %v", ip)
	}
}

// The real commands, on the made-up snapshot of requests_test.go.
func TestAdminEndToEnd(t *testing.T) {
	requestsStore(t)
	requestsState(t)
	srv := newAdminServer(adminTestToken, 8765)
	get := func(target string, into any) int {
		rec := adminGet(t, srv, target)
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
				t.Fatalf("%s: %v: %.200s", target, err, rec.Body.String())
			}
		}
		return rec.Code
	}
	var rq requestsJSON
	if c := get("/api/requests", &rq); c != 200 || rq.Total != 9 || rq.Hidden != 1 {
		t.Errorf("requests: %d, total %d hidden %d", c, rq.Total, rq.Hidden)
	}
	var daily struct {
		Days []struct{ Day string } `json:"days"`
	}
	if c := get("/api/daily", &daily); c != 200 || len(daily.Days) != 31 {
		t.Errorf("daily: %d, %d days", c, len(daily.Days))
	}
	var ds []struct {
		ID   int    `json:"id"`
		Chat string `json:"chat"`
	}
	if c := get("/api/drafts", &ds); c != 200 || len(ds) != 2 {
		t.Errorf("drafts: %d, %+v", c, ds)
	}
	var cs []struct {
		JID, Name, Kind string
	}
	if c := get("/api/chats?kind=group&query=TEDx", &cs); c != 200 || len(cs) != 1 || cs[0].Name != "TEDx Global" {
		t.Errorf("chats: %d %+v", c, cs)
	}
	var th struct {
		Chat struct{ Name string } `json:"chat"`
	}
	if c := get("/api/thread?chat="+cs[0].JID+"&limit=10", &th); c != 200 || th.Chat.Name != "TEDx Global" {
		t.Errorf("thread: %d %+v", c, th)
	}
	var found []struct{ Text string }
	if c := get("/api/search?text="+"trimite+un+link", &found); c != 200 || len(found) == 0 || !strings.Contains(found[0].Text, "trimite un link") {
		t.Errorf("search: %d %+v", c, found)
	}
	var any1 any
	for _, p := range []string{"status", "schema", "digest", "inbox", "followup", "campaigns"} {
		if c := get("/api/"+p, &any1); c != 200 {
			t.Errorf("%s: %d %s", p, c, adminGet(t, srv, "/api/"+p).Body.String())
		}
	}
	// This made-up snapshot has no unread counts: the page gets a message it can show.
	if rec := adminGet(t, srv, "/api/unread"); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "no unread counts") {
		t.Errorf("unread on a snapshot without counts: %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminGet(t, srv, "/api/thread?chat=no+such+chat+at+all"); rec.Code != http.StatusBadGateway {
		t.Errorf("an unknown chat is an error the page can show: %d", rec.Code)
	}
	// Asking for pages never changed the state file: the drafts are as they were.
	var again []struct{ ID int }
	if c := get("/api/drafts", &again); c != 200 || len(again) != 2 {
		t.Errorf("drafts after: %d %+v", c, again)
	}
}

// The page and the server agree on the data, and the page cannot turn chat
// text into markup.
func TestAdminPageAssets(t *testing.T) {
	js, err := adminPage.ReadFile("adminpage/app.js")
	if err != nil {
		t.Fatal(err)
	}
	html, _ := adminPage.ReadFile("adminpage/index.html")
	css, _ := adminPage.ReadFile("adminpage/app.css")
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "javascript:", "setAttribute('on", "srcdoc"} {
		if bytes.Contains(js, []byte(bad)) {
			t.Errorf("app.js uses %s", bad)
		}
	}
	re := regexp.MustCompile(`(?i)\sstyle=|\son[a-z]+=|<iframe|<form|javascript:`)
	if m := re.Find(html); m != nil {
		t.Errorf("index.html has %q: the content security policy would refuse it", m)
	}
	for _, tagText := range regexp.MustCompile(`(?i)<script[^>]*>`).FindAll(html, -1) {
		if !bytes.Contains(tagText, []byte(" src=")) {
			t.Errorf("index.html has an inline script %q: the content security policy would refuse it", tagText)
		}
	}
	if bytes.Contains(css, []byte("@import")) || bytes.Contains(css, []byte("url(")) {
		t.Error("app.css reaches out for something")
	}
	// Every data name the page asks for exists, and every one the server
	// offers is used.
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`api\('([a-z]+)'`).FindAllSubmatch(js, -1) {
		used[string(m[1])] = true
		if _, ok := adminRoutes[string(m[1])]; !ok {
			t.Errorf("app.js asks for /api/%s, which the server does not have", m[1])
		}
	}
	for name := range adminRoutes {
		if !used[name] {
			t.Errorf("/api/%s is not used by the page", name)
		}
	}
	// The only link out of the page opens a chat in WhatsApp; what it may type
	// is pinned by TestAdminPageLinkHasOneSource.
	for _, m := range regexp.MustCompile(`['"]([a-z][a-z0-9+.-]*):`).FindAllSubmatch(js, -1) {
		if s := string(m[1]); s != "whatsapp" && s != "http" && s != "https" && s != "use strict" {
			// strings like 'copy of your chats' never match the scheme shape; anything that does is a link.
			t.Errorf("app.js has a link scheme %q", s)
		}
	}
	if !bytes.Contains(js, []byte("whatsapp://send?phone=")) {
		t.Error("the page opens a chat in WhatsApp by phone number")
	}
}

// wa admin on a real port: the link carries the key, the key works, a
// second one on the same port says so, and Ctrl-C (a cancelled context) stops it.
func TestRunAdmin(t *testing.T) {
	var opened []string
	oldOpen := adminOpen
	adminOpen = func(link string) { opened = append(opened, link) }
	defer func() { adminOpen = oldOpen }()
	adminUseFake(t, func(_ context.Context, _ string, _ []string, w io.Writer) error {
		io.WriteString(w, `{"ok":1}`)
		return nil
	})
	t.Setenv("WA_STATE_FILE", filepath.Join(t.TempDir(), "state", "state.json"))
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
		done <- runAdmin(ctx, out, nil, "", nil, opts{port: port, print: true}, time.Time{}, time.Time{})
	}()
	var link string
	for i := 0; i < 100 && link == ""; i++ {
		time.Sleep(20 * time.Millisecond)
		if m := regexp.MustCompile(`http://127\.0\.0\.1:\d+/\?t=[0-9a-f]{64}`).FindString(out.String()); m != "" {
			link = m
		}
	}
	if link == "" {
		t.Fatalf("no link printed: %q", out.String())
	}
	if !strings.Contains(link, ":"+strconv.Itoa(port)+"/") {
		t.Errorf("link %s is not on port %d", link, port)
	}
	jar := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := jar.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cookies := resp.Cookies()
	if resp.StatusCode != http.StatusSeeOther || len(cookies) != 1 {
		t.Fatalf("the link: %d, %d cookies", resp.StatusCode, len(cookies))
	}
	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/api/digest", nil)
	req.AddCookie(cookies[0])
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || strings.TrimSpace(string(body)) != `{"ok":1}` {
		t.Errorf("api with the cookie: %d %s", resp.StatusCode, body)
	}
	resp, err = http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/api/digest")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("api without the cookie: %d", resp.StatusCode)
	}
	// The same port twice: it is the same page, so there is nothing to start.
	again, stopAgain := context.WithTimeout(context.Background(), 2*time.Second)
	var second bytes.Buffer
	err = runAdmin(again, &second, nil, "", nil, opts{port: port, print: true}, time.Time{}, time.Time{})
	stopAgain()
	if err != nil || !strings.Contains(second.String(), "already running") {
		t.Errorf("a second wa admin on the same port: %v %q", err, second.String())
	}
	// A service never takes the port of a page that has it.
	again, stopAgain = context.WithTimeout(context.Background(), 2*time.Second)
	err = runAdmin(again, io.Discard, nil, "", nil, opts{port: port, service: true}, time.Time{}, time.Time{})
	stopAgain()
	if err == nil || !strings.Contains(err.Error(), "port") {
		t.Errorf("a second service on the same port: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stopping: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wa admin did not stop")
	}
	// Without --print the link is opened in the browser, once, and with it never.
	if len(opened) != 0 {
		t.Errorf("--print opened %v", opened)
	}
	l2, _ := net.Listen("tcp", "127.0.0.1:0")
	port2 := l2.Addr().(*net.TCPAddr).Port
	l2.Close()
	brief, stopBrief := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stopBrief()
	var shown bytes.Buffer
	if err := runAdmin(brief, &shown, nil, "", nil, opts{port: port2}, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	// The browser gets the link with the key; the terminal gets the address only.
	if len(opened) != 1 || !strings.Contains(opened[0], ":"+strconv.Itoa(port2)+"/?t=") || strings.Contains(shown.String(), "?t=") ||
		!strings.Contains(shown.String(), "http://127.0.0.1:"+strconv.Itoa(port2)+"/") {
		t.Errorf("opened %v, printed %q", opened, shown.String())
	}
	if len(opened) == 1 && !strings.Contains(opened[0], adminKeyOnDisk(t)) {
		t.Errorf("the link carries the key kept in the state directory")
	}
	// Usage errors, also through the flags.
	for _, args := range [][]string{{"--port", "70000"}, {"--port", "-5"}, {"--port", "x"}, {"extra"}} {
		short, stop := context.WithTimeout(context.Background(), 2*time.Second)
		err := run(short, "admin", args, io.Discard)
		stop()
		if !errors.Is(err, errUsage) {
			t.Errorf("wa admin %v: %v", args, err)
		}
	}
	if !strings.Contains(helpText(), "wa admin") || !commands["admin"].noStore {
		t.Error("wa admin is in the help, and needs no snapshot to start")
	}
	for _, c := range []struct {
		pos []string
		o   opts
	}{{[]string{"extra"}, opts{}}, {nil, opts{port: 70000}}, {nil, opts{port: -1}}} {
		// A regression would start a server: let it stop by itself.
		short, stop := context.WithTimeout(context.Background(), 2*time.Second)
		err := runAdmin(short, io.Discard, nil, "", c.pos, c.o, time.Time{}, time.Time{})
		stop()
		if !errors.Is(err, errUsage) {
			t.Errorf("%v %+v: %v", c.pos, c.o, err)
		}
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// adminKeyOnDisk is the key in the state directory of this test.
func adminKeyOnDisk(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(filepath.Dir(os.Getenv("WA_STATE_FILE")), adminTokenFile))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}
