package main

import (
	"regexp"
	"strings"
	"testing"
)

// Ten things a reader of the page runs into: a narrow screen, an old copy,
// showing it to someone, and words that say a thing once. Like the other page
// tests these pin the shape of the source; how it looks was checked in a
// browser on invented data.
func TestAdminPageSpeaksPlainly(t *testing.T) {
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

	// 1: a narrow screen shows the list or the chat, with a way back, and says nothing about keys on touch.
	has("Today", today, "split.classList.add('open')", "split.classList.remove('open')", "'← All chats'", "show(i, same && keep.open)", "class: 'keysonly'")
	has("chats()", funcBody(t, src, "chats"), "href: '#/chats' }, face('← All chats'))", "'split' + (jid ? ' open' : '')")
	has("app.css", css, ".split.open > :first-child, .split:not(.open) > :last-child, .picker.open { display: none; }")
	coarse := css[strings.Index(css, "@media (pointer: coarse)"):]
	has("the touch rules", coarse[:strings.Index(coarse, "\n}\n")], ".keysonly { display: none !important; }")

	// 2: the tab you are on is in view, and a count arriving does not move the tabs.
	has("renderNav()", funcBody(t, src, "renderNav"), "nav.scrollLeft = x;", "if (on && navName !== navShown) {")

	// 3: an old copy is said in one sentence, without the command's own words (they hold paths).
	has("sayOld()", funcBody(t, src, "sayOld"), "These are your chats as of ", "copyFailure(s.last_error.error)")
	why := funcBody(t, src, "copyFailure")
	has("copyFailure()", why, "no ChatStorage", "Full Disk Access", "return 'The last copy did not work.';")
	if strings.Contains(why, "+ error") || strings.Contains(why, "${") {
		t.Errorf("copyFailure() repeats the command's words:\n%s", why)
	}
	has("Today", today, "'Nothing needed you in this copy'")
	has("index.html", readPage(t, "index.html"), `<div id="stale" class="stale" role="status" hidden></div>`)

	// 4: hiding names is a button in the header, not a state in the footer.
	has("snap()", funcBody(t, src, "snap"), "...(privateView ? [] : [h('a', { class: 'btn quiet', href: '/private/on'", "'Hide names'")
	if strings.Contains(funcBody(t, src, "renderPrefs"), "/private/on") || strings.Contains(src, "Private view: off") {
		t.Error("the private view is a footer toggle again")
	}

	// 5: one prominent button, in the same order on every chat.
	has("Today", today, "chatLink(r.phone, 'btn')")
	i, j, k := strings.Index(today, ": plain,"), strings.Index(today, "chatActs(r.jid),"), strings.Index(today, "copyButton('Copy name'")
	if i < 0 || j < i || k < j {
		t.Error("Today's buttons are not: open, then Done and Snooze, then the rest")
	}
	has("app.css", css, "a.btn.quiet, td a.btn {", ".acts .acts { margin-bottom: 0; }", "button.quiet { color: var(--muted); }")

	// 6: everyday words for time.
	has("app.js", src, "if (hr < 23.5)", "const daysSince = (n) => (n === 0 ? 'today' : dayCount(n));", "shortDay(days[0].day)", "shortDay(r.since)")

	// A list inside a list (a name and its tag) stays elements; replaceChildren takes no lists at all.
	has("h()", funcBody(t, src, "h"), "for (const k of kids.flat(Infinity))")
	has("sayOld()", funcBody(t, src, "sayOld"), "...(s.last_error ? [")

	// 7: a table says a thing once.
	if strings.Contains(src, "['Kind']") {
		t.Error("a Kind column says \"person\" on every row again")
	}
	has("app.js", src, "const named = ", "(d.status === 'draft' ? ' waits' : ' ' + d.status)", "const MEDIA = { 1: 'photo',", "...(again ? [['Asked', 'num']] : [])")

	// 8: the overview starts with a sentence, and the totals are not cards.
	ov := funcBody(t, src, "overview")
	has("overview()", ov, "return [state, tiles,", "' chats on this Mac.'")
	if strings.Contains(ov, "tile('messages'") || strings.Contains(ov, "tile('chats'") {
		t.Error("the totals are cards again")
	}

	// 9: explanations wait behind one line, and a long link wraps.
	if n := strings.Count(src, "h('details', { class: 'howto' }"); n != 2 {
		t.Errorf("%d explanations are folded, want 2", n)
	}
	has("app.css", css, ".clip { max-width: 380px; overflow-wrap: anywhere; }", ".draftbox code { overflow-wrap: anywhere; }", "table.stack td > * { min-width: 0; }")

	// 10: an empty list says what is empty.
	for _, want := range []string{"Nobody is waiting for your reply.", "Nothing unread.", "Nobody is waiting to be let in.", "No drafts waiting.", "No open promises.", "No chat matches.", "No message matches."} {
		if !regexp.MustCompile(`, '` + regexp.QuoteMeta(want) + `'\)`).MatchString(src) {
			t.Errorf("no list says %q when it is empty", want)
		}
	}
}
