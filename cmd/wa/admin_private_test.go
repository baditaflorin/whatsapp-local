package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// collectStrings is every string value in a JSON document.
func collectStrings(t *testing.T, doc string) []string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatalf("not JSON: %v: %.200s", err, doc)
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, c := range t {
				out = append(out, k)
				walk(c)
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		case string:
			out = append(out, t)
		}
	}
	walk(v)
	return out
}

// privateInputs is every page route, with the extra parameters the page gives
// thread and search, run over the whole invented world: each chat's thread
// and a few searches, so every message of it passes through the redactor.
func privateInputs(t *testing.T, run func(string, ...string) string) map[string]string {
	t.Helper()
	got := map[string]string{}
	add := func(label, route string, q url.Values) {
		argv, err := adminRoutes[route].argv(q)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		got[label] = run(argv[0], argv[1:]...)
	}
	for _, name := range adminRouteNames() {
		if name == "thread" || name == "search" {
			continue
		}
		add(name, name, url.Values{})
	}
	var chats []struct {
		JID string `json:"jid"`
	}
	if err := json.Unmarshal([]byte(run("chats", "--json", "--limit", "200")), &chats); err != nil || len(chats) < 8 {
		t.Fatalf("chats: %d %v", len(chats), err)
	}
	for _, c := range chats {
		add("thread "+c.JID, "thread", url.Values{"chat": {c.JID}, "limit": {"200"}})
	}
	for _, term := range []string{"the", "retreat", "http", "you", "May", "link"} {
		add("search "+term, "search", url.Values{"text": {term}, "since": {"365d"}, "limit": {"200"}})
	}
	return got
}

// The property that matters: take a whole world in which every name, number
// and message is known, send every page's data through the private view, and
// none of them is found in what comes out.
func TestPrivateViewHidesEveryInventedString(t *testing.T) {
	run, world := demoWorldFull(t)
	sens, err := world.Sensitive()
	if err != nil {
		t.Fatal(err)
	}
	if len(sens) < 200 {
		t.Fatalf("only %d sensitive strings: the check would prove little", len(sens))
	}
	exact := map[string]bool{}
	var long []string
	for _, s := range sens {
		if len(s) >= 2 {
			exact[s] = true
		}
		if len(s) >= 5 {
			long = append(long, strings.ToLower(s))
		}
	}
	idTokens := regexp.MustCompile(`id[0-9a-f]{12}`)
	digits := regexp.MustCompile(`\d{9,}`)
	stamps := regexp.MustCompile(`\d{4}-\d{2}-\d{2}T[\d:.]+(Z|[+-]\d{2}:\d{2})`) // a time's fraction is a long number too
	p := newPrivacy()
	checked, strs := 0, 0
	for label, raw := range privateInputs(t, run) {
		route := strings.Fields(label)[0]
		out, err := p.Redact(route, []byte(raw))
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		vals := collectStrings(t, string(out))
		for _, s := range vals {
			strs++
			if exact[s] {
				t.Errorf("%s: the value %q is in the private view", label, s)
			}
		}
		low := strings.ToLower(string(out))
		for _, s := range long {
			if strings.Contains(low, s) {
				t.Errorf("%s: %q is in the private view: %.120s", label, s, string(out))
				break
			}
		}
		if m := digits.FindString(stamps.ReplaceAllString(idTokens.ReplaceAllString(string(out), ""), "")); m != "" {
			t.Errorf("%s: a long number %q is in the private view", label, m)
		}
		checked++
	}
	if checked < 30 || strs < 2000 {
		t.Errorf("only %d responses and %d strings checked", checked, strs)
	}
}

// Hiding must not break the page: what is real stays real.
func TestPrivateViewKeepsTheShape(t *testing.T) {
	run := demoWorld(t)
	raw := run("today", "--json", "--limit", "100")
	out, err := newPrivacy().Redact("today", []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	var a, b todayPage
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &b); err != nil {
		t.Fatal(err)
	}
	if len(a.Rows) != len(b.Rows) || a.Need != b.Need || a.Total != b.Total || len(a.Rows) < 8 {
		t.Fatalf("rows %d/%d need %d/%d total %d/%d", len(a.Rows), len(b.Rows), a.Need, b.Need, a.Total, b.Total)
	}
	idRE := regexp.MustCompile(`^id[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for i, r := range b.Rows {
		o := a.Rows[i]
		if r.Kind != o.Kind || strings.Join(r.Kinds, ",") != strings.Join(o.Kinds, ",") || r.Score != o.Score || r.Days != o.Days || r.Group != o.Group {
			t.Errorf("row %d changed: %+v / %+v", i, r, o)
		}
		if !(o.Since == nil && r.Since == nil || o.Since != nil && r.Since != nil && o.Since.Equal(*r.Since)) {
			t.Errorf("row %d: the date changed", i)
		}
		if !idRE.MatchString(r.JID) {
			t.Errorf("row %d: jid %q is not a label", i, r.JID)
		}
		if seen[r.Chat] {
			t.Errorf("two rows are both %q", r.Chat)
		}
		seen[r.Chat] = true
		want := "Contact "
		if o.Group {
			want = "Group "
		}
		if !strings.HasPrefix(r.Chat, want) {
			t.Errorf("row %d is %q, want a %slabel", i, r.Chat, want)
		}
		if (o.Phone == "") != (r.Phone == "") || r.Phone != "" && r.Phone != redactedPhone {
			t.Errorf("row %d: phone %q for %q", i, r.Phone, o.Phone)
		}
		if o.Text != "" && strings.Trim(r.Text, "•.,!?;:'\"-() \n") != "" {
			t.Errorf("row %d: text not hidden: %q", i, r.Text)
		}
		if o.Draft != nil && (r.Draft == nil || r.Draft.ID != o.Draft.ID || r.Draft.Status != o.Draft.Status) {
			t.Errorf("row %d: the draft changed: %+v", i, r.Draft)
		}
		for _, w := range r.Why {
			if strings.Contains(w, "join") && !regexp.MustCompile(`join Group \d+(, [a-z ]+)?$`).MatchString(w) {
				t.Errorf("row %d: why %q", i, w)
			}
		}
	}
	// Health keeps the names of its checks and their states, and hides what has a path in it.
	var rep doctorReport
	h, err := newPrivacy().Redact("doctor", []byte(run("doctor", "--json")))
	if err != nil || json.Unmarshal(h, &rep) != nil || len(rep.Checks) < 8 || !rep.OK {
		t.Fatalf("doctor: %v %s", err, h)
	}
	for i, c := range rep.Checks {
		if want := demoDoctor().Checks[i]; c.Name != want.Name || c.Status != want.Status {
			t.Errorf("check %d is %q %q, want %q %q", i, c.Name, c.Status, want.Name, want.Status)
		}
	}
	// A person is the same label on the next tab.
	p := newPrivacy()
	x := p.label("Contact", "Somebody")
	if y := p.label("Contact", "Somebody"); x != y || x != "Contact 1" || p.label("Contact", "Other") != "Contact 2" {
		t.Errorf("labels: %s %s", x, y)
	}
	if p.label("Group", "Somebody") != "Contact 1" {
		t.Error("the same name got two labels")
	}
	// A label in the page's address brings the real chat back.
	id := p.id("447700900101@s.whatsapp.net")
	if id == "447700900101@s.whatsapp.net" || strings.Contains(id, "7700") || !idRE.MatchString(id) {
		t.Errorf("id %q", id)
	}
	if got := p.Resolve(url.Values{"chat": {id}, "limit": {"5"}, "q": {id}}); got.Get("chat") != "447700900101@s.whatsapp.net" || got.Get("limit") != "5" || got.Get("q") != id {
		t.Errorf("resolve: %v", got)
	}
	if got := p.Resolve(url.Values{"chat": {"idffffffffffff"}}); got.Get("chat") != "idffffffffffff" {
		t.Errorf("an unknown label became %v", got)
	}
}

func TestMaskTextKeepsOnlyTheShape(t *testing.T) {
	for in, want := range map[string]string{
		"Hello, Maya!":       "•••••, ••••!",
		"line one\nline two": "•••• •••\n•••• •••",
		"👍":                  "•",
		"":                   "",
		"+447700900101":      strings.Repeat("•", 13),
	} {
		if got := maskText(in); got != want {
			t.Errorf("maskText(%q) = %q, want %q", in, got, want)
		}
	}
	long := maskText(strings.Repeat("a", 1000))
	if n := len([]rune(long)); n > 401 || !strings.HasSuffix(long, "…") {
		t.Errorf("a long text is %d characters, want it cut near 400", n)
	}
	// Whatever the letters were, none of them is left.
	if got := maskText("See https://example.org/x?y=1 or call +447700900101"); strings.ContainsAny(got, "abcdefghijklmnopqrstuvwxyz0123456789/=+@") {
		t.Errorf("characters survived: %q", got)
	}
}

// A string that is none of the known safe kinds is hidden, whatever its field
// is called: the rule that makes a new field safe until someone decides.
func TestPrivateViewHidesWhatItDoesNotKnow(t *testing.T) {
	p := newPrivacy()
	out, err := p.Redact("x", []byte(`{
		"kind": "group", "status": "draft", "state": "followed_up", "when": "2027-03-10T15:30:00Z", "day": "2027-03-10",
		"kind_with_a_name": "Maya Lindqvist", "new_field": "a secret", "nested": {"another": ["one", "two"]},
		"kinds": ["reply", "Maya Lindqvist"], "status_note": "private",
		"phone": "+447700900101", "jid": "447700900101@s.whatsapp.net", "n": 12, "ok": true, "none": null,
		"name": "Maya Lindqvist", "templates": {"my secret template": "text"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(out, &m)
	for _, k := range []string{"kind", "status", "state", "when", "day"} {
		if s, _ := m[k].(string); s == "" || strings.Contains(s, "•") {
			t.Errorf("%s was hidden: %v", k, m[k])
		}
	}
	for _, k := range []string{"kind_with_a_name", "new_field", "status_note"} {
		if s, _ := m[k].(string); !strings.Contains(s, "•") || strings.ContainsAny(s, "aeiou") {
			t.Errorf("%s was not hidden: %v", k, m[k])
		}
	}
	if ks, _ := m["kinds"].([]any); len(ks) != 2 || ks[0] != "reply" || ks[1] == "Maya Lindqvist" {
		t.Errorf("kinds: %v", m["kinds"])
	}
	if m["n"] != json.Number("12") && m["n"] != float64(12) || m["ok"] != true || m["none"] != nil {
		t.Errorf("numbers, booleans and null changed: %v %v %v", m["n"], m["ok"], m["none"])
	}
	if strings.Contains(string(out), "my secret template") || strings.Contains(string(out), "Maya") || strings.Contains(string(out), "7700") || strings.Contains(string(out), "a secret") {
		t.Errorf("something got through: %s", out)
	}
}

func privateServer(t *testing.T) *adminServer {
	t.Helper()
	return newAdminServer(adminTestToken, 8765)
}

func withPrivateCookie(r *http.Request) {
	r.AddCookie(&http.Cookie{Name: adminPrivateCookie, Value: "1"})
}

// The view is chosen by a cookie that only the server sets, or forced.
func TestPrivateViewSwitch(t *testing.T) {
	adminUseFake(t, func(_ context.Context, _ string, _ []string, w io.Writer) error {
		io.WriteString(w, `{"chat":"Maya Lindqvist","phone":"+447700900101","text":"call me"}`)
		return nil
	})
	srv := privateServer(t)

	if body := adminGet(t, srv, "/api/today").Body.String(); !strings.Contains(body, "Maya Lindqvist") {
		t.Errorf("the normal view hides things: %s", body)
	}
	rec := adminGet(t, srv, "/api/today", withPrivateCookie)
	if body := rec.Body.String(); rec.Code != 200 || strings.Contains(body, "Maya") || strings.Contains(body, "7700") || strings.Contains(body, "call me") || !strings.Contains(body, "Contact 1") {
		t.Errorf("the private view: %d %s", rec.Code, body)
	}
	// The cookie must be exactly "1".
	if body := adminGet(t, srv, "/api/today", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: adminPrivateCookie, Value: "0"}) }).Body.String(); !strings.Contains(body, "Maya") {
		t.Error("a cookie of 0 turned it on")
	}

	// The page is told which view it is in, by the server, in its first bytes.
	if page := adminGet(t, srv, "/").Body.String(); strings.Contains(page, `name="wa-private"`) {
		t.Error("the normal page says it is private")
	}
	if page := adminGet(t, srv, "/", withPrivateCookie).Body.String(); !strings.Contains(page, adminPrivateMeta) || strings.Contains(page, "forced") {
		t.Error("the private page does not say so")
	}

	// The link in the page: on and off.
	on := adminGet(t, srv, adminPrivateOn)
	cs := on.Result().Cookies()
	if on.Code != http.StatusSeeOther || on.Header().Get("Location") != "/#/today" || len(cs) != 1 || cs[0].Name != adminPrivateCookie || cs[0].Value != "1" || !cs[0].HttpOnly || cs[0].SameSite != http.SameSiteStrictMode || cs[0].MaxAge != 0 {
		t.Errorf("on: %d %v %v", on.Code, on.Header(), cs)
	}
	off := adminGet(t, srv, adminPrivateOff, withPrivateCookie)
	cs = off.Result().Cookies()
	if off.Code != http.StatusSeeOther || len(cs) != 1 || cs[0].MaxAge >= 0 {
		t.Errorf("off: %d %v", off.Code, cs)
	}
	// Only with the key, and only as a read.
	if rec := adminGet(t, srv, adminPrivateOn, func(r *http.Request) { r.Header.Del("Cookie") }); rec.Code != http.StatusUnauthorized {
		t.Errorf("switching without the key: %d", rec.Code)
	}
	if rec := adminGet(t, srv, adminPrivateOff, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); rec.Code != http.StatusForbidden {
		t.Errorf("another site switching it: %d", rec.Code)
	}
	if rec := adminPost(t, srv, adminPrivateOn, `{}`); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST to the switch: %d", rec.Code)
	}

	// A server started with --private has no way off.
	forced := privateServer(t)
	forced.private = true
	if body := adminGet(t, forced, "/api/today").Body.String(); strings.Contains(body, "Maya") {
		t.Errorf("the forced view shows a name: %s", body)
	}
	if page := adminGet(t, forced, "/").Body.String(); !strings.Contains(page, adminPrivateMetaForced) {
		t.Error("the forced page does not say so")
	}
	if rec := adminGet(t, forced, adminPrivateOff, withPrivateCookie); rec.Code != http.StatusForbidden {
		t.Errorf("off on the forced view: %d", rec.Code)
	}
	if body := adminGet(t, forced, "/api/today", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: adminPrivateCookie, Value: "0"}) }).Body.String(); strings.Contains(body, "Maya") {
		t.Error("a cookie of 0 turned the forced view off")
	}
}

// While it is on, nothing can be changed, and what went wrong is not told.
func TestPrivateViewIsReadOnlyAndSilentAboutErrors(t *testing.T) {
	calls := actUseFake(t, `{"ok":1}`)
	srv := privateServer(t)
	rec := adminPost(t, srv, "/api/act/done", `{"chat":"idaaaaaaaaaaaa"}`, withPrivateCookie)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "read-only") || calls.n() != 0 {
		t.Errorf("an action in the private view: %d %s (%d runs)", rec.Code, rec.Body.String(), calls.n())
	}
	forced := privateServer(t)
	forced.private = true
	if rec := adminPost(t, forced, "/api/act/done", `{"chat":"x"}`); rec.Code != http.StatusForbidden || calls.n() != 0 {
		t.Errorf("an action on the forced view: %d (%d runs)", rec.Code, calls.n())
	}
	// Outside it the action still goes through to the runner.
	if rec := adminPost(t, srv, "/api/act/done", `{"chat":"x"}`); rec.Code == http.StatusForbidden {
		t.Errorf("the normal view refuses actions: %s", rec.Body.String())
	}

	adminUseFake(t, func(_ context.Context, _ string, args []string, _ io.Writer) error {
		return errString(`no chat called "Maya Lindqvist" among: Maya L, Maya Linde`)
	})
	rec = adminGet(t, srv, "/api/chats", withPrivateCookie)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "Maya") {
		t.Errorf("an error in the private view: %d %s", rec.Code, rec.Body.String())
	}
	rec = adminGet(t, srv, "/api/chats")
	if !strings.Contains(rec.Body.String(), "Maya") {
		t.Errorf("an error in the normal view lost its text: %s", rec.Body.String())
	}
}

type errString string

func (e errString) Error() string { return string(e) }

// The page asks for the chat it was shown: by label, which the server maps
// back to the real address; and a label it never gave is not a way in.
func TestPrivateViewOpensTheChatItShowed(t *testing.T) {
	var asked []string
	adminUseFake(t, func(_ context.Context, cmd string, args []string, w io.Writer) error {
		asked = append(asked, cmd+" "+strings.Join(args, " "))
		if cmd == "chats" {
			io.WriteString(w, `[{"jid":"447700900101@s.whatsapp.net","name":"Maya Lindqvist","kind":"person","messages":4}]`)
			return nil
		}
		io.WriteString(w, `{"chat":{"jid":"447700900101@s.whatsapp.net","name":"Maya Lindqvist"},"messages":[]}`)
		return nil
	})
	srv := privateServer(t)
	var list []struct {
		JID  string `json:"jid"`
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(adminGet(t, srv, "/api/chats", withPrivateCookie).Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("chats: %v %d", err, len(list))
	}
	if list[0].Name != "Contact 1" || list[0].Kind != "person" || !regexp.MustCompile(`^id[0-9a-f]{12}$`).MatchString(list[0].JID) {
		t.Fatalf("the chat as shown: %+v", list[0])
	}
	rec := adminGet(t, srv, "/api/thread?"+url.Values{"chat": {list[0].JID}, "limit": {"30"}}.Encode(), withPrivateCookie)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "Maya") {
		t.Fatalf("thread: %d %s", rec.Code, rec.Body.String())
	}
	if last := asked[len(asked)-1]; !strings.Contains(last, "447700900101@s.whatsapp.net") || strings.Contains(last, list[0].JID) {
		t.Errorf("thread asked %q: the label did not go back to the chat", last)
	}
	adminGet(t, srv, "/api/thread?chat=idffffffffffff", withPrivateCookie)
	if last := asked[len(asked)-1]; !strings.Contains(last, "idffffffffffff") {
		t.Errorf("a label nobody was given: %q", last)
	}
}

// The page itself: the view is the server's to say, and nothing opens WhatsApp
// from a hidden page. Read from the source, as the other page tests do.
func TestPrivatePageShape(t *testing.T) {
	js, err := adminPage.ReadFile("adminpage/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	for _, want := range []string{
		`document.querySelector('meta[name="wa-private"]')`,
		"if (privateView) return null;",
		"'PRIVATE · '",
		"private-banner",
		"/private/on",
		"/private/off",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	// waUrl is where every link to WhatsApp is made: the guard is its first line.
	i := strings.Index(src, "function waUrl(phone, draft) {\n")
	if i < 0 || !strings.HasPrefix(src[i+len("function waUrl(phone, draft) {\n"):], "  if (privateView) return null;") {
		t.Error("waUrl does not refuse first thing in the private view")
	}
	// A real address left in the address bar is replaced before anything loads.
	if g, r := strings.Index(src, "history.replaceState(null, '', '#/today')"), strings.Index(src, "\nroute();\n"); g < 0 || r < 0 || g > r {
		t.Error("the address bar is not cleaned before the first route")
	}
	if !strings.Contains(adminPrivateMeta, `name="wa-private"`) || !strings.Contains(adminPrivateMetaForced, `content="forced"`) {
		t.Error("the server's markers do not match what the page reads")
	}
}

func TestAdminPrivateFlagTakesNoWords(t *testing.T) {
	for _, o := range []struct {
		pos []string
		o   opts
	}{{[]string{"install"}, opts{private: true}}, {nil, opts{private: true, service: true}}, {[]string{"x"}, opts{private: true, demo: true}}} {
		if err := runAdmin(context.Background(), io.Discard, nil, "", o.pos, o.o, time.Time{}, time.Time{}); err == nil || !strings.Contains(err.Error(), "--") {
			t.Errorf("wa admin %v %+v: %v", o.pos, o.o, err)
		}
	}
}

// wa admin --private, start to finish, on the invented world: it shows the
// chats and hides every name; and it never takes over a port that something
// else holds, which could be the page that shows them.
func TestRunAdminPrivate(t *testing.T) {
	var opened []string
	oldOpen := adminOpen
	adminOpen = func(link string) { opened = append(opened, link) }
	defer func() { adminOpen = oldOpen }()
	_, restore, err := demoSetup(t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	t.Setenv("HOME", t.TempDir())

	// Something already holds the port: not reused, whoever it is.
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	err = runAdmin(context.Background(), io.Discard, nil, "", nil, opts{private: true, port: busy.Addr().(*net.TCPAddr).Port}, time.Time{}, time.Time{})
	if err == nil || !strings.Contains(err.Error(), "port") || len(opened) != 0 {
		t.Fatalf("a busy port: %v, opened %v", err, opened)
	}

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
		done <- runAdmin(ctx, out, nil, "", nil, opts{private: true, port: port, print: true}, time.Time{}, time.Time{})
	}()
	var link string
	for i := 0; i < 200 && link == ""; i++ {
		time.Sleep(25 * time.Millisecond)
		link = regexp.MustCompile(`http://127\.0\.0\.1:\d+/\?t=[0-9a-f]{64}`).FindString(out.String())
	}
	if link == "" {
		t.Fatalf("no link printed: %q", out.String())
	}
	if !strings.Contains(out.String(), "hidden") {
		t.Errorf("the start text does not say what it does: %q", out.String())
	}
	jar := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := jar.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].Name != adminCookie {
		t.Fatalf("the link sets %v", cookies)
	}
	get := func(path string) string {
		req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+path, nil)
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
	today := get("/api/today")
	if strings.Contains(today, "Maya") || strings.Contains(today, "7700") || !strings.Contains(today, `"need"`) || !strings.Contains(today, "Contact ") {
		t.Errorf("Today in the private view: %.300s", today)
	}
	if page := get("/"); !strings.Contains(page, adminPrivateMetaForced) {
		t.Error("the page does not say it is private")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stopped with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it did not stop")
	}
	if len(opened) != 0 {
		t.Errorf("--print opened %v", opened)
	}
}
