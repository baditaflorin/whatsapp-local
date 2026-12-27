package main

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The page is meant to be calm for a tired reader: a status that is fine is
// quiet, lists start short, times are words, and the text can be read. Like the
// other page tests, most of these pin the shape of the source, because the
// page's JavaScript has no runtime test in CI; what can run does run (the time
// helpers, in node, when node is installed) and the rest was looked at in a
// browser on invented data.

func readPage(t *testing.T, name string) string {
	t.Helper()
	b, err := adminPage.ReadFile("adminpage/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ---- colour: every text and background pair the page uses reaches 4.5:1

var cssColour = regexp.MustCompile(`--([a-z-]+):\s*#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})\b`)

// cssTokens reads the colour variables of the rule that starts at open.
func cssTokens(t *testing.T, css, open string) map[string]string {
	t.Helper()
	i := strings.Index(css, open)
	if i < 0 {
		t.Fatalf("app.css has no rule %q", open)
	}
	rest := css[i+len(open):]
	j := strings.Index(rest, "}")
	if j < 0 {
		t.Fatalf("app.css rule %q never closes", open)
	}
	out := map[string]string{}
	for _, m := range cssColour.FindAllStringSubmatch(rest[:j], -1) {
		hex := strings.ToLower(m[2])
		if len(hex) == 3 {
			hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
		}
		out[m[1]] = hex
	}
	return out
}

func luminance(hex string) float64 {
	v, _ := strconv.ParseUint(hex, 16, 32)
	ch := func(c uint64) float64 {
		x := float64(c) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(v>>16&255) + 0.7152*ch(v>>8&255) + 0.0722*ch(v&255)
}

func contrastRatio(a, b string) float64 {
	x, y := luminance(a), luminance(b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

// Text must reach 4.5:1 on what it sits on, in the light theme, in the dark one
// that follows the Mac and in the dark one you pick. A pair that fails is a
// reader who cannot read it; the old accent green was 4.14:1 on white.
func TestPageColoursReachAA(t *testing.T) {
	css := readPage(t, "app.css")
	light := cssTokens(t, css, ":root {")
	darkAuto := cssTokens(t, css, ":root:not([data-theme]) {")
	darkPicked := cssTokens(t, css, ":root[data-theme=dark] {")
	if !reflect.DeepEqual(darkAuto, darkPicked) {
		t.Errorf("the two dark themes differ (one follows the Mac, one is picked, and they must be the same):\n%v\n%v", darkAuto, darkPicked)
	}
	// text token, what it sits on, where
	pairs := [][3]string{
		{"ink", "panel", "text on a card"}, {"ink", "bg", "text on the page"},
		{"muted", "panel", "small grey text on a card"}, {"muted", "bg", "small grey text on the page and in a quiet pill"},
		{"muted", "theirs", "a time or name on someone else's message"}, {"ink", "theirs", "someone else's message"},
		{"ink", "mine", "your message"}, {"mine-muted", "mine", "a time or quote on your message"},
		{"accent", "panel", "a link on a card"}, {"accent", "bg", "a link on the page"},
		{"accent-ink", "accent", "a button, the tab you are on"},
		{"warn", "warn-bg", "a warning"}, {"bad", "bad-bg", "a problem"}, {"ok", "ok-bg", "a good state tag"},
		{"warn", "panel", "an amber number"}, {"bad", "panel", "a red number"}, {"ok", "panel", "a green number"},
		{"av-a-ink", "av-a", "a face"}, {"av-b-ink", "av-b", "a face"}, {"av-c-ink", "av-c", "a face"},
		{"av-d-ink", "av-d", "a face"}, {"av-e-ink", "av-e", "a face"}, {"av-f-ink", "av-f", "a face"},
	}
	for name, theme := range map[string]map[string]string{"light": light, "dark": darkAuto} {
		for _, p := range pairs {
			fg, okF := theme[p[0]]
			bg, okB := theme[p[1]]
			if !okF || !okB {
				t.Errorf("%s theme has no %s or %s", name, p[0], p[1])
				continue
			}
			if r := contrastRatio(fg, bg); r < 4.5 {
				t.Errorf("%s theme: %s (#%s on #%s) is %.2f:1, below 4.5:1 (%s)", name, p[0], fg, bg, r, p[2])
			}
		}
	}
}

// A status that is fine is grey; colour is for what needs a look. Controls are
// big enough to touch. The header's tabs get a row of their own before they wrap.
func TestPageIsQuietAndTouchable(t *testing.T) {
	css := readPage(t, "app.css")
	rule := func(sel string) string {
		i := strings.Index(css, "\n"+sel+" {")
		if i < 0 {
			t.Fatalf("app.css has no rule %s", sel)
		}
		rest := css[i+1:]
		return rest[:strings.Index(rest, "}")]
	}
	if pill := rule(".pill"); strings.Contains(pill, "--ok") || strings.Contains(pill, "--accent") {
		t.Errorf("a pill that says all is well is green again:\n%s", pill)
	}
	for _, want := range []string{
		".pill.warn {", ".pill.bad {",
		"@media (pointer: coarse)", "min-height: 44px",
		"nav { flex: 1 1 100%; order: 3; flex-wrap: nowrap; overflow-x: auto;",
		".msg.me .who, .msg.me .quote { color: var(--mine-muted); }",
		".day {", "details.fine", "dialog.keys", "kbd {", "time { white-space: nowrap; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lost %q", want)
		}
	}
	coarse := css[strings.Index(css, "@media (pointer: coarse)"):]
	coarse = coarse[:strings.Index(coarse, "\n}\n")]
	for _, el := range []string{"button", "a.btn", "nav a", "select", "input", "summary", ".qrow", "tr.click"} {
		if !strings.Contains(coarse, el) {
			t.Errorf("on a touch screen %s is not 44 px high", el)
		}
	}
}

// ---- the source: what each of the ten changes looks like

func TestAdminPageIsCalm(t *testing.T) {
	src := readPage(t, "app.js")

	// 1: the header says "copy 4 min old", quietly, and Today repeats it only when the list may be stale.
	if !strings.Contains(src, "'copy ' + copyAge(s.manifest.created_at)") || strings.Contains(src, "'copy of your chats '") {
		t.Error("the header pill is not the short, quiet 'copy N min old'")
	}
	today := funcBody(t, src, "todayView")
	if strings.Contains(today, "'pill") {
		t.Errorf("Today has a pill of its own again: the header and the line under it say how old the copy is:\n%s", today)
	}

	// 4: a queue row is a name, one line of what they said, one line of facts.
	if strings.Contains(today, "qwhy") || !strings.Contains(today, "class: 'qtext'") || !strings.Contains(today, "class: 'qfacts'") {
		t.Error("a Today row is not a name, a line of text and a line of facts")
	}
	if n := strings.Count(today, "tag("); n > 2 { // the kind and "group" are all a row needs
		t.Errorf("a Today row builds %d tags: the facts are one line of words", n)
	}

	// 5, 6: Today opens on the top chat when the screen is wide, and shows seven rows.
	if !strings.Contains(today, "const draftSaid = (r.why || []).some((w) => /draft #\\d/.test(w));") || !strings.Contains(today, "r.draft && !draftSaid ?") {
		t.Error("a Today row can say 'draft #N waits' twice")
	}
	for _, want := range []string{"window.matchMedia('(min-width: 901px)').matches) show(0)", "visible = QUEUE_START", "if (i >= visible) visible = i + 1;", "'Show ' + (rows.length - visible) + ' more'"} {
		if !strings.Contains(today, want) {
			t.Errorf("Today lost %q", want)
		}
	}
	if !strings.Contains(src, "const LIST_START = 10, QUEUE_START = 7;") {
		t.Error("lists do not start at ten rows (seven on Today)")
	}

	// 6: a long table starts short, and the rest is one button away that keeps focus.
	table := funcBody(t, src, "table")
	for _, want := range []string{"function table(head, rows, limit, none)", "'Show ' + (rows.length - limit) + ' more'", "first.focus()"} {
		if !strings.Contains(table, want) {
			t.Errorf("table() lost %q", want)
		}
	}
	for fn, n := range map[string]int{"waiting": 3, "promises": 1, "drafts": 1} {
		if got := strings.Count(funcBody(t, src, fn), "LIST_START"); got != n {
			t.Errorf("%s() starts %d of its lists short, want %d", fn, got, n)
		}
	}

	// 7: times are words, with the exact time on hover, from the server's timestamp.
	for _, bad := range []string{"' d'", "' h'", "' mo'"} {
		if strings.Contains(src, bad) {
			t.Errorf("a time still ends in %s", bad)
		}
	}
	// 'now' is the word copyAge and the header compare with: under a minute and a half.
	if ago := funcBody(t, src, "ago"); !strings.Contains(ago, "' hours'") || !strings.Contains(ago, "' months'") || !strings.Contains(ago, "dayCount(") || !strings.Contains(ago, "if (s < 90) return 'now';") {
		t.Errorf("ago() does not spell its units:\n%s", ago)
	}
	if w := funcBody(t, src, "when"); !strings.Contains(w, "h('time', { datetime: iso, title: stamp(iso) }") || strings.Contains(w, "innerHTML") {
		t.Errorf("when() is not a <time> with the exact time on hover:\n%s", w)
	}
	if n := len(regexp.MustCompile(`[^A-Za-z]when\(`).FindAllString(src, -1)); n < 9 {
		t.Errorf("only %d uses of when(): the lists show times as bare text again", n)
	}

	// 8: a conversation has a divider where the day changes, and a time (not a date) on each message.
	th := funcBody(t, src, "threadView")
	if !strings.Contains(th, "class: 'day'") || !strings.Contains(th, "dayKey(m.time) !== day") || !strings.Contains(th, "clock(m.time)") {
		t.Errorf("a conversation has no day dividers:\n%s", th)
	}

	// 9: Health says the state first and folds what is fine away, closed.
	health := funcBody(t, src, "health")
	for _, want := range []string{"Everything is in order", "thing needs fixing", "h('details', { class: 'fine' }", "'Show the '", "bad.length ? card('Needs a look'"} {
		if !strings.Contains(health, want) {
			t.Errorf("Health lost %q:\n%s", want, health)
		}
	}
	if strings.Contains(health, "open: ") || strings.Contains(health, "'open'") {
		t.Error("the fine checks are open again")
	}

	// 10: keys. g then a letter goes to a tab, and the letters are the tabs.
	tabs := map[string]bool{}
	for _, m := range regexp.MustCompile(`\['#/(\w+)', '[^']+'\]`).FindAllStringSubmatch(src[:strings.Index(src, "const PREFS_KEY")], -1) {
		tabs[m[1]] = true
	}
	i := strings.Index(src, "const GO = {")
	if i < 0 || len(tabs) != 9 {
		t.Fatalf("no GO map, or %d tabs", len(tabs))
	}
	goLine := src[i : i+strings.Index(src[i:], "};")]
	letters, targets := map[string]bool{}, map[string]bool{}
	for _, m := range regexp.MustCompile(`(\w): '(\w+)'`).FindAllStringSubmatch(goLine, -1) {
		if letters[m[1]] {
			t.Errorf("g then %s is on two tabs", m[1])
		}
		letters[m[1]], targets[m[2]] = true, true
	}
	if !reflect.DeepEqual(targets, tabs) {
		t.Errorf("g goes to %v, the tabs are %v", targets, tabs)
	}
	for _, want := range []string{
		"e.stopImmediatePropagation()", // g then d is Drafts, not Done on Today
		"e.target.isContentEditable", "textarea", "e.metaKey || e.ctrlKey || e.altKey",
		"document.querySelector('dialog[open]')", "dlg.showModal()", "'Keys ?'",
		"else if (e.key === 'd' && cur >= 0) change('done', { chat: rows[cur].jid }, rows[cur].jid);",
		"else if (e.key === 's' && cur >= 0) change('done', { chat: rows[cur].jid, snooze: '1d' }, rows[cur].jid);",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lost %q", want)
		}
	}
	// ... and the focus you were on is not lost when the page reloads after an action.
	if !strings.Contains(src, "const hadFocus = main.contains(document.activeElement)") || !strings.Contains(src, "(main.querySelector('.qrow.sel') || main).focus({ preventScroll: true })") {
		t.Error("an action loses the focus")
	}
	// None of this adds a way to write: the same seven actions, the same three fetches.
	if n := strings.Count(src, "fetch("); n != 3 {
		t.Errorf("%d fetch calls, want 3", n)
	}
}

// The README says what the page does with the keyboard and with its colours.
func TestPageCalmIsDocumented(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme := string(b)
	for _, want := range []string{"Press `?` on any tab for the keys", "`g` then a letter goes to a tab", "at least 4.5:1 contrast", "44 pixels tall", "grey while the copy is fresh", "It has nine tabs"} {
		if !strings.Contains(readme, want) {
			t.Errorf("README lost %q", want)
		}
	}
}

// The time helpers run in node, where there is one: the words a person reads
// ("3 hours", "Yesterday") are not worth a guess.
func TestPageTimeWordsRunInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the time helpers are pinned by their source only")
	}
	src := readPage(t, "app.js")
	line := func(prefix string) string {
		i := strings.Index(src, "\n"+prefix)
		if i < 0 {
			t.Fatalf("no line %q", prefix)
		}
		rest := src[i+1:]
		return rest[:strings.Index(rest, "\n")]
	}
	script := strings.Join([]string{
		funcBody(t, src, "ago"), line("const dayCount = "), line("const daysSince = "), line("const dayKey = "), funcBody(t, src, "dayName"),
		`const now = Date.now(), at = (ms) => new Date(now - ms).toISOString();
const min = 60e3, hour = 60 * min, day = 24 * hour;
const yest = new Date(); yest.setDate(yest.getDate() - 1);
const old = new Date(); old.setDate(old.getDate() - 5);
console.log(JSON.stringify({
  none: ago(''), now: ago(at(30e3)), min: ago(at(14 * min)), hours: ago(at(3 * hour)), days: ago(at(3 * day)),
  fortyDays: ago(at(40 * day)), months: ago(at(100 * day)), one: dayCount(1), two: dayCount(2),
  overADay: ago(at(27 * hour)), almost: ago(at(23 * hour)), zero: daysSince(0), dayTwo: daysSince(2),
  today: dayName(new Date().toISOString()), yesterday: dayName(yest.toISOString()), older: dayName(old.toISOString()),
}));`,
	}, "\n")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "-e", script).Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("node said %q: %v", out, err)
	}
	want := map[string]string{
		"none": "", "now": "now", "min": "14 min", "hours": "3 hours", "days": "3 days", "fortyDays": "40 days", "months": "3 months",
		"one": "1 day", "two": "2 days", "today": "Today", "yesterday": "Yesterday",
		"overADay": "1 day", "almost": "23 hours", "zero": "today", "dayTwo": "2 days",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
	if o := got["older"]; o == "Today" || o == "Yesterday" || !regexp.MustCompile(`\d`).MatchString(o) {
		t.Errorf("a day five days ago is %q: it should be a date", o)
	}
}
