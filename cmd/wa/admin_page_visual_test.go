package main

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The page shows before it tells: drawings, faces and bars stand where words
// were. Like the other page tests these pin the shape of the source; how it
// looks was checked in a browser on invented data.

// pageObject returns the source of the top-level object or list const name.
func pageObject(t *testing.T, src, name string) string {
	t.Helper()
	i := strings.Index(src, "\nconst "+name+" = ")
	if i < 0 {
		t.Fatalf("app.js has no const %s", name)
	}
	rest := src[i+1:]
	end := regexp.MustCompile(`(?m)[}\]];$`).FindStringIndex(rest)
	if end == nil {
		t.Fatalf("const %s never closes", name)
	}
	return rest[:end[1]]
}

// Every drawing the page asks for is one it has: a name with a typo would
// quietly draw the speech bubble instead.
func TestAdminPageIconsExist(t *testing.T) {
	src := readPage(t, "app.js")
	have := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^  (\w+): 'M`).FindAllStringSubmatch(pageObject(t, src, "ICONS"), -1) {
		have[m[1]] = true
	}
	if len(have) < 40 {
		t.Fatalf("only %d drawings found", len(have))
	}
	asked := map[string]string{} // name → where
	take := func(where, re, text string) {
		found := regexp.MustCompile(re).FindAllStringSubmatch(text, -1)
		if len(found) == 0 {
			t.Errorf("no drawing is named in %s: the test no longer sees it", where)
		}
		for _, m := range found {
			asked[m[1]] = where
		}
	}
	take("ic() calls", `[^A-Za-z]ic\('(\w+)'`, src)
	for _, name := range []string{"BUTTON_ICONS", "TAB_ICONS", "TILE_ICONS", "STATUS_ICON", "CHAT_ICON", "MEDIA_ICON"} {
		take(name, `: '(\w+)'`, pageObject(t, src, name))
	}
	take("KINDS", `\w+: \['(\w+)'`, pageObject(t, src, "KINDS"))
	take("REASONS", `\$/, '(\w+)'`, pageObject(t, src, "REASONS"))
	take("PARTS", `, '(\w+)'\]`, pageObject(t, src, "PARTS"))
	take("face and setFace", `(?:face\(label|setFace\(b, [^,]+), '(\w+)'`, src)
	take("the theme button", `(?:auto|light|dark): '(\w+)'`, src)
	for name, where := range asked {
		if !have[name] {
			t.Errorf("%s asks for a drawing %q that is not in ICONS", where, name)
		}
	}
}

func TestAdminPageShowsBeforeItTells(t *testing.T) {
	src, css := readPage(t, "app.js"), readPage(t, "app.css")
	has := func(where, body string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s lost %q", where, want)
			}
		}
	}
	today := funcBody(t, src, "todayView")

	// A drawing is decoration to a screen reader: what it says is beside it.
	has("ic", src, "'aria-hidden': 'true', focusable: 'false'")

	// 1, 2: tabs and buttons wear a drawing and keep their word.
	has("renderNav()", funcBody(t, src, "renderNav"), "ic(TAB_ICONS[key]), label,")
	has("button", src, "face(label));")

	// 3: a face for every chat, and a label on the ones that are a drawing.
	has("avatar()", funcBody(t, src, "avatar"), "role: 'img', 'aria-label': kind", "initials(name) || ic('person')")
	has("named", src, "const named = (name, kind, mark) => h('span', { class: 'person' }, avatar(name, kind, mark), h('span', null, name));")

	// 4, 5: what a chat needs is on its face and counted under the headline, with a label.
	has("badge()", funcBody(t, src, "badge"), "role: 'img', 'aria-label': label || k[1], title: label || k[1]")
	has("Today", today, "avatar(r.chat || r.jid, r.group ? 'group' : 'person', badge(r.kind)),\n        h('div', { class: 'qbody' },", "class: 'strip'", "class: 'count-chip'")
	if strings.Contains(today, "Most pressing first") {
		t.Error("Today explains its order in a sentence again")
	}

	// 6: a reason is a drawing and a few words, and the whole sentence for a screen reader.
	has("reason()", funcBody(t, src, "reason"), "class: 'sr' }, why)", "'aria-hidden': 'true' }, why.replace(r[0], r[2])")
	has("Today", today, "facts.map(reason)")

	// 7, 10: waiting is bars, and the words stay beside them.
	has("meter()", funcBody(t, src, "meter"), "days > 2 ? ' late' : ''")
	has("app.js", src, "const agedDays = (days) => h('span', { class: 'aged' }, meter(days), daysSince(days));", "daysBar(a.days, max)")

	// 8: "[photo]" is a drawing, named for a screen reader.
	has("rich()", funcBody(t, src, "rich"), "class: 'sr' }, word + ': '")

	// 9, 11, 12, 13: tiles, drafts, rounds and join requests are drawn.
	has("tile()", funcBody(t, src, "tile"), "ic(TILE_ICONS[label])")
	has("steps()", funcBody(t, src, "steps"), "role: 'img', 'aria-label': label",
		"if (list.length > 40) return h('progress', { value: String(done), max: String(list.length), 'aria-label': label });")
	has("rounds()", funcBody(t, src, "rounds"), "n.waiting = Math.max(0,", "h('b', null, num(n[k])), label")
	has("track()", funcBody(t, src, "track"), "h('span', null, state)")
	has("drafts()", funcBody(t, src, "drafts"), "steps(list),", "rounds(camps || [])")
	has("overview()", funcBody(t, src, "overview"), "rounds(d.campaigns || [])", "track(r.state)")
	has("requests()", funcBody(t, src, "requests"), "track(q.state)")

	// 14-19: links, health, header, empty lists, tags and the footer.
	has("app.js", src, "k.kind === 'social' ? 'people' : 'globe'", "tag(c.status, c.status, c.status)", "ic(state, 'big'), headline",
		"ic('clock'), 'copy ' + copyAge(", "ic('eyeOff'), 'Hide names'", "ic('reload'), 'Reload'", "icon ? ic(icon, 'big') : null", "ic('keyboard'), 'Keys ?'")

	// 20: a row that opens something says so.
	has("app.css", css, `tr.click > td:last-child::after { content: "›";`)

	// On a phone the header fits, and the one link in the count strip can be hit.
	has("app.css", css, ".snap .btn, .snap button { white-space: nowrap; }", ".snap > button:not(.pill) { font-size: 0;",
		`a.count-chip::after { content: ""; position: absolute; inset: -9px 0; }`)

	// The way back to the list is for a narrow screen only, anchors included.
	has("app.css", css, ".back, a.btn.back { display: none;", ".back, a.btn.back { display: inline-flex; }")
}

// A part that is not there is left out, not written as "null": the drafts card
// has no round filter with one round, and a short chat list no "Show more".
func TestAdminPageLeavesMissingPartsOut(t *testing.T) {
	src := readPage(t, "app.js")
	for _, want := range []string{
		"const put = (el, ...kids) => el.replaceChildren(...kids.filter((k) => k != null && k !== false));",
		"put(body,\n          camps.length > 1 ?",
		"put(list, table([['Chat'],",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lost %q", want)
		}
	}
}

// The pieces that turn words into drawings run in node, where there is one,
// against a stand-in for the page.
func TestAdminPageDrawingsRunInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed: the drawings are pinned by their source only")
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
		`class N { constructor(t) { this.nodeType = 1; this.t = t; this.kids = []; this.a = {}; }
  append(k) { this.kids.push(k); } setAttribute(k, v) { this.a[k] = v; } addEventListener() {} set className(v) { this.a.class = v; }
  get seen() { return this.a['aria-hidden'] === 'true' ? '' : this.kids.map((k) => k.seen).join(''); } }
globalThis.document = { createElement: (t) => new N(t), createElementNS: (_, t) => new N(t), createTextNode: (d) => ({ nodeType: 3, seen: d }) };
const SVGNS = '';`,
		funcBody(t, src, "h"), funcBody(t, src, "svg"), pageObject(t, src, "ICONS"), line("const ic = "),
		funcBody(t, src, "initials"), pageObject(t, src, "REASONS"), funcBody(t, src, "reason"),
		pageObject(t, src, "MEDIA_ICON"), funcBody(t, src, "rich"), funcBody(t, src, "linkText"), funcBody(t, src, "markPhrase"), line("const ageSteps = "),
		`const tag = (t) => h('span', null, t);`,
		`const read = (v) => (Array.isArray(v) ? v.map((p) => (typeof p === 'string' ? p : p.seen)).join('') : typeof v === 'string' ? v : v.seen);
const check = (got, want) => { if (got !== want) { console.log(JSON.stringify(got) + ' is not ' + JSON.stringify(want)); process.exitCode = 1; } };
check(initials('Amara Okafor'), 'AO'); check(initials('maya'), 'M'); check(initials('Contact 12'), 'C1'); check(initials('+40 700 000 001'), '');
check(initials('Ana 🌿 (work) Pop'), 'AP'); check(initials(''), '');
check(read(rich('[photo] The ridge')), 'photo: The ridge'); check(read(rich('[voice message]')), 'voice message'); check(read(rich('[message type 14, no text]')), 'message with no text');
check(read(rich('[1] a note')), '[1] a note'); check(read(rich('see [photo] later')), 'see [photo] later');
for (const why of ['wrote last', 'asked to join Mountain Writers Circle, drafted', 'draft #3 waits to be opened', 'something new']) {
  check(read(reason(why)).includes(why), true);
}
check(reason('asked to join Circle, new').kids[1].kids[0].seen, 'Circle'); check(reason('draft #7 opened, not seen sent').kids[1].kids[0].seen, 'draft #7 not sent');
check([0, 1, 2, 3, 7, 8].map(ageSteps).join(), '1,2,2,3,3,4');
// A link reads as it was sent, and the bold part is the website it goes to.
for (const [link, site] of [['https://amara.example/writing', 'amara.example'], ['https://paypal.example@evil.example/x', 'evil.example'],
  ['https://a@b@evil.example', 'evil.example'], ['https://evil.example\\@paypal.example', 'evil.example'], ['https://paypal.example.evil.example/paypal.example', 'paypal.example.evil.example'],
  ['//evil.example/x', 'evil.example'], ['http:/evil.example', 'evil.example'], ['example.org:8080/a?b=https://c.example', 'example.org:8080'], ['www.example.com#@x.example', 'www.example.com']]) {
  const e = linkText(link);
  check(read(e), link); check(e.kids[1].seen, site);
}
check(read(markPhrase("Sure, I'll send it", "i'll send")), "Sure, I'll send it");`,
	}, "\n")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "-e", script).CombinedOutput()
	if err != nil {
		t.Errorf("node: %v\n%s", err, out)
	}
}

// Whose move it is and who said what look the same on every screen.
func TestAdminPageSaysWhoseMove(t *testing.T) {
	src := readPage(t, "app.js")
	has := func(name string, wants ...string) {
		t.Helper()
		body := funcBody(t, src, name)
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s() lost %q", name, want)
			}
		}
	}
	if !strings.Contains(src, "const move = (yours) => (yours ? badge('reply', 'your move') : badge('follow', 'their move'));") {
		t.Error("the two move marks changed")
	}
	has("waiting", "move(true), 'Waiting for your reply'", "move(false), 'You wrote last'", "bubble(false,", "bubble(true,")
	has("chats", "turn.has(c.jid) ? move(turn.get(c.jid)) : null")
	// The end of a chat with one person only: a group has no single turn.
	has("threadView", "t.chat.kind === 'person'", "'Their move · you wrote ' : 'Your move · they wrote '")
	// A chip filters the queue, and which one is in the address.
	has("todayView", "'aria-pressed': String(only === k)", "history.replaceState(null, '', only ? '#/today/' + only : '#/today');", "'Their move: no answer yet'")
	has("search", "bubble(m.from_me,")
	has("promises", "bubble(true,", "markPhrase(s, q.phrase)")
	has("requests", "funnel(r.counts)")
}

// A person with no chat (a saved draft for someone new) is not an error.
func TestAdminPageNothingToReadIsNotAFailure(t *testing.T) {
	js := readPage(t, "app.js")
	for _, want := range []string{"/^no chat matches /.test(e.message)", "'No messages with them yet.'", "pane.replaceChildren(back(), noThread(e))", "...extra, noThread(e)"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js is missing %q", want)
		}
	}
}
