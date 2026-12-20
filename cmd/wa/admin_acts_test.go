package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

const adminTestOrigin = "http://" + adminTestHost

// adminPost is an action the way the page sends it: its own Host and Origin,
// the key cookie, the token, JSON and the page's own Sec-Fetch-Site. A test
// changes one thing with mod.
func adminPost(t *testing.T, srv *adminServer, target, body string, mod ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Host = adminTestHost
	req.AddCookie(&http.Cookie{Name: adminCookie, Value: adminTestToken})
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", adminTestOrigin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(adminCSRFHeader, adminCSRF(adminTestToken))
	for _, m := range mod {
		m(req)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// actCalls records what the runner is asked, and answers with out.
type actCalls struct {
	mu    sync.Mutex
	calls []string
}

func (c *actCalls) n() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func (c *actCalls) last() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		return ""
	}
	return c.calls[len(c.calls)-1]
}

func actUseFake(t *testing.T, out string) *actCalls {
	t.Helper()
	c := &actCalls{}
	adminUseFake(t, func(_ context.Context, cmd string, args []string, w io.Writer) error {
		c.mu.Lock()
		c.calls = append(c.calls, strings.Join(append([]string{cmd}, args...), "|"))
		c.mu.Unlock()
		io.WriteString(w, out)
		return nil
	})
	return c
}

func actBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("%d %q: %v", rec.Code, rec.Body.String(), err)
	}
	return m
}

// The page may run these seven actions and no other.
func TestAdminActsArePinned(t *testing.T) {
	var names []string
	for n := range adminActs {
		names = append(names, n)
	}
	sort.Strings(names)
	if got := strings.Join(names, " "); got != "chat_opened done draft_drop draft_edit draft_opened suggest_accept suggest_drop" {
		t.Fatalf("the page's actions are %q: adding one needs the user's say-so and this test", got)
	}
	for name, want := range map[string]string{"done": "done", "draft_edit": "draft edit", "draft_drop": "draft drop", "draft_opened": "draft opened",
		"chat_opened": "pace opened", "suggest_accept": "suggest accept", "suggest_drop": "suggest drop"} {
		tl := adminActs[name].tool
		got := strings.TrimSpace(tl.cmd + " " + strings.Join(tl.verb, " "))
		if got != want {
			t.Errorf("action %s runs wa %s, want wa %s", name, got, want)
		}
		if !tl.write || !adminActCommands[want] {
			t.Errorf("action %s: write %v, allowed %v", name, tl.write, adminActCommands[want])
		}
	}
	if len(adminActCommands) != 7 {
		t.Errorf("%d command lines are allowed: %v", len(adminActCommands), adminActCommands)
	}
}

// The three actions that are MCP tools use the tool's own definition; the
// others are not tools: their id is the id of draft edit, and chat_opened's
// chat is the chat argument the tools share.
func TestAdminActsShareTheMCPDefinitions(t *testing.T) {
	for _, name := range []string{"done", "draft_edit", "draft_drop"} {
		tl, ok := mcpFind(name)
		if !ok || !reflect.DeepEqual(adminActs[name].tool, tl) {
			t.Errorf("action %s does not use MCP tool %s", name, name)
		}
	}
	for _, n := range []string{"draft_opened", "chat_opened", "suggest_accept", "suggest_drop"} {
		if _, ok := mcpFind(n); ok {
			t.Errorf("%s is an MCP tool", n)
		}
	}
	edit, _ := mcpFind("draft_edit")
	id, _ := edit.arg("id")
	for _, n := range []string{"draft_opened", "suggest_accept", "suggest_drop"} {
		if got := adminActs[n].tool.args; !reflect.DeepEqual(got, []mcpArg{id}) {
			t.Errorf("%s takes %+v, want draft_edit's id %+v", n, got, id)
		}
	}
	if got := adminActs["chat_opened"].tool.args; !reflect.DeepEqual(got, []mcpArg{mcpChatPos}) {
		t.Errorf("chat_opened takes %+v, want the shared chat argument", got)
	}
	if got := adminActs["draft_drop"].listed; !reflect.DeepEqual(got, map[string]string{"id": "ids"}) {
		t.Errorf("draft_drop's id is %v", got)
	}
	// The same words as the tools make, for the same arguments.
	done, _ := mcpFind("done")
	want, _ := done.argv(map[string]any{"chat": "Alex", "snooze": "3d", "undo": true})
	got, err := adminActs["done"].argv(adminActIn{Chat: ptr("Alex"), Snooze: ptr("3d"), Undo: ptr(true)})
	if err != nil || !reflect.DeepEqual(got, append([]string{"done"}, want...)) {
		t.Errorf("done: %q %v, MCP %q", got, err, want)
	}
}

func ptr[T any](v T) *T { return &v }

func TestAdminActArgv(t *testing.T) {
	cases := []struct {
		act  string
		in   adminActIn
		want string // argv joined by "|", or "!text" for an error that has text
	}{
		{"done", adminActIn{Chat: ptr("Alex")}, "done|Alex|--json"},
		{"done", adminActIn{Chat: ptr("Alex"), Snooze: ptr("3d")}, "done|Alex|--snooze|3d|--json"},
		{"done", adminActIn{Chat: ptr("Alex"), Snooze: ptr("2026-12-20"), Undo: ptr(true)}, "done|Alex|--snooze|2026-12-20|--undo|--json"},
		{"done", adminActIn{Chat: ptr("Alex"), Undo: ptr(false)}, "done|Alex|--json"},
		{"done", adminActIn{Chat: ptr("40700000001@s.whatsapp.net")}, "done|40700000001@s.whatsapp.net|--json"},
		{"draft_edit", adminActIn{ID: ptr(4), Text: ptr("Hi\nthere")}, "draft|edit|4|--text|Hi\nthere|--json"},
		{"draft_drop", adminActIn{ID: ptr(7)}, "draft|drop|7|--json"},
		{"draft_opened", adminActIn{ID: ptr(7)}, "draft|opened|7|--json"},
		{"chat_opened", adminActIn{Chat: ptr("+40700000001")}, "pace|opened|+40700000001|--json"},
		{"suggest_accept", adminActIn{ID: ptr(3)}, "suggest|accept|3|--json"},
		{"suggest_drop", adminActIn{ID: ptr(3)}, "suggest|drop|3|--json"},
		{"suggest_accept", adminActIn{}, "!suggest_accept needs id"},
		{"suggest_drop", adminActIn{ID: ptr(1), Text: ptr("x")}, "!does not take that field (it takes: id)"},
		// A value that starts with "-" is a value: after "--" for a name, after its flag for a text or a snooze.
		{"done", adminActIn{Chat: ptr("--help")}, "done|--|--help|--json"},
		{"done", adminActIn{Chat: ptr("-x")}, "done|--|-x|--json"},
		{"done", adminActIn{Chat: ptr("--json")}, "done|--|--json|--json"},
		{"done", adminActIn{Chat: ptr("--")}, "done|--|--|--json"},
		{"done", adminActIn{Chat: ptr("-")}, "done|--|-|--json"},
		{"done", adminActIn{Chat: ptr("Alex"), Snooze: ptr("-1d")}, "done|Alex|--snooze|-1d|--json"},
		{"done", adminActIn{Chat: ptr("Alex"), Snooze: ptr("--undo")}, "done|Alex|--snooze|--undo|--json"},
		{"draft_edit", adminActIn{ID: ptr(4), Text: ptr("--force")}, "draft|edit|4|--text|--force|--json"},
		{"draft_edit", adminActIn{ID: ptr(4), Text: ptr("--text")}, "draft|edit|4|--text|--text|--json"},
		{"draft_edit", adminActIn{ID: ptr(-5), Text: ptr("x")}, "draft|edit|--|-5|--text|x|--json"},
		// Not enough, too much, the wrong action's fields.
		{"done", adminActIn{}, "!done needs chat"},
		{"done", adminActIn{Chat: ptr("")}, "!chat is empty"},
		{"done", adminActIn{Chat: ptr("Alex"), Text: ptr("x")}, "!does not take that field (it takes: chat, snooze, undo)"},
		{"done", adminActIn{Chat: ptr("Alex"), ID: ptr(1)}, "!does not take that field"},
		{"draft_edit", adminActIn{ID: ptr(4)}, "!draft_edit needs text"},
		{"draft_edit", adminActIn{Text: ptr("x")}, "!draft_edit needs id"},
		{"draft_edit", adminActIn{ID: ptr(4), Text: ptr("")}, "!text is empty"},
		{"draft_edit", adminActIn{ID: ptr(4), Text: ptr("-")}, `!give the text itself, not "-"`},
		{"draft_edit", adminActIn{ID: ptr(4), Text: ptr("x"), Chat: ptr("Alex")}, "!does not take that field (it takes: id, text)"},
		{"draft_drop", adminActIn{}, "!draft_drop needs ids"},
		{"draft_drop", adminActIn{ID: ptr(1), Chat: ptr("Alex")}, "!does not take that field (it takes: id)"},
		{"draft_opened", adminActIn{}, "!draft_opened needs id"},
		{"draft_opened", adminActIn{ID: ptr(1), Text: ptr("x")}, "!does not take that field (it takes: id)"},
		{"chat_opened", adminActIn{}, "!chat_opened needs chat"},
		{"chat_opened", adminActIn{Chat: ptr("+40700000001"), ID: ptr(1)}, "!does not take that field (it takes: chat)"},
		{"chat_opened", adminActIn{Chat: ptr("+40700000001"), Undo: ptr(true)}, "!does not take that field (it takes: chat)"},
		// Limits.
		{"done", adminActIn{Chat: ptr(strings.Repeat("x", 201))}, "!chat is at most 200 characters on one line"},
		{"done", adminActIn{Chat: ptr(strings.Repeat("é", 200))}, "done|" + strings.Repeat("é", 200) + "|--json"},
		{"done", adminActIn{Chat: ptr("a\nb")}, "!one line"},
		{"done", adminActIn{Chat: ptr("a\rb")}, "!one line"},
		{"done", adminActIn{Chat: ptr("a\x00b")}, "!one line"},
		{"done", adminActIn{Chat: ptr("Alex"), Snooze: ptr(strings.Repeat("1", 201))}, "!snooze is at most 200 characters on one line"},
		{"done", adminActIn{Chat: ptr("Alex"), Snooze: ptr("3\nd")}, "!snooze is at most 200"},
		{"draft_edit", adminActIn{ID: ptr(4), Text: ptr(strings.Repeat("é", 4000))}, "draft|edit|4|--text|" + strings.Repeat("é", 4000) + "|--json"},
		{"draft_edit", adminActIn{ID: ptr(4), Text: ptr(strings.Repeat("x", 4001))}, "!text is at most 4000 characters"},
		{"draft_edit", adminActIn{ID: ptr(4), Text: ptr("a\x00b")}, "!no NUL"},
	}
	for _, c := range cases {
		argv, err := adminActs[c.act].argv(c.in)
		if strings.HasPrefix(c.want, "!") {
			if err == nil || !errors.Is(err, errUsage) || !strings.Contains(err.Error(), c.want[1:]) {
				t.Errorf("%s %+v: want a usage error with %q, got %q / %v", c.act, c.in, c.want[1:], argv, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s %+v: %v", c.act, c.in, err)
			continue
		}
		if got := strings.Join(argv, "|"); got != c.want {
			t.Errorf("%s %+v:\n got %q\nwant %q", c.act, c.in, got, c.want)
		}
	}
}

// Whatever a body says, an action's command is one of the seven, and none of
// them is a command the MCP server forbids except the ones that are the page's
// own (draft opened, pace opened). A value that is the name of another command is a value.
func TestAdminActsNeverReachForbiddenCommands(t *testing.T) {
	never := map[string]bool{"open": true, "refresh": true, "schedule": true, "admin": true, "notify": true, "sql": true,
		"schema": true, "mcp": true, "status": true, "doctor": true, "version": true}
	words := []string{"open", "refresh", "schedule", "admin", "notify", "sql", "sync", "add", "mcp", "--", "-", "--force", "draft open",
		"draft", "--print", "--next", "--json", "--service", "install"}
	for name, act := range adminActs {
		for _, w := range words {
			ins := []adminActIn{{Chat: ptr(w), Snooze: ptr(w), Undo: ptr(true)}, {ID: ptr(3), Text: ptr(w)}, {ID: ptr(3)}, {Chat: ptr(w)}}
			for _, in := range ins {
				argv, err := act.argv(in)
				if err != nil {
					continue
				}
				if !adminActAllowed(argv) {
					t.Errorf("%s %+v: argv %q is not allowed", name, in, argv)
				}
				if never[argv[0]] || argv[0] != "done" && argv[0] != "draft" && argv[0] != "suggest" && argv[0] != "pace" {
					t.Errorf("%s %+v runs wa %s", name, in, argv[0])
				}
				if (argv[0] == "draft" || argv[0] == "suggest" || argv[0] == "pace") && argv[1] != act.tool.verb[0] {
					t.Errorf("%s %+v: verb %q, not %q", name, in, argv[1], act.tool.verb[0])
				}
				// The MCP server refuses wa draft opened, pace opened and suggest accept/drop, nothing else of these.
				if forbidden := mcpForbidden(argv[0], argv[1:]); forbidden != (name == "draft_opened" || name == "chat_opened" || name == "suggest_accept" || name == "suggest_drop") {
					t.Errorf("%s %+v: mcpForbidden(%q) = %v", name, in, argv, forbidden)
				}
			}
		}
	}
	for _, c := range []struct {
		argv []string
		want bool
	}{
		{[]string{"done", "Alex"}, true}, {[]string{"draft", "edit", "1"}, true}, {[]string{"draft", "drop", "1"}, true},
		{[]string{"draft", "opened", "1"}, true}, {[]string{"pace", "opened", "+40700000001"}, true},
		{[]string{"pace"}, false}, {[]string{"pace", "--json"}, false}, {[]string{"pace", "opened-not"}, false},
		{[]string{"suggest", "accept", "1"}, true}, {[]string{"suggest", "drop", "1"}, true},
		{[]string{"suggest", "add", "Alex"}, false}, {[]string{"suggest", "ls"}, false}, {[]string{"suggest", "show", "1"}, false}, {[]string{"suggest"}, false},
		{[]string{"draft", "open", "1"}, false}, {[]string{"draft", "sync"}, false}, {[]string{"draft", "add", "Alex"}, false},
		{[]string{"draft", "ls"}, false}, {[]string{"draft"}, false}, {[]string{"open", "Alex"}, false}, {[]string{"refresh"}, false},
		{[]string{"sql", "select 1"}, false}, {[]string{"schedule", "on"}, false}, {[]string{"admin"}, false}, {[]string{"notify"}, false},
		{[]string{"template", "add", "x"}, false}, {[]string{"campaign", "add", "x"}, false}, {nil, false},
	} {
		if got := adminActAllowed(c.argv); got != c.want {
			t.Errorf("adminActAllowed(%q) = %v, want %v", c.argv, got, c.want)
		}
	}
}

// Even a table that was edited to name another command never runs it: the
// server checks the command line itself.
func TestAdminActsTableIsNotTrusted(t *testing.T) {
	srv := newAdminServer(adminTestToken, 8765)
	calls := actUseFake(t, "x")
	for name, tl := range map[string]mcpTool{
		"evil_open":    {name: "evil_open", cmd: "open", args: []mcpArg{mcpChatPos}},
		"evil_refresh": {name: "evil_refresh", cmd: "refresh", args: []mcpArg{mcpChatPos}},
		"evil_sync":    {name: "evil_sync", cmd: "draft", verb: []string{"sync"}, args: []mcpArg{mcpChatPos}},
		"evil_dopen":   {name: "evil_dopen", cmd: "draft", verb: []string{"open"}, args: []mcpArg{mcpChatPos}},
		"evil_dadd":    {name: "evil_dadd", cmd: "draft", verb: []string{"add"}, args: []mcpArg{mcpChatPos}},
		"evil_sql":     {name: "evil_sql", cmd: "sql", args: []mcpArg{mcpChatPos}},
		"evil_admin":   {name: "evil_admin", cmd: "admin", args: []mcpArg{mcpChatPos}},
	} {
		adminActs[name] = adminAct{tool: tl}
		t.Cleanup(func() { delete(adminActs, name) })
		rec := adminPost(t, srv, "/api/act/"+name, `{"chat":"Alex"}`)
		if rec.Code != http.StatusForbidden || calls.n() != 0 || !strings.Contains(rec.Body.String(), "not one of the page's actions") {
			t.Errorf("%s: %d %s, %d runs", name, rec.Code, rec.Body.String(), calls.n())
		}
	}
}

func TestAdminActGuards(t *testing.T) {
	srv := newAdminServer(adminTestToken, 8765)
	calls := actUseFake(t, "marked\n")
	const target = "/api/act/done"
	const body = `{"chat":"Alex"}`
	set := func(k, v string) func(*http.Request) { return func(r *http.Request) { r.Header.Set(k, v) } }
	del := func(k string) func(*http.Request) { return func(r *http.Request) { r.Header.Del(k) } }
	add := func(k, v string) func(*http.Request) { return func(r *http.Request) { r.Header.Add(k, v) } }
	host := func(h string) func(*http.Request) { return func(r *http.Request) { r.Host = h } }

	// The good request, and what it says.
	rec := adminPost(t, srv, target, body)
	if got := actBody(t, rec); rec.Code != 200 || got["ok"] != true || got["output"] != "marked" || calls.last() != "done|Alex|--json" ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("the page's own request: %d %v, ran %q, %s", rec.Code, got, calls.last(), rec.Header().Get("Content-Type"))
	}
	calls.mu.Lock()
	calls.calls = nil
	calls.mu.Unlock()

	for _, c := range []struct {
		name string
		mod  []func(*http.Request)
		want int
	}{
		// Host and the key.
		{"another host (DNS rebinding)", []func(*http.Request){host("evil.example:8765")}, 403},
		{"the right host on another port", []func(*http.Request){host("127.0.0.1:9999")}, 403},
		{"localhost is its own name", []func(*http.Request){host("localhost:8765"), set("Origin", "http://localhost:8765")}, 200},
		{"no key cookie", []func(*http.Request){del("Cookie")}, 401},
		{"a wrong key cookie", []func(*http.Request){del("Cookie"), func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: adminCookie, Value: adminTestToken[:63] + "0"})
		}}, 401},
		// Sec-Fetch-Site: only the page itself.
		{"no Sec-Fetch-Site", []func(*http.Request){del("Sec-Fetch-Site")}, 403},
		{"Sec-Fetch-Site none (typed in the address bar)", []func(*http.Request){set("Sec-Fetch-Site", "none")}, 403},
		{"Sec-Fetch-Site same-site", []func(*http.Request){set("Sec-Fetch-Site", "same-site")}, 403},
		{"Sec-Fetch-Site cross-site", []func(*http.Request){set("Sec-Fetch-Site", "cross-site")}, 403},
		{"Sec-Fetch-Site empty", []func(*http.Request){set("Sec-Fetch-Site", "")}, 403},
		{"Sec-Fetch-Site in capitals", []func(*http.Request){set("Sec-Fetch-Site", "Same-Origin")}, 403},
		{"Sec-Fetch-Site twice", []func(*http.Request){add("Sec-Fetch-Site", "cross-site")}, 403},
		// Origin: absent is fine, present must be this page's.
		{"no Origin", []func(*http.Request){del("Origin")}, 200},
		{"Origin null", []func(*http.Request){set("Origin", "null")}, 403},
		{"Origin of another site", []func(*http.Request){set("Origin", "http://evil.example")}, 403},
		{"Origin of another port", []func(*http.Request){set("Origin", "http://127.0.0.1:9999")}, 403},
		{"Origin https", []func(*http.Request){set("Origin", "https://127.0.0.1:8765")}, 403},
		{"Origin localhost to a 127.0.0.1 page", []func(*http.Request){set("Origin", "http://localhost:8765")}, 403},
		{"Origin with a path", []func(*http.Request){set("Origin", adminTestOrigin+"/")}, 403},
		{"Origin twice", []func(*http.Request){add("Origin", "http://evil.example")}, 403},
		// The token.
		{"no token", []func(*http.Request){del(adminCSRFHeader)}, 403},
		{"an empty token", []func(*http.Request){set(adminCSRFHeader, "")}, 403},
		{"a wrong token", []func(*http.Request){set(adminCSRFHeader, strings.Repeat("0", 64))}, 403},
		{"a prefix of the token", []func(*http.Request){set(adminCSRFHeader, adminCSRF(adminTestToken)[:63])}, 403},
		{"the token and more", []func(*http.Request){set(adminCSRFHeader, adminCSRF(adminTestToken)+"0")}, 403},
		{"the token in capitals", []func(*http.Request){set(adminCSRFHeader, strings.ToUpper(adminCSRF(adminTestToken)))}, 403},
		{"the token of another key", []func(*http.Request){set(adminCSRFHeader, adminCSRF(strings.Repeat("f", 64)))}, 403},
		{"the key as the token", []func(*http.Request){set(adminCSRFHeader, adminTestToken)}, 403},
		{"the probe's proof as the token", []func(*http.Request){set(adminCSRFHeader, adminProof(adminTestToken, "00112233445566778899aabbccddeeff"))}, 403},
		{"the token twice", []func(*http.Request){add(adminCSRFHeader, adminCSRF(adminTestToken))}, 403},
		// The body's type.
		{"no content type", []func(*http.Request){del("Content-Type")}, 415},
		{"text/plain (a form can send it)", []func(*http.Request){set("Content-Type", "text/plain")}, 415},
		{"a form", []func(*http.Request){set("Content-Type", "application/x-www-form-urlencoded")}, 415},
		{"a multipart form", []func(*http.Request){set("Content-Type", "multipart/form-data; boundary=x")}, 415},
		{"another JSON type", []func(*http.Request){set("Content-Type", "application/json-patch+json")}, 415},
		{"json, not application/json", []func(*http.Request){set("Content-Type", "text/json")}, 415},
		{"a type that only starts like it", []func(*http.Request){set("Content-Type", "application/jsonx")}, 415},
		{"json with a charset", []func(*http.Request){set("Content-Type", "application/json; charset=utf-8")}, 200},
	} {
		before := calls.n()
		rec := adminPost(t, srv, target, body, c.mod...)
		if rec.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.name, rec.Code, c.want, strings.TrimSpace(rec.Body.String()))
		}
		if ran := calls.n() - before; (c.want == 200) != (ran == 1) || ran > 1 {
			t.Errorf("%s: %d, the runner ran %d times", c.name, rec.Code, ran)
		}
		// Whatever the answer, it carries the protective headers.
		for k, v := range map[string]string{"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY"} {
			if got := rec.Header().Get(k); got != v {
				t.Errorf("%s: header %s = %q, want %q", c.name, k, got, v)
			}
		}
	}
}

// The method decides first: an action is a POST and nothing else is.
func TestAdminActMethods(t *testing.T) {
	srv := newAdminServer(adminTestToken, 8765)
	calls := actUseFake(t, "x")
	for _, target := range []string{"/api/act/done", "/api/act/draft_edit", "/api/act/nope", "/api/act/", "/api/act"} {
		for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions, http.MethodPatch} {
			req := httptest.NewRequest(m, target, strings.NewReader(`{"chat":"Alex"}`))
			req.Host = adminTestHost
			req.AddCookie(&http.Cookie{Name: adminCookie, Value: adminTestToken})
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.Header.Set(adminCSRFHeader, adminCSRF(adminTestToken))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
				t.Errorf("%s %s: %d, Allow %q", m, target, rec.Code, rec.Header().Get("Allow"))
			}
		}
	}
	// Without the key a GET to an action is still a 405, not a way to learn the list.
	req := httptest.NewRequest(http.MethodGet, "/api/act/done", nil)
	req.Host = adminTestHost
	if rec := httptest.NewRecorder(); func() int { srv.ServeHTTP(rec, req); return rec.Code }() != http.StatusMethodNotAllowed {
		t.Error("a GET to an action without the key")
	}
	// Every other path takes GET and HEAD only: a POST there is a 405 with that Allow, key or not.
	targets := []string{"/", "/app.js", "/app.css", "/api/csrf", "/api/actions", "/api/act-done", "/api/acts/done", "/api/nope", "/nope", "/?probe=00112233445566778899aabbccddeeff"}
	for _, n := range adminRouteNames() {
		targets = append(targets, "/api/"+n)
	}
	for _, target := range targets {
		for _, mod := range []func(*http.Request){func(*http.Request) {}, func(r *http.Request) { r.Header.Del("Cookie") }} {
			rec := adminPost(t, srv, target, `{"chat":"Alex"}`, mod)
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("POST %s: %d, Allow %q", target, rec.Code, rec.Header().Get("Allow"))
			}
		}
	}
	if calls.n() != 0 {
		t.Errorf("the runner ran %d times", calls.n())
	}
}

// Which action, and what the body says.
func TestAdminActRequests(t *testing.T) {
	srv := newAdminServer(adminTestToken, 8765)
	calls := actUseFake(t, "ok")
	const sentinel = "SENTINEL-8f3a91"
	pad := func(s string, n int) string { return s + strings.Repeat(" ", n-len(s)) }
	for _, c := range []struct {
		name, target, body string
		want               int
		ran                string // what the runner was asked, for 200
	}{
		{"done", "/api/act/done", `{"chat":"Alex"}`, 200, "done|Alex|--json"},
		{"done, undo", "/api/act/done", `{"chat":"Alex","undo":true}`, 200, "done|Alex|--undo|--json"},
		{"edit", "/api/act/draft_edit", `{"id":4,"text":"Hi"}`, 200, "draft|edit|4|--text|Hi|--json"},
		{"drop", "/api/act/draft_drop", `{"id":4}`, 200, "draft|drop|4|--json"},
		{"opened", "/api/act/draft_opened", `{"id":4}`, 200, "draft|opened|4|--json"},
		{"chat opened", "/api/act/chat_opened", `{"chat":"+40712222222"}`, 200, "pace|opened|+40712222222|--json"},
		{"chat opened with an id", "/api/act/chat_opened", `{"id":4}`, 400, ""},
		{"null fields are not there", "/api/act/done", `{"chat":"Alex","snooze":null,"undo":null}`, 200, "done|Alex|--json"},
		{"white space around the object", "/api/act/done", "  \n{\"chat\":\"Alex\"}\n\n ", 200, "done|Alex|--json"},
		{"an unknown action", "/api/act/" + sentinel, `{"chat":"Alex"}`, 404, ""},
		{"an action in capitals", "/api/act/DONE", `{"chat":"Alex"}`, 404, ""},
		{"an action with a slash after it", "/api/act/done/", `{"chat":"Alex"}`, 404, ""},
		{"an action in a path", "/api/act/../digest", `{"chat":"Alex"}`, 404, ""},
		{"no action", "/api/act/", `{"chat":"Alex"}`, 404, ""},
		{"no action at all", "/api/act", `{"chat":"Alex"}`, 404, ""},
		// The body: one JSON object, only the fields an action has, nothing after it.
		{"an unknown field", "/api/act/done", `{"chat":"Alex","` + sentinel + `":"x"}`, 400, ""},
		{"an unknown field with the right name for another action", "/api/act/done", `{"chat":"Alex","text":"x"}`, 400, ""},
		{"trailing data", "/api/act/done", `{"chat":"Alex"} {"chat":"Eli"}`, 400, ""},
		{"trailing junk", "/api/act/done", `{"chat":"Alex"} x`, 400, ""},
		{"trailing bracket", "/api/act/done", `{"chat":"Alex"}]`, 400, ""},
		{"two values", "/api/act/done", `{"chat":"Alex"}{"chat":"Eli"}`, 400, ""},
		{"an array", "/api/act/done", `[{"chat":"Alex"}]`, 400, ""},
		{"a string", "/api/act/done", `"` + sentinel + `"`, 400, ""},
		{"a number", "/api/act/done", `5`, 400, ""},
		{"null", "/api/act/done", `null`, 400, ""},
		{"an empty object", "/api/act/done", `{}`, 400, ""},
		{"an empty body", "/api/act/done", ``, 400, ""},
		{"broken JSON", "/api/act/done", `{"chat":"` + sentinel, 400, ""},
		{"a number for a chat", "/api/act/done", `{"chat":5}`, 400, ""},
		{"a string for an id", "/api/act/draft_drop", `{"id":"4"}`, 400, ""},
		{"a fraction for an id", "/api/act/draft_drop", `{"id":4.5}`, 400, ""},
		{"an id in exponent form", "/api/act/draft_drop", `{"id":4e0}`, 400, ""},
		{"a string for undo", "/api/act/done", `{"chat":"Alex","undo":"true"}`, 400, ""},
		{"an object for a chat", "/api/act/done", `{"chat":{"x":"` + sentinel + `"}}`, 400, ""},
		{"a list of ids", "/api/act/draft_drop", `{"ids":[1,2]}`, 400, ""},
		{"a list for id", "/api/act/draft_drop", `{"id":[1,2]}`, 400, ""},
		{"a missing field", "/api/act/draft_edit", `{"id":4}`, 400, ""},
		// 8 KiB, to the byte.
		{"the biggest body", "/api/act/done", pad(`{"chat":"Alex"}`, 8192), 200, "done|Alex|--json"},
		{"a body one byte too big", "/api/act/done", pad(`{"chat":"Alex"}`, 8193), 413, ""},
		{"a huge body", "/api/act/done", `{"chat":"` + strings.Repeat("x", 1<<20) + `"}`, 413, ""},
	} {
		before := calls.n()
		rec := adminPost(t, srv, c.target, c.body)
		if rec.Code != c.want {
			t.Errorf("%s: %d, want %d: %.150s", c.name, rec.Code, c.want, strings.TrimSpace(rec.Body.String()))
		}
		ran := calls.n() - before
		if (c.want == 200) != (ran == 1) || ran > 1 || c.want == 200 && calls.last() != c.ran {
			t.Errorf("%s: %d, the runner ran %d times, last %q, want %q", c.name, rec.Code, ran, calls.last(), c.ran)
		}
		if c.want != 200 {
			// An error is JSON, says something, and does not repeat what was sent.
			e, _ := actBody(t, rec)["error"].(string)
			if e == "" || strings.Contains(rec.Body.String(), sentinel) || strings.Contains(e, "Alex") {
				t.Errorf("%s: error %q repeats the request or says nothing", c.name, e)
			}
		}
	}
	// The error of the type and the limit does not echo the value either.
	rec := adminPost(t, srv, "/api/act/done", `{"chat":"`+sentinel+strings.Repeat("x", 200)+`"}`)
	if rec.Code != 400 || strings.Contains(rec.Body.String(), sentinel) {
		t.Errorf("a long chat: %d %s", rec.Code, rec.Body.String())
	}
	ran := calls.n()
	rec = adminPost(t, srv, "/api/act/draft_edit", `{"id":1,"text":"-"}`)
	if rec.Code != 400 || calls.n() != ran {
		t.Errorf("a text that is -: %d %s", rec.Code, rec.Body.String())
	}
}

// What a command says, and what went wrong, goes back with the right status.
func TestAdminActResults(t *testing.T) {
	srv := newAdminServer(adminTestToken, 8765)
	for _, c := range []struct {
		name string
		run  func(io.Writer) error
		code int
		key  string // "output" or "error"
		want string
	}{
		{"its output, trimmed", func(w io.Writer) error { io.WriteString(w, "  Alex is out of the inbox  \n\n"); return nil }, 200, "output", "Alex is out of the inbox"},
		{"no output", func(io.Writer) error { return nil }, 200, "output", ""},
		{"a usage error", func(io.Writer) error { return fmt.Errorf("%w: draft #3 is sent", errUsage) }, 400, "error", "usage: draft #3 is sent"},
		{"an ambiguous name", func(io.Writer) error { return &store.AmbiguousError{} }, 400, "error", ""},
		{"a command that refuses", func(io.Writer) error { return errors.New("no draft #99 (wa draft ls --all)") }, 422, "error", "no draft #99 (wa draft ls --all)"},
		{"a command that takes too long", func(io.Writer) error { return fmt.Errorf("wa done: %w", context.DeadlineExceeded) }, 504, "error", "wa done: context deadline exceeded"},
		{"a command that panics", func(io.Writer) error { panic("boom") }, 422, "error", "wa done failed: boom"},
	} {
		adminUseFake(t, func(_ context.Context, _ string, _ []string, w io.Writer) error { return c.run(w) })
		rec := adminPost(t, srv, "/api/act/done", `{"chat":"Alex"}`)
		got := actBody(t, rec)
		if rec.Code != c.code {
			t.Errorf("%s: %d, want %d: %v", c.name, rec.Code, c.code, got)
		}
		if c.code == 200 && (got["ok"] != true || got["output"] != c.want) || c.code != 200 && (got["ok"] != nil || c.want != "" && got["error"] != c.want || got["error"] == nil) {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// Two actions never run together; a waiting one gives up when its request does.
func TestAdminActsRunOneAtATime(t *testing.T) {
	srv := newAdminServer(adminTestToken, 8765)
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	var now, peak atomic.Int32
	adminUseFake(t, func(_ context.Context, _ string, _ []string, w io.Writer) error {
		n := now.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		entered <- struct{}{}
		<-release
		now.Add(-1)
		io.WriteString(w, "ok")
		return nil
	})
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() { codes <- adminPost(t, srv, "/api/act/done", `{"chat":"Alex"}`).Code }()
	}
	<-entered // the first runs
	select {
	case <-entered:
		t.Error("a second action started while the first was running")
	case <-time.After(300 * time.Millisecond):
	}
	// A third, whose request is already over, stops waiting and never runs.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	finished := make(chan struct{})
	go func() {
		adminPost(t, srv, "/api/act/done", `{"chat":"Eli"}`, func(r *http.Request) { *r = *r.WithContext(gone) })
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Error("a request that gave up is still waiting for the lock")
	}
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case c := <-codes:
			if c != 200 {
				t.Errorf("an action: %d", c)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("an action never finished")
		}
	}
	select {
	case <-entered: // the second one, after the first
	case <-time.After(5 * time.Second):
		t.Error("the second action never ran")
	}
	select {
	case <-entered:
		t.Error("the request that gave up ran")
	case <-time.After(100 * time.Millisecond):
	}
	if peak.Load() != 1 {
		t.Errorf("%d actions at once", peak.Load())
	}
}

// GET /api/csrf: the token the page sends, a keyed hash of the key and not the key.
func TestAdminCSRFToken(t *testing.T) {
	srv := newAdminServer(adminTestToken, 8765)
	mac := hmac.New(sha256.New, []byte(adminTestToken))
	mac.Write([]byte("wa-admin-csrf:v1"))
	want := hex.EncodeToString(mac.Sum(nil))
	rec := adminGet(t, srv, "/api/csrf")
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 || got["token"] != want || len(got) != 1 {
		t.Fatalf("/api/csrf: %d %s (%v), want token %s", rec.Code, rec.Body.String(), err, want)
	}
	if adminCSRF(adminTestToken) != want {
		t.Error("adminCSRF is not HMAC-SHA256 of wa-admin-csrf:v1 under the key")
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("headers: %v", rec.Header())
	}
	if strings.Contains(rec.Body.String(), adminTestToken) || want == adminTestToken || want == adminProof(adminTestToken, "00112233445566778899aabbccddeeff") {
		t.Error("the token is the key or the proof")
	}
	if other := adminCSRF(strings.Repeat("f", 64)); other == want {
		t.Error("two keys have the same token")
	}
	// Only to a request that has passed the cookie check, and the others.
	if rec := adminGet(t, srv, "/api/csrf", func(r *http.Request) { r.Header.Del("Cookie") }); rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), want) {
		t.Errorf("without the key: %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminGet(t, srv, "/api/csrf", func(r *http.Request) {
		r.Header.Del("Cookie")
		r.AddCookie(&http.Cookie{Name: adminCookie, Value: adminTestToken[:63] + "0"})
	}); rec.Code != http.StatusUnauthorized {
		t.Errorf("with a wrong key: %d", rec.Code)
	}
	if rec := adminGet(t, srv, "/api/csrf", func(r *http.Request) { r.Host = "evil.example:8765" }); rec.Code != http.StatusForbidden {
		t.Errorf("another host: %d", rec.Code)
	}
	if rec := adminGet(t, srv, "/api/csrf", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); rec.Code != http.StatusForbidden {
		t.Errorf("from another site: %d", rec.Code)
	}
	// The token is for the key, so a page with another key does not accept it.
	other := newAdminServer(strings.Repeat("f", 64), 8765)
	if rec := adminPost(t, other, "/api/act/done", `{"chat":"Alex"}`, func(r *http.Request) {
		r.Header.Del("Cookie")
		r.AddCookie(&http.Cookie{Name: adminCookie, Value: strings.Repeat("f", 64)})
	}); rec.Code != http.StatusForbidden {
		t.Errorf("a token made for another key: %d", rec.Code)
	}
}

// The real commands on the made-up snapshot and state file of requests_test.go:
// each action does what the terminal command does, and a value that looks like
// a flag is a value.
func TestAdminActsEndToEnd(t *testing.T) {
	requestsStore(t)
	state := requestsState(t) // drafts #1 (waits, Nico) and #2 (opened, Maria); Zed and Pia marked done
	srv := newAdminServer(adminTestToken, 8765)
	load := func() *drafts.State {
		st, err := drafts.Load(state)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	post := func(act, body string) (int, string) {
		rec := adminPost(t, srv, "/api/act/"+act, body)
		m := actBody(t, rec)
		s, _ := m["output"].(string)
		if e, ok := m["error"].(string); ok {
			s = e
		}
		return rec.Code, s
	}
	want := func(what string, code int, contains, gotText string, got int) {
		t.Helper()
		if got != code || !strings.Contains(gotText, contains) {
			t.Fatalf("%s: %d %q, want %d containing %q", what, got, gotText, code, contains)
		}
	}
	const nico = "40731000005@s.whatsapp.net"

	// draft opened: a draft that waits becomes opened, now; an opened one stays.
	d1 := load().Drafts[0]
	if d1.Status != drafts.StatusDraft || d1.Opened != nil {
		t.Fatalf("fixture: %+v", d1)
	}
	before := time.Now()
	code, out := post("draft_opened", `{"id":1}`)
	want("opened #1", 200, "draft #1 marked opened", out, code)
	if d := load().Drafts[0]; d.Status != drafts.StatusOpened || d.Opened == nil || d.Opened.Before(before) || d.Opened.After(time.Now()) || d.Updated.Before(before) {
		t.Errorf("draft #1 after: %+v", d)
	}
	was := load().Drafts[1]
	code, out = post("draft_opened", `{"id":2}`)
	want("opened #2 again", 200, "already", out, code)
	if d := load().Drafts[1]; !reflect.DeepEqual(d, was) {
		t.Errorf("an opened draft changed: %+v -> %+v", was, d)
	}
	// Sent, replied, dropped and unknown ones are an error and stay as they are.
	drafts.Update(state, func(st *drafts.State) error {
		for _, s := range []drafts.Status{drafts.StatusSent, drafts.StatusReplied, drafts.StatusDropped} {
			d := st.Add(drafts.Draft{ChatJID: nico, Chat: "Nico Req", Phone: "+40731000005", Text: "old " + string(s)}, time.Now())
			f, _ := st.Find(d.ID)
			f.Status = s
		}
		return nil
	})
	for id, status := range map[int]string{3: "sent", 4: "replied", 5: "dropped"} {
		code, out = post("draft_opened", fmt.Sprintf(`{"id":%d}`, id))
		want("opened "+status, 400, "is "+status, out, code)
		if d, _ := load().Find(id); string(d.Status) != status || d.Opened != nil {
			t.Errorf("draft #%d after: %+v", id, d)
		}
	}
	for _, id := range []string{"99", "0", "-5"} {
		code, out = post("draft_opened", `{"id":`+id+`}`)
		want("opened "+id, 400, "", out, code)
	}
	code, out = post("draft_opened", `{"id":99}`)
	want("opened unknown", 400, "no draft #99", out, code)

	// draft edit and drop.
	code, out = post("draft_edit", `{"id":1,"text":"Salut Nico, ce faci?\nNe vedem?"}`)
	want("edit", 200, "draft #1 changed", out, code)
	if !strings.Contains(out, "WhatsApp still has the old text typed in") {
		t.Errorf("an opened draft's edit says so: %q", out)
	}
	if d := load().Drafts[0]; d.Text != "Salut Nico, ce faci?\nNe vedem?" || d.Status != drafts.StatusOpened {
		t.Errorf("draft #1 after the edit: %+v", d)
	}
	code, out = post("draft_edit", `{"id":3,"text":"x"}`)
	want("edit a sent draft", 422, "is sent", out, code)
	if d, _ := load().Find(3); d.Text != "old sent" {
		t.Errorf("a sent draft was edited: %+v", d)
	}
	code, out = post("draft_drop", `{"id":2}`)
	want("drop", 200, "dropped 1 draft", out, code)
	if d := load().Drafts[1]; d.Status != drafts.StatusDropped {
		t.Errorf("draft #2 after the drop: %+v", d)
	}
	code, out = post("draft_drop", `{"id":99}`)
	want("drop unknown", 422, "no draft #99", out, code)

	// A text or a snooze or a chat that starts with "-" is a value.
	for _, text := range []string{"--force", "--text", "--json", "-x", "--print"} {
		code, out = post("draft_edit", `{"id":1,"text":"`+text+`"}`)
		want("edit to "+text, 200, "draft #1 changed", out, code)
		if d := load().Drafts[0]; d.Text != text {
			t.Errorf("edited to %q, the draft says %q", text, d.Text)
		}
	}
	code, out = post("draft_edit", `{"id":1,"text":"-"}`)
	want("edit to -", 400, "give the text itself", out, code)
	if d := load().Drafts[0]; d.Text != "--print" {
		t.Errorf("a text of - changed the draft to %q", d.Text)
	}

	// done: out of the inbox, snoozed, back.
	code, out = post("done", `{"chat":"+40731000005"}`)
	want("done", 200, "is out of the inbox until they write again", out, code)
	mark, ok := load().Done[nico]
	if !ok || mark.Until != nil || mark.At.Before(before) {
		t.Fatalf("done mark: %+v %v", mark, ok)
	}
	code, out = post("done", `{"chat":"+40731000005","snooze":"3d"}`)
	want("snooze", 200, "is out of the inbox until", out, code)
	if m := load().Done[nico]; m.Until == nil || m.Until.Before(time.Now().Add(71*time.Hour)) || m.Until.After(time.Now().Add(73*time.Hour)) {
		t.Errorf("snooze 3d: %+v", m)
	}
	code, out = post("done", `{"chat":"+40731000005","snooze":"2099-01-02"}`)
	want("snooze to a date", 200, "2099-01-02", out, code)
	// A snooze that starts with "-" is a value that is not a time, never a flag: --undo as a snooze must not undo.
	for _, bad := range []string{"-1d", "-24h", "--undo", "--snooze", "-", "--json", "tomorrow"} {
		code, out = post("done", `{"chat":"+40731000005","snooze":"`+bad+`"}`)
		want("snooze "+bad, 400, "neither a date", out, code)
		if _, ok := load().Done[nico]; !ok {
			t.Fatalf("snooze %q took the done mark off", bad)
		}
	}
	code, out = post("done", `{"chat":"+40731000005","undo":true}`)
	want("undo", 200, "is back in the inbox", out, code)
	if _, ok := load().Done[nico]; ok {
		t.Error("undo left the done mark")
	}
	// Another chat's mark is not touched by any of it.
	if _, ok := load().Done["40731000008@s.whatsapp.net"]; !ok {
		t.Error("Zed's done mark is gone")
	}
	// A chat that looks like a flag is a name nobody has.
	for _, chat := range []string{"--help", "-h", "--json", "-x", "--", "-", "--undo", "--snooze=3d"} {
		n := len(load().Done)
		code, out = post("done", `{"chat":"`+chat+`"}`)
		want("done "+chat, 422, "no person or group matches", out, code)
		if len(load().Done) != n {
			t.Errorf("done %q changed the marks", chat)
		}
	}
	if code, out = post("done", `{"chat":"no such person at all"}`); code != 422 || !strings.Contains(out, "no person or group matches") {
		t.Errorf("an unknown chat: %d %q", code, out)
	}

	// What the page then reads is what the actions did, and nothing else changed.
	var ds []struct {
		ID   int    `json:"id"`
		Text string `json:"text"`
	}
	rec := adminGet(t, srv, "/api/drafts")
	if err := json.Unmarshal(rec.Body.Bytes(), &ds); err != nil || len(ds) != 1 || ds[0].ID != 1 || ds[0].Text != "--print" {
		t.Errorf("the page reads %s (%v)", rec.Body.String(), err)
	}
	if st := load(); len(st.Drafts) != 5 || len(st.Templates) != 0 || len(st.Campaigns) != 0 {
		t.Errorf("state: %d drafts, %d templates, %d campaigns", len(st.Drafts), len(st.Templates), len(st.Campaigns))
	}
}

// The state file is written by actions only through drafts.Update, so the
// terminal's wa and the page never lose each other's changes: two actions at
// once both land.
func TestAdminActsBothLand(t *testing.T) {
	requestsStore(t)
	state := requestsState(t)
	srv := newAdminServer(adminTestToken, 8765)
	var wg sync.WaitGroup
	for _, body := range []string{`{"id":1,"text":"first"}`, `{"id":2,"text":"second"}`} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := adminPost(t, srv, "/api/act/draft_edit", body); rec.Code != 200 {
				t.Errorf("%s: %d %s", body, rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()
	st, _ := drafts.Load(state)
	if st.Drafts[0].Text != "first" || st.Drafts[1].Text != "second" {
		t.Errorf("drafts: %q %q", st.Drafts[0].Text, st.Drafts[1].Text)
	}
}

// What the page says it does, and what it can ask for, agree with the server.
func TestAdminPageUsesTheSevenActs(t *testing.T) {
	js, err := adminPage.ReadFile("adminpage/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	fields := map[string]map[string]bool{
		"done":           {"chat": true, "snooze": true, "undo": true},
		"draft_edit":     {"id": true, "text": true},
		"draft_drop":     {"id": true},
		"draft_opened":   {"id": true},
		"chat_opened":    {"chat": true},
		"suggest_accept": {"id": true},
		"suggest_drop":   {"id": true},
	}
	used := map[string]bool{}
	calls := regexp.MustCompile(`\b(?:act|change)\('(\w+)', \{([^}]*)\}`).FindAllStringSubmatch(src, -1)
	if len(calls) < 7 {
		t.Fatalf("only %d action calls found", len(calls))
	}
	for _, m := range calls {
		name := m[1]
		allowed, ok := fields[name]
		if !ok {
			t.Errorf("the page runs action %q, which is not one of the seven", name)
			continue
		}
		used[name] = true
		for _, f := range regexp.MustCompile(`(\w+):`).FindAllStringSubmatch(m[2], -1) {
			if !allowed[f[1]] {
				t.Errorf("the page sends field %q to %s", f[1], name)
			}
		}
	}
	for name := range adminActs {
		if !used[name] {
			t.Errorf("action %s is not used by the page", name)
		}
	}
	// Every request goes to this server, with the cookie; actions are POSTs with the token.
	if n, c := strings.Count(src, "fetch("), strings.Count(src, "credentials: 'same-origin'"); n != c || n != 3 {
		t.Errorf("%d fetch calls, %d with credentials same-origin", n, c)
	}
	for _, m := range regexp.MustCompile(`fetch\(([^,)]*)`).FindAllStringSubmatch(src, -1) {
		if !strings.HasPrefix(m[1], "'/api/") {
			t.Errorf("fetch(%s) is not a path of this server", m[1])
		}
	}
	for _, bad := range []string{"XMLHttpRequest", "sendBeacon", "WebSocket", "EventSource", "window.open", "importScripts", "sessionStorage", "document.cookie"} {
		if strings.Contains(src, bad) {
			t.Errorf("app.js uses %s", bad)
		}
	}
	// The one thing the page keeps in the browser is how it looks: a theme and a row
	// density, under one key. Never a name, a count, a chat or a draft.
	if rest := strings.NewReplacer("localStorage.getItem(PREFS_KEY)", "", "localStorage.setItem(PREFS_KEY, JSON.stringify(prefs))", "").Replace(src); strings.Contains(rest, "localStorage") {
		t.Error("app.js uses localStorage for something other than the look of the page")
	}
	if !strings.Contains(src, "const PREFS_KEY = 'wa-page-prefs';") || !strings.Contains(src, "const prefs = { theme: 'auto', density: 'comfortable' };") {
		t.Error("what the page keeps in the browser is a theme and a density under wa-page-prefs")
	}
	if !strings.Contains(src, "'X-Wa-Csrf': token") || !strings.Contains(src, "method: 'POST'") || strings.Contains(src, "method: 'GET'") {
		t.Error("an action is a POST with the token")
	}
	// The page's wording agrees with what it does.
	html, _ := adminPage.ReadFile("adminpage/index.html")
	if strings.Contains(string(html), "read-only") || strings.Contains(string(html), "it only reads") || !strings.Contains(string(html), `id="flash"`) {
		t.Errorf("index.html still says it only reads, or lost the notice")
	}
}

// Clicking Open in WhatsApp records the opening first and goes to WhatsApp only
// when that worked; a group never gets a link; the click never follows the
// anchor by itself.
func TestAdminPageRecordsBeforeOpening(t *testing.T) {
	js, err := adminPage.ReadFile("adminpage/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	fn := func(head string) string {
		i := strings.Index(src, head)
		if i < 0 {
			t.Fatalf("no %s", head)
		}
		return src[i : i+strings.Index(src[i:], "\n}\n")]
	}
	open := fn("async function openDraft(")
	record, nav := strings.Index(open, "await act('draft_opened', { id: draft.id })"), strings.Index(open, "location.href = url")
	if record < 0 || nav < 0 || record > nav {
		t.Errorf("openDraft must record the opening before it navigates:\n%s", open)
	}
	// The catch itself shows the error and returns: a `return;` further down (the
	// demo's) would not do.
	const stops = "catch (e) { flash('bad', 'Not opened: ' + e.message); return; }"
	catch := strings.Index(open, "catch (e)")
	if catch < 0 || catch > nav || !strings.Contains(open[catch:nav], "return;") || !strings.Contains(open[catch:nav], "flash('bad'") || !strings.Contains(open, stops) {
		t.Errorf("openDraft must show the error and stop when the record fails:\n%s", open)
	}
	if n := strings.Count(src, "location.href = "); n != 2 {
		t.Errorf("%d places navigate, want 2 (openDraft and openChat)", n)
	}
	// Open chat, and the o key for a chat with no draft, count the chat first.
	oc := fn("async function openChat(")
	rec, navc := strings.Index(oc, "await act('chat_opened', {"), strings.Index(oc, "location.href = url")
	if rec < 0 || navc < 0 || rec > navc {
		t.Errorf("openChat must count the chat before it navigates:\n%s", oc)
	}
	if c := strings.Index(oc, "catch (e)"); c < 0 || c > navc || !strings.Contains(oc, stops) {
		t.Errorf("openChat must show the error and stop when the count is refused:\n%s", oc)
	}
	plain := fn("function chatLink(")
	if p, o := strings.Index(plain, "e.preventDefault()"), strings.Index(plain, "openChat(url, phone)"); p < 0 || o < 0 || p > o {
		t.Errorf("the Open chat anchor must not be followed by itself:\n%s", plain)
	}
	if !strings.Contains(src, "if (chat) openChat(chat, r.phone);") {
		t.Error("the o key for a chat with no draft must go through openChat")
	}
	link := fn("function draftLink(")
	if p, o := strings.Index(link, "e.preventDefault()"), strings.Index(link, "openDraft(url, draft)"); p < 0 || o < 0 || p > o {
		t.Errorf("the anchor must not be followed by itself:\n%s", link)
	}
	if !strings.Contains(fn("function draftView("), "const link = group ? null : draftLink(d, phone);") {
		t.Error("a group draft must never get a link")
	}
	// The o key takes the same path as the button.
	if !strings.Contains(src, "if (withDraft) { openDraft(withDraft, r.draft); return; }") {
		t.Error("the o key must record the opening of a draft before it opens the chat")
	}
}

// A whatsapp:// link is made in one place. Its phone is digits only, and its
// text is a saved draft's text: never a message, a join request line, a link
// somebody sent or any other field a stranger wrote.
func TestAdminPageLinkHasOneSource(t *testing.T) {
	js, err := adminPage.ReadFile("adminpage/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	// One construction site.
	if n := strings.Count(src, "whatsapp://"); n != 1 {
		t.Fatalf("%d places build a whatsapp:// link, want 1", n)
	}
	for s, want := range map[string]int{"text=": 1, "&text": 1, "?text": 0} {
		if n := strings.Count(src, s); n != want {
			t.Errorf("%q appears %d times, want %d", s, n, want)
		}
	}
	if n := strings.Count(src, "encodeURIComponent(draft.text)"); n != 1 {
		t.Errorf("encodeURIComponent(draft.text) appears %d times, want 1", n)
	}
	// Nothing else is put in a query: the only text parameter is the helper's.
	for _, m := range regexp.MustCompile(`encodeURIComponent\(([^)]*)\)`).FindAllStringSubmatch(src, -1) {
		if m[1] != "draft.text" && m[1] != "jid" {
			t.Errorf("encodeURIComponent(%s): only a draft's text and a chat id are encoded", m[1])
		}
	}
	i := strings.Index(src, "function waUrl(")
	if i < 0 {
		t.Fatal("no waUrl helper")
	}
	body := src[i : i+strings.Index(src[i:], "\n}\n")]
	digits, scheme := strings.Index(body, `/^\d{6,15}$/.test(d)`), strings.Index(body, "whatsapp://")
	if digits < 0 || scheme < 0 || digits > scheme || !strings.Contains(body, `.replace(/\D/g, '')`) {
		t.Errorf("the helper must check the phone is 6 to 15 digits before it builds a link:\n%s", body)
	}
	if !strings.Contains(body, "'&text=' + encodeURIComponent(draft.text)") || !strings.Contains(body, "draft.text.length > LINK_TEXT_MAX") ||
		!strings.Contains(src, "const LINK_TEXT_MAX = 1500;") {
		t.Errorf("the helper's text is a draft's text of at most 1500 characters:\n%s", body)
	}
	for _, other := range []string{".last_message", ".links", ".why", ".chat", "r.text", ".caption", ".sender", "said("} {
		if strings.Contains(body, other) {
			t.Errorf("the helper reads %s", other)
		}
	}
	// Every call passes a phone and, at most, a draft: never the row, a request or a message.
	calls := regexp.MustCompile(`\bwaUrl\(([^()]*)\)`).FindAllStringSubmatch(src, -1)
	if len(calls) < 4 {
		t.Fatalf("%d calls of waUrl found", len(calls))
	}
	for _, m := range calls {
		args := strings.Split(m[1], ", ")
		if len(args) != 2 {
			t.Errorf("waUrl(%s)", m[1])
			continue
		}
		if args[0] != "phone" && args[0] != "r.phone" || args[1] != "null" && args[1] != "draft" && args[1] != "r.draft" {
			t.Errorf("waUrl(%s): a phone, then null or a draft", m[1])
		}
	}
	// Whatever is navigated to came out of the helper.
	for _, m := range regexp.MustCompile(`location\.href = (\w+)`).FindAllStringSubmatch(src, -1) {
		id := m[1]
		if id == "url" { // openDraft's parameter: its callers pass what waUrl made
			for _, c := range regexp.MustCompile(`openDraft\((\w+), `).FindAllStringSubmatch(src, -1) {
				if !regexp.MustCompile(`(const|let) ` + c[1] + ` = [^;\n]*waUrl\(`).MatchString(src) {
					t.Errorf("openDraft(%s, ...) is not a link from waUrl", c[1])
				}
			}
			continue
		}
		if !regexp.MustCompile(`(const|let) ` + id + ` = [^;\n]*waUrl\(`).MatchString(src) {
			t.Errorf("the page navigates to %s, which is not a link from waUrl", id)
		}
	}
	for _, bad := range []string{"location.assign", "location.replace", "location = ", "window.location", "href = '", `href = "`, "target:"} {
		if strings.Contains(src, bad) {
			t.Errorf("app.js navigates with %s", bad)
		}
	}
	// A link on the page is the helper's, an in-page address or nothing: no href is a message's or a stranger's.
	for _, m := range regexp.MustCompile(`href[:=] ?([^,}\n]*)`).FindAllStringSubmatch(src, -1) {
		v := strings.TrimSpace(m[1])
		if v != "url" && v != "href" && v != "'#/health'" && v != "'#/waiting'" && v != "'#/requests'" && v != "'#/drafts'" && v != "'#/today'" && v != "'/app.css'" && v != "'/private/on'" && v != "'/private/off'" && !strings.HasPrefix(v, "'#/") {
			t.Errorf("href %s is not the helper's link or an address of this page", v)
		}
	}
}

// wa admin says at its start what the page does.
func TestAdminStartupText(t *testing.T) {
	free := func() int {
		l, _ := net.Listen("tcp", "127.0.0.1:0")
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	oldOpen := adminOpen
	adminOpen = func(string) {}
	defer func() { adminOpen = oldOpen }()
	t.Setenv("WA_STATE_FILE", filepath.Join(t.TempDir(), "state", "state.json"))
	for name, o := range map[string]opts{"print": {print: true}, "terminal": {}, "service": {service: true, quiet: true}} {
		o.port = free()
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		var out lockedBuffer
		if err := runAdmin(ctx, &out, nil, t.TempDir(), nil, o, time.Time{}, time.Time{}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cancel()
		s := out.String()
		if !strings.Contains(s, "changes only wa's own state file") || strings.Contains(strings.ToLower(s), "read-only") {
			t.Errorf("%s: %q", name, s)
		}
		if name != "service" && !strings.Contains(s, "never opens or sends anything") {
			t.Errorf("%s: %q", name, s)
		}
	}
	if u := commands["admin"].usage; strings.Contains(u, "Read-only") || !strings.Contains(u, "never opens or sends anything") {
		t.Errorf("wa admin's help: %q", u)
	}
}
