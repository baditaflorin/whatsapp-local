package main

// wa admin: a page on this Mac that shows your WhatsApp at a glance. It reads,
// and it may change wa's own state file in seven ways, nothing else. The server
// listens on 127.0.0.1, wants a key that lives in the state directory (the
// link wa admin prints carries it), refuses a Host that is not its own address
// and requests that come from another site, and answers GET requests for a
// fixed list of read-only wa commands (adminRoutes): the same commands, run in
// this process, that the terminal and the MCP server use, so the page and the
// terminal never disagree. The only POST it takes is /api/act/NAME for the
// fixed list adminActs (admin_acts.go: done, draft edit, draft drop, draft
// opened), behind more guards. It never sends a message, opens WhatsApp, lets
// anyone into a group, refreshes the snapshot or runs SQL. Chat text goes out
// as JSON and the page shows it as plain text (see adminpage/app.js).

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

//go:embed adminpage/index.html adminpage/app.js adminpage/app.css
var adminPage embed.FS

// adminNoticeEvery is how often the always-on page looks for something new to say.
var adminNoticeEvery = 5 * time.Minute

// adminNoticesRun is the loop of desktop notices that the always-on page starts; tests replace it.
var adminNoticesRun = adminNotices

const (
	adminDefaultPort = 8765
	adminCookie      = "wa_admin"
	adminTokenFile   = "admin-token"
	adminMaxBody     = 8 << 20
	adminMaxParallel = 3
	adminTimeout     = 60 * time.Second
)

func init() {
	commands["admin"] = command{
		usage: "  wa admin   [--port N] [--print]  a page on this Mac that shows your WhatsApp at a glance: waiting,\n" +
			"                                  join requests, drafts, chats, search. 127.0.0.1 only, behind a key; changes only\n" +
			"                                  wa's own state file, never opens or sends anything\n" +
			"  wa admin   --demo [--port N]     the same page on invented people and numbers, for filming or showing it:\n" +
			"                                  never reads your chats (default port 8766)\n" +
			"  wa admin   --private [--port N]  your own chats with names, numbers and messages hidden on the server,\n" +
			"                                  read-only, no way to show them (default port 8767); the page's\n" +
			"                                  Private view link does the same for a page that can switch back\n",
		noStore: true,
		run:     runAdmin,
	}
}

// adminRun runs one wa command for the page; tests replace it.
var adminRun = run

// adminOpen opens the page in the default browser; tests replace it.
var adminOpen = func(link string) { exec.Command("open", link).Start() }

// adminParam is one query parameter a route accepts.
type adminParam struct {
	name     string
	kind     int      // adminEnum, adminLimit or adminText
	enum     []string // the values an adminEnum takes
	flag     bool     // passed as --name=value; otherwise as the one argument after "--"
	required bool
}

const (
	adminEnum = iota
	adminLimit
	adminText
)

// adminRoute is one GET /api/NAME: the wa command it runs with --json, its
// fixed arguments and the parameters it takes.
type adminRoute struct {
	cmd    string
	verb   []string
	fixed  []string
	params []adminParam
}

var adminRoutes = map[string]adminRoute{
	"status":    {cmd: "status"},
	"schema":    {cmd: "schema"},
	"digest":    {cmd: "digest"},
	"daily":     {cmd: "daily", fixed: []string{"--since", "30d"}},
	"inbox":     {cmd: "inbox", fixed: []string{"--limit", "100"}},
	"followup":  {cmd: "followup", fixed: []string{"--limit", "50"}},
	"unread":    {cmd: "unread", fixed: []string{"--limit", "50"}},
	"requests":  {cmd: "requests"},
	"today":     {cmd: "today", fixed: []string{"--limit", "100"}},
	"doctor":    {cmd: "doctor"},
	"drafts":    {cmd: "draft", verb: []string{"ls"}},
	"campaigns": {cmd: "campaign", verb: []string{"ls"}},
	"promises":  {cmd: "promises", fixed: []string{"--limit", "100"}},
	"chats": {cmd: "chats", params: []adminParam{
		{name: "kind", kind: adminEnum, enum: []string{"group", "person", "broadcast", "channel"}, flag: true},
		{name: "query", kind: adminText, flag: true},
		{name: "limit", kind: adminLimit, flag: true}}},
	"thread": {cmd: "thread", params: []adminParam{
		{name: "chat", kind: adminText, required: true},
		{name: "limit", kind: adminLimit, flag: true}}},
	"search": {cmd: "search", params: []adminParam{
		{name: "text", kind: adminText, required: true},
		{name: "since", kind: adminEnum, enum: []string{"7d", "30d", "90d", "365d"}, flag: true},
		{name: "limit", kind: adminLimit, flag: true}}},
}

// argv is the command and arguments for one request: the verb, --json, the
// fixed arguments, the flags the query asks for, then "--" and the one
// positional value, so that a chat named "-x" is a name and not a flag.
func (r adminRoute) argv(q url.Values) ([]string, error) {
	known := map[string]adminParam{}
	for _, p := range r.params {
		known[p.name] = p
	}
	for k := range q {
		if _, ok := known[k]; !ok {
			return nil, fmt.Errorf("%w: no parameter %q", errUsage, k)
		}
	}
	argv := append([]string{r.cmd}, r.verb...)
	argv = append(argv, "--json")
	argv = append(argv, r.fixed...)
	var positional []string
	for _, p := range r.params {
		vals := q[p.name]
		if len(vals) > 1 {
			return nil, fmt.Errorf("%w: %s is given %d times", errUsage, p.name, len(vals))
		}
		v := ""
		if len(vals) == 1 {
			v = vals[0]
		}
		if v == "" {
			if p.required {
				return nil, fmt.Errorf("%w: %s is needed", errUsage, p.name)
			}
			continue
		}
		switch p.kind {
		case adminEnum:
			ok := false
			for _, e := range p.enum {
				ok = ok || e == v
			}
			if !ok {
				return nil, fmt.Errorf("%w: %s is one of %s", errUsage, p.name, strings.Join(p.enum, ", "))
			}
		case adminLimit:
			if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 200 {
				return nil, fmt.Errorf("%w: %s is a number from 1 to 200", errUsage, p.name)
			}
		case adminText:
			if err := adminLine(p.name, v); err != nil {
				return nil, err
			}
		}
		if p.flag {
			argv = append(argv, "--"+p.name+"="+v)
		} else {
			positional = append(positional, v)
		}
	}
	if len(positional) > 0 {
		argv = append(argv, "--")
		argv = append(argv, positional...)
	}
	return argv, nil
}

// adminLineMax is the most characters of a name, a search or a snooze.
const adminLineMax = 200

// adminLine checks a value that is one short line: at most adminLineMax
// characters, no NUL, CR or LF. The reads and the actions share it.
func adminLine(name, v string) error {
	if utf8.RuneCountInString(v) > adminLineMax || strings.ContainsAny(v, "\x00\r\n") {
		return fmt.Errorf("%w: %s is at most 200 characters on one line", errUsage, name)
	}
	return nil
}

// adminServer answers the page and its API.
type adminServer struct {
	token string
	// cookie is the name of the key cookie. The demo page uses its own, because
	// cookies are shared by every port of 127.0.0.1: it must not replace the
	// real page's key.
	cookie string
	// demo marks the page as invented data (see admin_demo.go).
	demo bool
	// private is the private view with no way off; without it the view is
	// the cookie's (see admin_private.go). priv is what hides the names.
	private bool
	priv    *privacy
	hosts   map[string]bool
	slots   chan struct{}
	// act is the lock of the actions: one runs at a time. A channel, so that
	// a request that gives up stops waiting for it.
	act chan struct{}
}

func newAdminServer(token string, port int) *adminServer {
	p := strconv.Itoa(port)
	return &adminServer{
		token:  token,
		cookie: adminCookie,
		priv:   newPrivacy(),
		hosts:  map[string]bool{"127.0.0.1:" + p: true, "localhost:" + p: true},
		slots:  make(chan struct{}, adminMaxParallel),
		act:    make(chan struct{}, 1),
	}
}

const adminCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func (a *adminServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", adminCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	// A request that names another host is a DNS-rebinding page asking
	// 127.0.0.1 for what only this page may read.
	if !a.hosts[r.Host] {
		http.Error(w, "wa admin answers on its own address only", http.StatusForbidden)
		return
	}
	// The page reads with GET and HEAD. The one thing it may POST is an
	// action, and an action takes nothing else.
	isAct := adminIsActPath(r.URL.Path)
	switch {
	case isAct && r.Method != http.MethodPost:
		h.Set("Allow", "POST")
		http.Error(w, "an action is a POST", http.StatusMethodNotAllowed)
		return
	case !isAct && r.Method != http.MethodGet && r.Method != http.MethodHead:
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "only GET: this page reads, and its actions are POSTs to /api/act/", http.StatusMethodNotAllowed)
		return
	}
	if !adminSiteOK(r) {
		http.Error(w, "another site may not ask for this", http.StatusForbidden)
		return
	}
	if isAct && !adminOriginOK(r) {
		http.Error(w, "an action must come from this page's own origin", http.StatusForbidden)
		return
	}
	// wa admin asks whether the page on a port is its own: the answer is a
	// keyed hash of the nonce it sent, so the key itself never crosses.
	if n := r.URL.Query().Get(adminProbeParam); r.URL.Path == "/" && n != "" {
		if !adminNonceRE.MatchString(n) {
			http.Error(w, "bad nonce", http.StatusBadRequest)
			return
		}
		h.Set("X-Wa-Proof", adminProof(a.token, n))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// The link wa admin prints carries the key once; it becomes a cookie
	// that only this site sends back.
	if t := r.URL.Query().Get("t"); r.URL.Path == "/" && t != "" {
		if !a.same(t) {
			http.Error(w, "that is not this wa admin's key: open the link it printed", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: a.cookie, Value: a.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 365 * 24 * 3600})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if c, err := r.Cookie(a.cookie); err != nil || !a.same(c.Value) {
		http.Error(w, "open the link `wa admin` printed: it carries the key", http.StatusUnauthorized)
		return
	}
	switch {
	case isAct:
		if a.isPrivate(r) {
			adminJSON(w, http.StatusForbidden, map[string]string{"error": "The private view is read-only: switch it off to change anything."})
			return
		}
		a.serveAct(w, r)
	case r.URL.Path == adminPrivateOn || r.URL.Path == adminPrivateOff:
		a.servePrivateSwitch(w, r)
	case r.URL.Path == "/":
		a.asset(w, r, "adminpage/index.html", "text/html; charset=utf-8")
	case r.URL.Path == "/app.js":
		a.asset(w, r, "adminpage/app.js", "text/javascript; charset=utf-8")
	case r.URL.Path == "/app.css":
		a.asset(w, r, "adminpage/app.css", "text/css; charset=utf-8")
	case strings.HasPrefix(r.URL.Path, "/api/"):
		a.api(w, r, strings.TrimPrefix(r.URL.Path, "/api/"))
	default:
		http.NotFound(w, r)
	}
}

func (a *adminServer) same(got string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(a.token)) == 1
}

func (a *adminServer) asset(w http.ResponseWriter, r *http.Request, name, typ string) {
	b, err := adminPage.ReadFile(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if name == "adminpage/index.html" {
		// The page learns which view it is in from the server, in the one
		// place it can trust: its own first bytes.
		var marks []string
		if a.demo {
			marks = append(marks, adminDemoMeta)
		}
		switch {
		case a.private:
			marks = append(marks, adminPrivateMetaForced)
		case a.isPrivate(r):
			marks = append(marks, adminPrivateMeta)
		}
		if len(marks) > 0 {
			b = bytes.Replace(b, []byte("</head>"), []byte(strings.Join(marks, "\n")+"\n</head>"), 1)
		}
	}
	w.Header().Set("Content-Type", typ)
	w.Write(b)
}

func adminJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (a *adminServer) api(w http.ResponseWriter, r *http.Request, name string) {
	if name == adminCSRFPath {
		// The cookie is HttpOnly, so the page cannot read the key: it reads
		// this token, which is derived from the key and is not the key.
		adminJSON(w, http.StatusOK, map[string]string{"token": adminCSRF(a.token)})
		return
	}
	rt, ok := adminRoutes[name]
	if !ok {
		adminJSON(w, http.StatusNotFound, map[string]string{"error": "no such page data: " + name})
		return
	}
	private := a.isPrivate(r)
	q := r.URL.Query()
	if private {
		q = a.priv.Resolve(q) // the page asks for a chat by the label it was shown
	}
	argv, err := rt.argv(q)
	if err != nil {
		adminJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), adminTimeout)
	defer cancel()
	var buf bytes.Buffer
	if err := adminExec(ctx, argv, &buf); err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errUsage) {
			status = http.StatusBadRequest
		}
		msg := err.Error()
		if private {
			msg = "wa " + argv[0] + " could not do that (what it said is hidden in the private view)"
		}
		adminJSON(w, status, map[string]string{"error": msg})
		return
	}
	if buf.Len() > adminMaxBody {
		adminJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too much to show at once"})
		return
	}
	if !json.Valid(buf.Bytes()) {
		adminJSON(w, http.StatusBadGateway, map[string]string{"error": "wa " + argv[0] + " did not print JSON"})
		return
	}
	out := buf.Bytes()
	if private {
		red, err := a.priv.Redact(name, out)
		if err != nil {
			adminJSON(w, http.StatusBadGateway, map[string]string{"error": "the private view could not hide this, so it shows nothing"})
			return
		}
		out = red
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(out)
}

// adminExec runs one wa command in this process; a panic is an error.
func adminExec(ctx context.Context, argv []string, w io.Writer) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("wa %s failed: %v", argv[0], p)
		}
	}()
	return adminRun(ctx, argv[0], argv[1:], w)
}

// adminToken is the key of the page: 32 random bytes in the state directory,
// made once, readable by you only.
func adminToken(dir string) (string, error) {
	path := filepath.Join(dir, adminTokenFile)
	if b, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(b)); len(t) == 64 {
			if _, err := hex.DecodeString(t); err == nil {
				return t, nil
			}
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	t := hex.EncodeToString(raw)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(t+"\n"), 0o600); err != nil {
		return "", err
	}
	return t, nil
}

// adminListen binds 127.0.0.1 only: not the network, not another user's view.
func adminListen(port int) (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
}

func runAdmin(ctx context.Context, w io.Writer, _ *store.Store, dir string, pos []string, o opts, _, _ time.Time) error {
	const usageLine = "wa admin [install|uninstall] [--port N] [--print] [--quiet]"
	if len(pos) > 1 {
		return fmt.Errorf("%w: %s", errUsage, usageLine)
	}
	if o.port < 0 || o.port > 65535 {
		return fmt.Errorf("%w: --port is a number from 1 to 65535", errUsage)
	}
	if o.demo {
		if len(pos) != 0 || o.service {
			return fmt.Errorf("%w: wa admin --demo [--private] [--port N] [--print]", errUsage)
		}
		return runAdminDemo(ctx, w, o)
	}
	if o.private && (len(pos) != 0 || o.service) {
		return fmt.Errorf("%w: wa admin --private [--port N] [--print]", errUsage)
	}
	if len(pos) == 1 {
		switch pos[0] {
		case "install":
			return adminInstall(ctx, w, o)
		case "uninstall":
			return adminUninstall(ctx, w)
		}
		return fmt.Errorf("%w: %s", errUsage, usageLine)
	}
	port := or(o.port, adminDefaultPort)
	if o.private {
		port = or(o.port, adminPrivatePort)
	}
	token, err := adminToken(filepath.Dir(drafts.DefaultPath()))
	if err != nil {
		return err
	}
	ln, err := adminListen(port)
	if err != nil {
		// The always-on page may be the one that has the port: then there is
		// nothing to start, only to open.
		// Never for the private view: what holds the port may be the page that
		// shows your chats, and opening it would pass it off as private.
		if !o.service && !o.private && adminProbe(ctx, port, token) {
			link := fmt.Sprintf("http://127.0.0.1:%d/?t=%s", port, token)
			if o.print {
				fmt.Fprintf(w, "wa admin: already running: %s\n", link)
				return nil
			}
			fmt.Fprintf(w, "wa admin: already running at http://127.0.0.1:%d/ ; opening it with your key\n", port)
			adminOpen(link)
			return nil
		}
		return fmt.Errorf("port %d: %v (is another wa admin running? try --port N)", port, err)
	}
	link := fmt.Sprintf("http://127.0.0.1:%d/?t=%s", ln.Addr().(*net.TCPAddr).Port, token)
	switch {
	case o.service:
		// The log of a launchd agent is a file: it must not hold the key.
		fmt.Fprintf(w, "wa admin: serving 127.0.0.1:%d as the always-on page (changes only wa's own state file)\n", ln.Addr().(*net.TCPAddr).Port)
	case o.private && o.print:
		fmt.Fprintf(w, "wa admin --private: %s\n%s Ctrl-C stops it.\n", link, adminPrivatePromise)
	case o.private:
		fmt.Fprintf(w, "wa admin --private: http://127.0.0.1:%d/ , opening it with your key (--print shows the link)\n%s Ctrl-C stops it.\n", ln.Addr().(*net.TCPAddr).Port, adminPrivatePromise)
		adminOpen(link)
	case o.print:
		fmt.Fprintf(w, "wa admin: %s\n%s Ctrl-C stops it.\n", link, adminPromise)
	default:
		fmt.Fprintf(w, "wa admin: http://127.0.0.1:%d/ , opening it with your key (wa admin --print shows the link)\n%s Ctrl-C stops it.\n", ln.Addr().(*net.TCPAddr).Port, adminPromise)
		adminOpen(link)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if o.service && !o.quiet {
		go adminNoticesRun(ctx, dir, adminNoticeEvery, os.Stderr)
	}
	srv := newAdminServer(token, ln.Addr().(*net.TCPAddr).Port)
	srv.private = o.private
	return adminServe(ctx, ln, srv)
}

// adminServe serves the page on ln until ctx ends.
func adminServe(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		down, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(down)
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// adminPromise is what wa admin says it does, in its startup text.
const adminPromise = "On this Mac only. The page changes only wa's own state file (done marks, drafts) and never opens or sends anything."

// adminRouteNames is the sorted names of adminRoutes, for tests and messages.
func adminRouteNames() []string {
	names := make([]string, 0, len(adminRoutes))
	for n := range adminRoutes {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
