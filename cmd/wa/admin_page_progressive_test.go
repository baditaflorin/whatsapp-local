package main

import (
	"regexp"
	"strings"
	"testing"
)

// funcBody returns the source of the top-level function name in the page's
// JavaScript, from its first line to the closing brace at column 0.
func funcBody(t *testing.T, src, name string) string {
	t.Helper()
	for _, head := range []string{"async function " + name + "(", "function " + name + "("} {
		if i := strings.Index(src, "\n"+head); i >= 0 {
			body := src[i+1:]
			if j := strings.Index(body, "\n}\n"); j > 0 {
				return body[:j+2]
			}
			return body
		}
	}
	t.Fatalf("the page has no function %s", name)
	return ""
}

// The page shows each section when its own call answers: one slow call holds
// back one section, not the screen (measured 2026-12-14: six calls of 10 to
// 60 s each under a busy Mac, and the page said only "Loading..." until the
// last one came back).
//
// The page's JavaScript has no runtime test in CI, so this pins the shape of
// the source; the behaviour was looked at in a browser with slow invented data.
func TestAdminPageShowsEachSectionAsItArrives(t *testing.T) {
	js, err := adminPage.ReadFile("adminpage/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)

	// The tab views start their calls and return at once: none waits for data.
	for _, name := range []string{"overview", "waiting", "requests", "drafts", "today", "health", "promises"} {
		body := funcBody(t, src, name)
		if strings.Contains(body, "await ") || strings.Contains(body, "settled(") {
			t.Errorf("%s waits for its data before it shows anything:\n%s", name, body)
		}
		if strings.HasPrefix(body, "async ") {
			t.Errorf("%s is async: a view returns its sections at once", name)
		}
		if !strings.Contains(body, "later(") {
			t.Errorf("%s shows no section through later()", name)
		}
	}
	// The chats view has click handlers that wait; the chat it opens does not hold the page.
	if chats := funcBody(t, src, "chats"); strings.Contains(chats, "await api('thread'") || strings.HasPrefix(chats, "async ") {
		t.Error("the chats view waits for the open chat before it shows the list")
	}
	if strings.Contains(src, "const settled") || strings.Contains(src, "failedNote") {
		t.Error("the all-or-nothing settled() is back")
	}

	// later(): a placeholder at once; a section dropped if you moved on, before
	// its build runs and again before it is swapped in; a failure stays in its
	// own section.
	later := funcBody(t, src, "later")
	if n := strings.Count(later, "mine !== current"); n < 2 {
		t.Errorf("later() checks that you are still on the tab %d times, want at least 2", n)
	}
	for _, want := range []string{"const mine = current, view = viewCtx;", "view.n++;", "if (--view.n === 0 && view.idle) view.idle();", "sectionFailed(", "slot.replaceWith(", "'aria-busy'"} {
		if !strings.Contains(later, want) {
			t.Errorf("later() lost %q", want)
		}
	}
	if !regexp.MustCompile(`(?s)value = await promise;\s*if \(mine !== current\) return;\s*out = build\(value\)`).MatchString(later) {
		t.Error("later() must check the tab before it builds: a build can take keys and the Today row")
	}
	if fail := funcBody(t, src, "sectionFailed"); !strings.Contains(fail, "Try again") || !strings.Contains(fail, "route(true)") {
		t.Error("a section that failed offers Try again")
	}

	// The overview's sections share calls: one call each, not one per section.
	ov := funcBody(t, src, "overview")
	for _, name := range []string{"digest", "daily", "schema", "requests", "unread", "today"} {
		if n := strings.Count(ov, "api('"+name+"')"); n != 1 {
			t.Errorf("the overview makes the %s call %d times, want 1", name, n)
		}
	}
	if n := strings.Count(ov, "digest,"); n < 4 {
		t.Errorf("the overview's sections of the digest share its call: %d uses", n)
	}

	// The header asks for the copy's age and the health together, and each pill
	// appears on its own.
	snap := funcBody(t, src, "snap")
	if strings.Contains(snap, "await ") || strings.Count(snap, "api('") != 2 {
		t.Errorf("snap() waits, or asks for something other than status and doctor:\n%s", snap)
	}
	if !strings.Contains(snap, "'Reload'") || strings.Index(snap, "'Reload'") > strings.Index(snap, "api('status')") {
		t.Error("the Reload button is on the page before the header's calls answer")
	}

	// A move to another tab forgets the row an action wanted to keep.
	if !strings.Contains(src, "if (!quiet) { flash(null); keepSel = null; }") {
		t.Error("route() lets a stale row selection outlive a move to another tab")
	}

	// The placeholders are plain classes: the page may not set a style attribute.
	css, _ := adminPage.ReadFile("adminpage/app.css")
	for _, want := range []string{".skel", ".sk ", ".tile.loading", "prefers-reduced-motion"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("app.css lost %q", want)
		}
	}
	if strings.Contains(src, "style:") || strings.Contains(src, ".style.") {
		t.Error("app.js sets a style: the content security policy refuses it")
	}
}

// The page's front page, its counts, its reload and its look. Like the test
// above, these pin the shape of the source; the behaviour was looked at in a
// browser.
func TestAdminPageShell(t *testing.T) {
	js, _ := adminPage.ReadFile("adminpage/app.js")
	css, _ := adminPage.ReadFile("adminpage/app.css")
	html, _ := adminPage.ReadFile("adminpage/index.html")
	src, style, doc := string(js), string(css), string(html)

	// 1: Today is the front page, and Overview has an address of its own.
	if !strings.Contains(src, "const name = m[1] || 'today'") || !strings.Contains(src, "['#/today', 'Today'], ['#/overview', 'Overview']") {
		t.Error("the page does not open on Today")
	}
	if strings.Contains(src, "['#/', ") {
		t.Error("a tab is the bare #/ again")
	}

	// 2: the tab labels and the browser tab's title carry three counts and nothing else.
	if !strings.Contains(src, "const badges = { today: null, requests: null, drafts: null }") {
		t.Error("the counts on the tabs are not exactly today, requests and drafts")
	}
	i := strings.Index(src, "function noteCount(")
	if i < 0 {
		t.Fatal("no noteCount")
	}
	body := src[i : i+strings.Index(src[i:], "\n}\n")]
	for _, bad := range []string{"name:", ".chat", ".text", ".phone", ".jid", ".sender"} {
		if strings.Contains(body, bad) {
			t.Errorf("noteCount reads %s: a count is all that goes in a title", bad)
		}
	}
	if !strings.Contains(src, "document.title = (demo ? 'DEMO · ' : '') + (privateView ? 'PRIVATE · ' : '') + (badges.today > 0 ? '(' + badges.today + ') ' : '') + 'WhatsApp · local';") {
		t.Error("the browser tab's title is a count and a fixed name")
	}

	// 3: it looks again once a minute while you look at it, and says a newer copy is there.
	for _, want := range []string{"setInterval(poll, 60e3)", "if (document.hidden) return;", "visibilitychange", "a newer copy is ready"} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lost %q", want)
		}
	}

	// 4: after an action the old screen stays, dimmed, until the new one is complete.
	for _, want := range []string{"const quiet = keepFlash === true;", "main.classList.add('refreshing')", "view.idle = swap", "setTimeout(swap, 8000)", "window.scrollTo(0, y)"} {
		if !strings.Contains(src, want) {
			t.Errorf("the quiet reload lost %q", want)
		}
	}
	if !strings.Contains(style, "main.refreshing { opacity: .5; pointer-events: none; }") {
		t.Error("a dimmed page can still be clicked")
	}

	// 8: Done and one Snooze menu, no select.
	acts := funcBody(t, src, "chatActs")
	if strings.Contains(acts, "select") || !strings.Contains(acts, "aria-expanded") || !strings.Contains(acts, "change('done', { chat: jid, snooze: v }, jid)") {
		t.Errorf("chatActs is not Done and a Snooze menu:\n%s", acts)
	}

	// 9: a row that opens something is reachable with Tab and opens with Enter; focus shows.
	if !strings.Contains(src, "tabindex: r.click ? '0' : false") || !strings.Contains(src, "e.target === e.currentTarget && (e.key === 'Enter'") {
		t.Error("a clickable table row is not reachable with the keyboard")
	}
	if !strings.Contains(src, "'aria-current': on ? 'page' : false") || !strings.Contains(style, ":focus-visible") || !strings.Contains(style, ".skip") {
		t.Error("the tab you are on, the focus ring or the skip link is missing")
	}
	if strings.Contains(doc, `href="#main"`) {
		t.Error("an in-page #main address is taken for a tab by the router")
	}

	// 10: the notice is a toast and an ok one goes by itself; a failure stays.
	if !strings.Contains(style, ".flash { position: fixed;") || !strings.Contains(src, "if (kind === 'ok') flashTimer = setTimeout(() => flash(null), undoChat ? 12000 : 6000);") {
		t.Error("the notice is not a toast that goes by itself")
	}

	// 11: orange is for a warning; an explanation is not one.
	if !strings.Contains(style, ".note.warn {") || strings.Contains(style, ".note { background: var(--warn-bg)") {
		t.Error("a note is orange again")
	}

	// 12: Today says how many, how fresh, and when it is empty.
	today := funcBody(t, src, "todayView")
	for _, want := range []string{"All caught up", "todayhead", "snapshot_age_minutes"} {
		if !strings.Contains(today, want) {
			t.Errorf("Today's header lost %q", want)
		}
	}

	// 14: the footer is one line and a disclosure.
	if !strings.Contains(doc, "<details>") || !strings.Contains(doc, "<summary>Nothing on this page sends a message") {
		t.Error("the footer is not one line")
	}

	// 15: marks are elements built from text, never markup.
	if hl := funcBody(t, src, "highlight"); !strings.Contains(hl, "h('mark', null, part)") || strings.Contains(hl, "innerHTML") {
		t.Errorf("highlight is not text and <mark> elements:\n%s", hl)
	}

	// 16: Open next draft goes the same way as each draft's own button: record, then open.
	if !strings.Contains(src, "button('Open next draft', () => openDraft(nextUrl, draft).then(() => route(true)), 'primary')") {
		t.Error("Open next draft does not use openDraft")
	}

	// 17, 19: Health lists problems first and offers Copy; there is a Promises view.
	health := funcBody(t, src, "health")
	if !strings.Contains(health, "copyButton('Copy', c.hint)") || !strings.Contains(health, "button('Re-check'") || !strings.Contains(health, "order[a.status]") {
		t.Errorf("Health lost its Copy, Re-check or problems-first order:\n%s", health)
	}
	if !strings.Contains(src, "'#/promises'") || !strings.Contains(src, "api('promises')") {
		t.Error("the open-promises tile has nothing behind it")
	}

	// 20: the theme follows the Mac until you pick one, and a pick is one attribute.
	for _, want := range []string{":root[data-theme=dark]", ":root[data-theme=light]", ":root:not([data-theme])", ":root[data-density=compact]", "prefers-color-scheme: dark"} {
		if !strings.Contains(style, want) {
			t.Errorf("app.css lost %q", want)
		}
	}

	// 5: a phone gets two tiles a row, a tab bar that scrolls and tables that stack.
	for _, want := range []string{"@media (max-width: 640px)", "repeat(2, 1fr)", "table.stack td::before { content: attr(data-label)", "overflow-x: auto"} {
		if !strings.Contains(style, want) {
			t.Errorf("app.css lost %q", want)
		}
	}
	if !strings.Contains(src, "h('table', { class: 'stack' },") || !strings.Contains(src, "'data-label'") {
		t.Error("tables do not carry their column names for a phone")
	}

	// 7: join requests are grouped under one header per group, with no Group column.
	req := funcBody(t, src, "requests")
	if !strings.Contains(req, "rows.push({ header: [g,") || strings.Contains(req, "['Group']") {
		t.Errorf("the join requests are not grouped:\n%s", req)
	}
}
