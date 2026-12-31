package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/store"
)

// The words of each kind, written out again here: a change to one of them is a
// change to what the person reads, and has to be made on purpose.
const (
	wantTedPage = "a ted.com page"
	wantTedTalk = "a ted.com talk page"
	wantTedx    = "a TEDx event site"
	wantVideo   = "a video link: check that it is the TEDx talk"
	wantSocial  = "a social profile, not a talk"
	wantOther   = "another website"
	wantUnusual = "an unusual link: do not open it"
)

func TestClassifyLinkLabelsAreExact(t *testing.T) {
	for got, want := range map[string]string{
		labelTedPage: wantTedPage, labelTedTalk: wantTedTalk, labelTedx: wantTedx, labelVideo: wantVideo,
		labelSocial: wantSocial, labelOther: wantOther, labelUnusual: wantUnusual,
	} {
		if got != want {
			t.Errorf("label %q, want %q", got, want)
		}
	}
	for k, want := range map[string]string{linkTed: "ted", linkTedx: "tedx", linkVideo: "video", linkSocial: "social", linkOther: "other", linkUnusual: "unusual"} {
		if k != want {
			t.Errorf("kind %q, want %q", k, want)
		}
	}
	// A label says what the host is. It never says a link can be relied on,
	// and it holds nothing that a page could read as markup.
	for _, l := range []string{wantTedPage, wantTedTalk, wantTedx, wantVideo, wantSocial, wantOther, wantUnusual} {
		low := strings.ToLower(l)
		for _, bad := range []string{"safe", "verif", "trust", "official", "legit", "secure", "genuine", "real", "<", ">", "&", `"`, "'", "http"} {
			if strings.Contains(low, bad) {
				t.Errorf("label %q has %q", l, bad)
			}
		}
	}
}

func TestClassifyLink(t *testing.T) {
	pad := func(n int) string { return strings.Repeat("a", n) }
	cases := []struct {
		raw, kind, label, host string
	}{
		// ted.com: the host and any subdomain; a talk page by its first path segment.
		{"https://ted.com", linkTed, wantTedPage, "ted.com"},
		{"https://www.ted.com/", linkTed, wantTedPage, "ted.com"},
		{"https://www.ted.com/talks/jane_doe_a_talk", linkTed, wantTedTalk, "ted.com"},
		{"https://ted.com/talks", linkTed, wantTedTalk, "ted.com"},
		{"http://ted.com/tedx/events", linkTed, wantTedTalk, "ted.com"},
		{"https://x.ted.com/anything", linkTed, wantTedPage, "x.ted.com"},
		{"https://a.b.ted.com/talks/x", linkTed, wantTedTalk, "a.b.ted.com"},
		{"https://TED.COM/talks/x", linkTed, wantTedTalk, "ted.com"},
		{"HtTpS://WWW.Ted.Com/talks/x", linkTed, wantTedTalk, "ted.com"},
		{"https://ted.com./talks/x", linkTed, wantTedTalk, "ted.com"},
		{"https://www.ted.com.:8443/talks/x", linkTed, wantTedTalk, "ted.com"},
		{"https://ted.com:443/talks/x", linkTed, wantTedTalk, "ted.com"},
		{"https://ted.com:8080", linkTed, wantTedPage, "ted.com"},
		{"https://subdomain.www.ted.com/", linkTed, wantTedPage, "subdomain.www.ted.com"},
		{"https://www.www.ted.com/", linkTed, wantTedPage, "www.ted.com"},
		{"https://1.2.3.4.ted.com/", linkTed, wantTedPage, "1.2.3.4.ted.com"},
		{"https://ted.com/Talks/x", linkTed, wantTedPage, "ted.com"},
		{"https://ted.com/talksfoo", linkTed, wantTedPage, "ted.com"},
		{"https://ted.com/tedxfoo/x", linkTed, wantTedPage, "ted.com"},
		{"https://ted.com/about/talks/x", linkTed, wantTedPage, "ted.com"},
		{"https://ted.com//talks/x", linkTed, wantTedPage, "ted.com"},
		{"https://ted.com/talks%2Fx", linkTed, wantTedPage, "ted.com"},
		{"https://ted.com/%74alks/x", linkTed, wantTedPage, "ted.com"},
		{"https://ted.com?talks/x", linkTed, wantTedPage, "ted.com"},
		{"https://ted.com#/talks/x", linkTed, wantTedPage, "ted.com"},
		{"https://ted.com/talks?x=1#y", linkTed, wantTedTalk, "ted.com"},
		// A link written without its scheme, as the messages have them.
		{"www.ted.com/talks/x", linkTed, wantTedTalk, "ted.com"},
		{"WWW.TED.COM/talks/x", linkTed, wantTedTalk, "ted.com"},
		{"www.ted.com:80/talks/x", linkTed, wantTedTalk, "ted.com"},
		{"www.youtube.com/watch?v=1", linkVideo, wantVideo, "youtube.com"},
		{"www.example.org", linkOther, wantOther, "example.org"},
		{"www.ted.com@evil.example/talks/x", linkUnusual, wantUnusual, ""},

		// A TEDx event site: the first label starts with tedx, on a name and its suffix.
		{"https://tedxcluj.com", linkTedx, wantTedx, "tedxcluj.com"},
		{"https://www.tedxbucharest.ro/speakers", linkTedx, wantTedx, "tedxbucharest.ro"},
		{"https://TEDxCluj.COM/", linkTedx, wantTedx, "tedxcluj.com"},
		{"https://tedxsydney.com.au/", linkTedx, wantTedx, "tedxsydney.com.au"},
		{"https://tedxfoo.co.uk/", linkTedx, wantTedx, "tedxfoo.co.uk"},
		{"https://tedx.org/", linkTedx, wantTedx, "tedx.org"},
		{"https://tedxfoo.org.au/", linkTedx, wantTedx, "tedxfoo.org.au"},
		{"https://tedxfoo.net.au/", linkTedx, wantTedx, "tedxfoo.net.au"},
		{"https://tedxfoo.ac.uk/", linkTedx, wantTedx, "tedxfoo.ac.uk"},
		{"https://tedxfoo.edu.au/", linkTedx, wantTedx, "tedxfoo.edu.au"},
		{"https://tedxfoo.gov.au/", linkTedx, wantTedx, "tedxfoo.gov.au"},
		{"https://tedxfoo.shop.au/", linkOther, wantOther, "tedxfoo.shop.au"},
		{"https://tedxcluj.com.evil.example/", linkOther, wantOther, "tedxcluj.com.evil.example"},
		{"https://tedxcluj.evil.example/", linkOther, wantOther, "tedxcluj.evil.example"},
		{"https://events.tedxcluj.com/", linkOther, wantOther, "events.tedxcluj.com"},
		{"https://my-tedxcluj.com/", linkOther, wantOther, "my-tedxcluj.com"},
		{"https://xtedx.com/", linkOther, wantOther, "xtedx.com"},
		{"https://tedcluj.com/", linkOther, wantOther, "tedcluj.com"},

		// Video sites.
		{"https://youtube.com/watch?v=x", linkVideo, wantVideo, "youtube.com"},
		{"https://www.youtube.com/watch?v=x", linkVideo, wantVideo, "youtube.com"},
		{"https://m.youtube.com/watch?v=x", linkVideo, wantVideo, "m.youtube.com"},
		{"https://music.youtube.com/", linkVideo, wantVideo, "music.youtube.com"},
		{"https://youtu.be/abc", linkVideo, wantVideo, "youtu.be"},
		{"https://vimeo.com/123", linkVideo, wantVideo, "vimeo.com"},
		{"https://player.vimeo.com/video/1", linkVideo, wantVideo, "player.vimeo.com"},
		{"https://youtube.com.evil.example/", linkOther, wantOther, "youtube.com.evil.example"},
		{"https://notyoutube.com/", linkOther, wantOther, "notyoutube.com"},
		{"https://myoutu.be/", linkOther, wantOther, "myoutu.be"},
		{"https://vimeo.co/", linkOther, wantOther, "vimeo.co"},

		// Social sites.
		{"https://www.linkedin.com/in/someone", linkSocial, wantSocial, "linkedin.com"},
		{"https://instagram.com/someone", linkSocial, wantSocial, "instagram.com"},
		{"https://facebook.com/someone", linkSocial, wantSocial, "facebook.com"},
		{"https://x.com/someone", linkSocial, wantSocial, "x.com"},
		{"https://twitter.com/someone", linkSocial, wantSocial, "twitter.com"},
		{"https://mobile.twitter.com/someone", linkSocial, wantSocial, "mobile.twitter.com"},
		{"https://tiktok.com/@someone", linkSocial, wantSocial, "tiktok.com"},
		{"https://m.facebook.com/someone", linkSocial, wantSocial, "m.facebook.com"},
		{"https://box.com/s/1", linkOther, wantOther, "box.com"},
		{"https://max.com/", linkOther, wantOther, "max.com"},
		{"https://notx.com/", linkOther, wantOther, "notx.com"},
		{"https://x.com.evil.example/", linkOther, wantOther, "x.com.evil.example"},
		{"https://linkedin.com.evil.example/in/x", linkOther, wantOther, "linkedin.com.evil.example"},

		// Any other web host.
		{"https://example.org/radu", linkOther, wantOther, "example.org"},
		{"http://example.com", linkOther, wantOther, "example.com"},
		{"https://sub.example.co.uk/a?b#c", linkOther, wantOther, "sub.example.co.uk"},
		{"https://www.com/", linkOther, wantOther, "www.com"},
		{"https://my-site.example.com/", linkOther, wantOther, "my-site.example.com"},
		{"https://ted.com.evil.example/talks/x", linkOther, wantOther, "ted.com.evil.example"},
		{"https://www.ted.com.evil.example/talks/x", linkOther, wantOther, "ted.com.evil.example"},
		{"https://notted.com/talks/x", linkOther, wantOther, "notted.com"},
		{"https://xted.com/", linkOther, wantOther, "xted.com"},
		{"https://ted.community/", linkOther, wantOther, "ted.community"},
		{"https://ted-com.example/", linkOther, wantOther, "ted-com.example"},
		{"https://evil.example/ted.com", linkOther, wantOther, "evil.example"},
		{"https://evil.example/?u=https://ted.com/talks/x", linkOther, wantOther, "evil.example"},
		{"https://evil.example#@ted.com", linkOther, wantOther, "evil.example"},
		{"https://evil.example?@ted.com", linkOther, wantOther, "evil.example"},
		{"https://" + pad(63) + ".com/", linkOther, wantOther, pad(63) + ".com"},

		// A link with a user name in it names a different host than it begins with.
		{"https://ted.com@evil.example/", linkUnusual, wantUnusual, ""},
		{"https://ted.com:443@evil.example/talks/x", linkUnusual, wantUnusual, ""},
		{"https://user:secret@ted.com/talks/x", linkUnusual, wantUnusual, ""},
		{"https://@ted.com/", linkUnusual, wantUnusual, ""},
		// A backslash is a slash to a browser: net/url and the browser would read two hosts.
		{`https://ted.com\@evil.example/`, linkUnusual, wantUnusual, ""},
		{`https://evil.example\@ted.com/`, linkUnusual, wantUnusual, ""},
		{`https://ted.com/talks\x`, linkUnusual, wantUnusual, ""},

		// Not http or https.
		{"ftp://ted.com/talks/x", linkUnusual, wantUnusual, ""},
		{"javascript:alert(1)", linkUnusual, wantUnusual, ""},
		{"JAVASCRIPT:alert(1)//https://ted.com", linkUnusual, wantUnusual, ""},
		{"data:text/html,x", linkUnusual, wantUnusual, ""},
		{"mailto:someone@ted.com", linkUnusual, wantUnusual, ""},
		{"file:///etc/passwd", linkUnusual, wantUnusual, ""},
		{"whatsapp://send?phone=1", linkUnusual, wantUnusual, ""},
		{"//ted.com/talks/x", linkUnusual, wantUnusual, ""},
		{"ted.com/talks/x", linkUnusual, wantUnusual, ""},
		{"ted.com", linkUnusual, wantUnusual, ""},
		{"ted", linkUnusual, wantUnusual, ""},
		{"hello", linkUnusual, wantUnusual, ""},
		{"https:ted.com", linkUnusual, wantUnusual, ""},
		{"https:/ted.com", linkUnusual, wantUnusual, ""},
		{"https:///ted.com", linkUnusual, wantUnusual, ""},
		{"https://", linkUnusual, wantUnusual, ""},
		{"http://:80/", linkUnusual, wantUnusual, ""},
		{"https://ted.com:abc/", linkUnusual, wantUnusual, ""},
		{"", linkUnusual, wantUnusual, ""},
		{" ", linkUnusual, wantUnusual, ""},

		// Spaces and control characters: a browser drops some of them and reads another host.
		{" https://ted.com/talks/x", linkUnusual, wantUnusual, ""},
		{"https://ted.com/talks/x ", linkUnusual, wantUnusual, ""},
		{"https://ted.com/talks x", linkUnusual, wantUnusual, ""},
		{"https://te\td.com/", linkUnusual, wantUnusual, ""},
		{"https://ted.com/\n", linkUnusual, wantUnusual, ""},
		{"https://ted.com/\x00", linkUnusual, wantUnusual, ""},
		{"https://ted.com/\x7f", linkUnusual, wantUnusual, ""},
		{"https://ted%2ecom/", linkUnusual, wantUnusual, ""},
		{"https://ted.com%2f@evil.example/", linkUnusual, wantUnusual, ""},

		// An IP number, in any notation, or a name with no dot.
		{"http://127.0.0.1/", linkUnusual, wantUnusual, ""},
		{"https://1.2.3.4:8080/x", linkUnusual, wantUnusual, ""},
		{"http://[::1]/", linkUnusual, wantUnusual, ""},
		{"http://[2001:db8::1]:8080/", linkUnusual, wantUnusual, ""},
		{"http://[::ffff:127.0.0.1]/", linkUnusual, wantUnusual, ""},
		{"http://2130706433/", linkUnusual, wantUnusual, ""},
		{"http://0x7f000001/", linkUnusual, wantUnusual, ""},
		{"http://0x7f.0.0.1/", linkUnusual, wantUnusual, ""},
		{"http://127.1/", linkUnusual, wantUnusual, ""},
		{"http://127.0.0.0x1/", linkUnusual, wantUnusual, ""},
		{"http://localhost/", linkUnusual, wantUnusual, ""},
		{"http://localhost:8080/ted.com", linkUnusual, wantUnusual, ""},
		{"https://intranet/talks", linkUnusual, wantUnusual, ""},
		{"https://www/", linkUnusual, wantUnusual, ""},
		{"https://www./", linkUnusual, wantUnusual, ""},

		// Punycode and non-ASCII names.
		{"https://xn--ted-9ra.com/", linkUnusual, wantUnusual, ""},
		{"https://www.xn--80ak6aa92e.com/", linkUnusual, wantUnusual, ""},
		{"https://sub.xn--ted.com/", linkUnusual, wantUnusual, ""},
		{"https://ted.xn--com/", linkUnusual, wantUnusual, ""},
		{"https://t\u00ebd.com/", linkUnusual, wantUnusual, ""},
		{"https://ted.com\u202e/", linkUnusual, wantUnusual, ""},
		{"https://ted\u3002com/", linkUnusual, wantUnusual, ""},
		{"https://\uff54\uff45\uff44.com/", linkUnusual, wantUnusual, ""},
		{"https://tikto\u212a.com/", linkUnusual, wantUnusual, ""}, // the Kelvin sign lower-cases to k

		// A name that is not a name.
		{"https://ted..com/", linkUnusual, wantUnusual, ""},
		{"https://.ted.com/", linkUnusual, wantUnusual, ""},
		{"https://ted.com../", linkUnusual, wantUnusual, ""},
		{"https://-ted.com/", linkUnusual, wantUnusual, ""},
		{"https://ted-.com/", linkUnusual, wantUnusual, ""},
		{"https://my_site.example.com/", linkUnusual, wantUnusual, ""},
		{"https://ted.c/", linkUnusual, wantUnusual, ""},
		{"https://ted.c0m/", linkUnusual, wantUnusual, ""},
		{"https://ted.123/", linkUnusual, wantUnusual, ""},
		{"https://" + pad(64) + ".com/", linkUnusual, wantUnusual, ""},
		{"https://" + strings.Repeat("a.", 200) + "com/", linkUnusual, wantUnusual, ""},
		// A host of 253 characters is a name; one of 254 is not.
		{"https://" + pad(63) + "." + pad(63) + "." + pad(63) + "." + pad(61) + "/", linkOther, wantOther, pad(63) + "." + pad(63) + "." + pad(63) + "." + pad(61)},
		{"https://" + pad(63) + "." + pad(63) + "." + pad(63) + "." + pad(62) + "/", linkUnusual, wantUnusual, ""},

		// Length: 2000 characters are looked at, one more is not.
		{"https://ted.com/" + pad(2000-len("https://ted.com/")), linkTed, wantTedPage, "ted.com"},
		{"https://ted.com/" + pad(2001-len("https://ted.com/")), linkUnusual, wantUnusual, ""},
		{"https://ted.com/" + pad(100000), linkUnusual, wantUnusual, ""},
		{strings.Repeat("h", 5000), linkUnusual, wantUnusual, ""},
	}
	for _, c := range cases {
		got := classifyLink(c.raw)
		name := c.raw
		if len(name) > 60 {
			name = name[:60] + "..." + strconv.Itoa(len(c.raw))
		}
		if got.Kind != c.kind || got.Label != c.label || got.Host != c.host {
			t.Errorf("classifyLink(%q) = %+v, want kind %q label %q host %q", name, got, c.kind, c.label, c.host)
		}
		if again := classifyLink(c.raw); again != got {
			t.Errorf("classifyLink(%q) is not the same twice: %+v and %+v", name, got, again)
		}
	}
}

// The shape of what the page and the CLI read.
func TestClassifyLinkJSON(t *testing.T) {
	b, err := json.Marshal(classifyLink("https://www.ted.com/talks/x"))
	if err != nil || string(b) != `{"host":"ted.com","kind":"ted","label":"a ted.com talk page"}` {
		t.Errorf("%s %v", b, err)
	}
	b, _ = json.Marshal(classifyLink("javascript:alert(1)"))
	if string(b) != `{"host":"","kind":"unusual","label":"an unusual link: do not open it"}` {
		t.Errorf("%s", b)
	}
	if classifyLinks(nil) != nil || classifyLinks([]string{}) != nil {
		t.Error("no links must be no kinds, so that link_kinds is left out")
	}
	ks := classifyLinks([]string{"https://ted.com/talks/x", "http://127.0.0.1/", "https://example.org"})
	if len(ks) != 3 || ks[0].Label != wantTedTalk || ks[1].Label != wantUnusual || ks[2].Label != wantOther {
		t.Errorf("classifyLinks keeps the order: %+v", ks)
	}
}

// What the person reads about a link never repeats the link: nothing a
// stranger wrote is carried into the label, and the host is only ever a clean,
// lower-case name.
func TestClassifyLinkSaysNothingFromTheText(t *testing.T) {
	for _, raw := range []string{
		"javascript:alert(document.cookie)", "https://evil.example/<script>x</script>", `https://evil.example/"onmouseover="x`,
		"https://ted.com@evil.example/", "data:text/html,<b>hi</b>", "https://EVIL.example/Path?Q=1",
	} {
		k := classifyLink(raw)
		for _, part := range []string{"script", "alert", "cookie", "onmouseover", "<", "evil.example/", "Path", "Q=1", "data:"} {
			if strings.Contains(k.Label, part) || strings.Contains(k.Host, part) {
				t.Errorf("classifyLink(%q) = %+v repeats %q", raw, k, part)
			}
		}
		if k.Host != strings.ToLower(k.Host) || strings.ContainsAny(k.Host, "/:@?# ") {
			t.Errorf("host %q of %q is not a clean name", k.Host, raw)
		}
		if k.Kind == linkUnusual && k.Host != "" {
			t.Errorf("an unusual link claims a host: %+v", k)
		}
	}
}

func TestLinkSummary(t *testing.T) {
	kinds := func(links ...string) []linkKind { return classifyLinks(links) }
	for _, c := range []struct {
		in   []linkKind
		want string
	}{
		{nil, ""},
		{kinds("https://example.org/radu"), "1 link, 1 looks like another website"},
		{kinds("https://ted.com/talks/x"), "1 link, 1 looks like a ted.com talk page"},
		{kinds("https://ted.com/about"), "1 link, 1 looks like a ted.com page"},
		{kinds("https://tedxcluj.com"), "1 link, 1 looks like a TEDx event site"},
		{kinds("https://youtu.be/x"), "1 link, 1 looks like a video link"},
		{kinds("https://x.com/x"), "1 link, 1 looks like a social profile"},
		{kinds("http://127.0.0.1/"), "1 link, 1 looks like an unusual link"},
		{kinds("http://127.0.0.1/", "https://youtu.be/x", "https://vimeo.com/1", "https://ted.com/talks/x"),
			"4 links, 1 looks like a ted.com talk page, 2 look like a video link, 1 looks like an unusual link"},
		{kinds("http://127.0.0.1/", "https://example.org/", "https://x.com/a", "https://youtu.be/x", "https://tedxcluj.com", "https://ted.com/", "https://ted.com/talks/x"),
			"7 links, 1 looks like a ted.com talk page, 1 looks like a ted.com page, 1 looks like a TEDx event site, 1 looks like a video link, 1 looks like a social profile, 1 looks like another website, 1 looks like an unusual link"},
		{kinds("https://example.org/a", "https://example.org/b", "https://x.com/a", "https://tedxcluj.com", "https://ted.com/"),
			"5 links, 1 looks like a ted.com page, 1 looks like a TEDx event site, 1 looks like a social profile, 2 look like another website"},
	} {
		if got := linkSummary(c.in); got != c.want {
			t.Errorf("linkSummary(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// classifyLink and what shows its answer never reach the network: they do not
// fetch, resolve, dial or run anything. The file imports three packages that
// have no network in them, and the two files that call it import none either.
func TestLinkKindNeverTouchesTheNetwork(t *testing.T) {
	imports := func(file string) (map[string]bool, *ast.File) {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, im := range f.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			out[p] = true
		}
		return out, f
	}
	got, f := imports("linkkind.go")
	for p := range got {
		if p != "net/url" && p != "strconv" && p != "strings" {
			t.Errorf("linkkind.go imports %q", p)
		}
	}
	if !got["net/url"] || !got["strings"] {
		t.Errorf("linkkind.go imports %v: the test no longer looks at what it should", got)
	}
	// Every package name it calls into is one of those, and net/url is used
	// for its parser only.
	used := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Obj == nil {
				used[id.Name] = true
				if id.Name == "url" && sel.Sel.Name != "Parse" {
					t.Errorf("linkkind.go uses url.%s", sel.Sel.Name)
				}
			}
		}
		return true
	})
	for name := range used {
		if name != "url" && name != "strconv" && name != "strings" {
			t.Errorf("linkkind.go uses package %q", name)
		}
	}
	if !used["url"] {
		t.Error("linkkind.go does not use net/url: the test no longer looks at what it should")
	}
	// Those that call it: no network, no commands.
	for _, file := range []string{"today.go", "requests.go", "draftloop.go"} {
		ims, _ := imports(file)
		for _, bad := range []string{"net", "net/http", "net/netip", "os/exec", "crypto/tls", "syscall"} {
			if ims[bad] {
				t.Errorf("%s imports %s", file, bad)
			}
		}
	}
	src, err := os.ReadFile("linkkind.go")
	if err != nil {
		t.Fatal(err)
	}
	// Code, not comments: a comment may say what the file does not do.
	var code strings.Builder
	for _, line := range strings.Split(string(src), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "//") {
			code.WriteString(line + "\n")
		}
	}
	for _, bad := range []string{"http.", "net.", "exec.", "Lookup", "Dial", "Resolve", "Get(", "os.", "Command"} {
		if strings.Contains(code.String(), bad) {
			t.Errorf("linkkind.go has %q", bad)
		}
	}
}

// The page shows a link as text and its kind as a tag: no anchor is made from
// anything a stranger wrote, and nothing is fetched for it.
func TestLinkTagsAreTextNotLinks(t *testing.T) {
	js, err := adminPage.ReadFile("adminpage/app.js")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(js), "\n")
	kindLines, defs := 0, 0
	for i, l := range lines {
		if !strings.Contains(l, "link_kinds") && !strings.Contains(l, "linkTag") && !strings.Contains(l, ".links") {
			continue
		}
		for _, bad := range []string{"h('a'", `h("a"`, "createElement", "href", "location", "window.open", "innerHTML", "fetch(", "api(", "Image(", "XMLHttpRequest", "sendBeacon", "src:", "target:", "setAttribute"} {
			if strings.Contains(l, bad) {
				t.Errorf("app.js line %d shows a link and has %q:\n%s", i+1, bad, l)
			}
		}
		if strings.Contains(l, "link_kinds") {
			kindLines++
			// The link itself goes in through linkText, which makes text alone.
			if !strings.Contains(l, "linkText(l)") {
				t.Errorf("app.js line %d: the link is not a plain text child:\n%s", i+1, l)
			}
			if !strings.Contains(l, "linkTag(") {
				t.Errorf("app.js line %d reads link_kinds without linkTag:\n%s", i+1, l)
			}
		}
		if strings.HasPrefix(l, "const linkTag") {
			defs++
			if !strings.Contains(l, "tag(k.label") || strings.Contains(l, "k.host") {
				t.Errorf("linkTag is not a tag with the label:\n%s", l)
			}
		}
	}
	// linkText is a code element of three pieces of the link, the website's name
	// in bold, and nothing that could open or fetch it.
	body := funcBody(t, string(js), "linkText")
	for _, bad := range []string{"h('a'", "createElement", "href", "location", "window.open", "innerHTML", "fetch(", "api(", "src:", "setAttribute"} {
		if strings.Contains(body, bad) {
			t.Errorf("linkText has %q", bad)
		}
	}
	if !strings.Contains(body, "return h('code', { class: 'url' }, m[1] + m[2].slice(0, at), h('b', null, m[2].slice(at)), m[3]);") {
		t.Errorf("linkText no longer puts the whole link in as text:\n%s", body)
	}
	if kindLines != 2 {
		t.Errorf("link_kinds is read in %d places, want the two that show links", kindLines)
	}
	if defs != 1 {
		t.Errorf("linkTag is defined %d times", defs)
	}
}

// requestsLinks adds a second answer with three links to the requests
// fixture, and opens the snapshot again to see it.
func requestsLinks(t *testing.T, s *store.Store) *store.Store {
	t.Helper()
	dir := os.Getenv("WA_SNAPSHOT_DIR")
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "ChatStorage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	when := strconv.FormatInt(time.Now().Add(-84*time.Hour).Unix()-978307200, 10)
	_, err = db.Exec(`INSERT INTO ZWAMESSAGE VALUES (40, 4, 0, ` + when + `, '40731000002@s.whatsapp.net',
		'my talk: https://www.ted.com/talks/radu_talk, then http://127.0.0.1:8080/x and www.youtube.com/watch?v=1.', 0, NULL, NULL)`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s2.Close() })
	return s2
}

var raduLinks = []string{"https://example.org/radu", "https://www.ted.com/talks/radu_talk", "http://127.0.0.1:8080/x", "www.youtube.com/watch?v=1"}

func TestRequestsCarryLinkKinds(t *testing.T) {
	s := requestsStore(t)
	requestsState(t)
	s = requestsLinks(t, s)
	got := requestList(t, s, opts{})
	seen := 0
	for _, r := range got.Requests {
		if len(r.LinkKinds) != len(r.Links) {
			t.Errorf("%s: %d kinds for %d links", r.Name, len(r.LinkKinds), len(r.Links))
		}
		for i, l := range r.Links {
			if r.LinkKinds[i] != classifyLink(l) {
				t.Errorf("%s: link %d is %+v, want %+v", r.Name, i, r.LinkKinds[i], classifyLink(l))
			}
		}
		if r.Name == "Radu Req" {
			seen++
			if strings.Join(r.Links, " ") != strings.Join(raduLinks, " ") {
				t.Fatalf("Radu's links %v", r.Links)
			}
			want := []string{linkOther, linkTed, linkUnusual, linkVideo}
			for i, k := range r.LinkKinds {
				if k.Kind != want[i] {
					t.Errorf("link %d is %q, want %q", i, k.Kind, want[i])
				}
			}
			if r.LinkKinds[1].Label != wantTedTalk || r.LinkKinds[2].Label != wantUnusual {
				t.Errorf("labels %+v", r.LinkKinds)
			}
		}
	}
	if seen != 1 {
		t.Fatalf("Radu is in %d rows", seen)
	}
	// In the JSON: next to links, and left out for a person with no link.
	o := opts{json: true}
	out, err := requestsRun(t, s, o)
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Requests []map[string]any `json:"requests"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	withKinds, without := 0, 0
	for _, r := range raw.Requests {
		_, hasLinks := r["links"]
		_, hasKinds := r["link_kinds"]
		switch {
		case hasLinks && hasKinds:
			withKinds++
			if len(r["links"].([]any)) != len(r["link_kinds"].([]any)) {
				t.Errorf("links and link_kinds differ in length: %v", r)
			}
		case !hasLinks && !hasKinds:
			without++
		default:
			t.Errorf("links %v and link_kinds %v do not go together", hasLinks, hasKinds)
		}
	}
	if withKinds != 1 || without != len(raw.Requests)-1 {
		t.Errorf("%d rows with kinds, %d without", withKinds, without)
	}
	// The text output says what the links look like, next to their count.
	text, err := requestsRun(t, s, opts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"answered, 4 links, 1 looks like a ted.com talk page, 1 looks like a video link, 1 looks like another website, 1 looks like an unusual link"} {
		if !strings.Contains(text, want) {
			t.Errorf("wa requests does not say %q:\n%s", want, text)
		}
	}
	if strings.Contains(strings.ToLower(text), "safe") || strings.Contains(strings.ToLower(text), "verified") {
		t.Errorf("wa requests vouches for a link:\n%s", text)
	}
}

func TestTodayCarriesLinkKinds(t *testing.T) {
	s, dir := todayFix(t)
	s = requestsLinks(t, s)
	page, _, err := gatherToday(context.Background(), s, dir, time.Now(), 0)
	if err != nil {
		t.Fatal(err)
	}
	withLinks := 0
	for _, r := range page.Rows {
		if len(r.LinkKinds) != len(r.Links) {
			t.Errorf("%s: %d kinds for %d links", r.JID, len(r.LinkKinds), len(r.Links))
		}
		for i, l := range r.Links {
			if r.LinkKinds[i] != classifyLink(l) {
				t.Errorf("%s: link %d is %+v", r.JID, i, r.LinkKinds[i])
			}
		}
		if len(r.Links) > 0 {
			withLinks++
		}
	}
	radu, ok := rowFor(page, jidRadu)
	if !ok || strings.Join(radu.Links, " ") != strings.Join(raduLinks, " ") || len(radu.LinkKinds) != 4 || radu.LinkKinds[1].Label != wantTedTalk {
		t.Fatalf("Radu's row: %+v", radu)
	}
	if withLinks != 1 {
		t.Errorf("%d rows have links", withLinks)
	}
	// Merged from two sources (a join request and a draft), the kinds still go with the links.
	b, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	for _, r := range raw.Rows {
		_, hasLinks := r["links"]
		_, hasKinds := r["link_kinds"]
		if hasLinks != hasKinds {
			t.Errorf("links %v and link_kinds %v do not go together", hasLinks, hasKinds)
		}
	}
}
