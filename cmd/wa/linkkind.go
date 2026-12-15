package main

// What a link is, by its host alone. People who ask to join a TEDx group are
// asked for a link to their own TEDx talk, and what they send is text from
// strangers. classifyLink looks at the host of one link and says what kind of
// place it is, so the page and `wa requests` can tag it; it never fetches,
// resolves or opens anything (this file imports net/url, strconv and strings
// and nothing else, and a test keeps it so). The tag says what the host is, not
// whether the person or the page behind it can be relied on: a TEDx event
// site is the place a talk link usually points to, and it still has to be read.

import (
	"net/url"
	"strconv"
	"strings"
)

// linkKind is the answer for one link. Host is the lower-case host without
// a leading www., and empty for an unusual link: nothing is claimed about it.
type linkKind struct {
	Host  string `json:"host"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// The kinds of a link.
const (
	linkTed     = "ted"     // a ted.com page
	linkTedx    = "tedx"    // a host whose first label starts with tedx
	linkVideo   = "video"   // a video site
	linkSocial  = "social"  // a social profile site
	linkOther   = "other"   // any other valid web host
	linkUnusual = "unusual" // not a plain http(s) link to a named host
)

// The words of each kind, exactly: a label says what the host is and never
// that the link can be relied on.
const (
	labelTedPage = "a ted.com page"
	labelTedTalk = "a ted.com talk page"
	labelTedx    = "a TEDx event site"
	labelVideo   = "a video link: check that it is the TEDx talk"
	labelSocial  = "a social profile, not a talk"
	labelOther   = "another website"
	labelUnusual = "an unusual link: do not open it"
)

// linkMaxLen is the longest link that is looked at; a longer one is unusual.
const linkMaxLen = 2000

var (
	videoHosts  = []string{"youtube.com", "youtu.be", "vimeo.com"}
	socialHosts = []string{"linkedin.com", "instagram.com", "facebook.com", "x.com", "twitter.com", "tiktok.com"}
)

// classifyLink says what kind of place a link points to, from its host only.
// Only http and https links to a named host are classified; a link with a
// user name in it (https://ted.com@elsewhere.example), a backslash, a space or
// a control character, a host that is an IP number or has non-ASCII letters or
// punycode, or any other scheme is unusual.
func classifyLink(raw string) linkKind {
	unusual := linkKind{Kind: linkUnusual, Label: labelUnusual}
	// A backslash is a slash to a browser and not to net/url: the two would
	// read different hosts out of the same text. A space is no part of a host.
	// (url.Parse itself refuses a control character, a tab and a line break
	// included, which a browser would drop.)
	if len(raw) > linkMaxLen || strings.ContainsAny(raw, " \\") {
		return unusual
	}
	s := raw
	// A link written without its scheme: the pattern that finds links in
	// messages also takes www.name.
	if len(s) >= 4 && strings.EqualFold(s[:4], "www.") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Opaque != "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return unusual
	}
	host, ok := cleanHost(u.Hostname())
	if !ok {
		return unusual
	}
	switch {
	case hostIs(host, "ted.com"):
		label := labelTedPage
		if first, _, _ := strings.Cut(strings.TrimPrefix(u.EscapedPath(), "/"), "/"); first == "talks" || first == "tedx" {
			label = labelTedTalk
		}
		return linkKind{Host: host, Kind: linkTed, Label: label}
	case isTedxSite(host):
		return linkKind{Host: host, Kind: linkTedx, Label: labelTedx}
	case hostIsAny(host, videoHosts):
		return linkKind{Host: host, Kind: linkVideo, Label: labelVideo}
	case hostIsAny(host, socialHosts):
		return linkKind{Host: host, Kind: linkSocial, Label: labelSocial}
	}
	return linkKind{Host: host, Kind: linkOther, Label: labelOther}
}

// isTedxSite is whether the first label of the host starts with tedx, and the
// host is a name and its suffix (tedxcluj.com, tedxsydney.com.au): a longer
// name such as tedxcluj.com.elsewhere.example is somebody else's host.
func isTedxSite(host string) bool {
	if !strings.HasPrefix(host, "tedx") {
		return false
	}
	labels := strings.Split(host, ".")
	switch len(labels) {
	case 2:
		return true
	case 3:
		switch labels[1] {
		case "co", "com", "org", "net", "ac", "edu", "gov":
			return true
		}
	}
	return false
}

// classifyLinks is classifyLink for each link, in the same order; nothing for
// no links.
func classifyLinks(links []string) []linkKind {
	if len(links) == 0 {
		return nil
	}
	out := make([]linkKind, len(links))
	for i, l := range links {
		out[i] = classifyLink(l)
	}
	return out
}

// hostIs is whether host is domain or a subdomain of it, on a dot: x.ted.com
// is, notted.com and ted.com.evil.example are not.
func hostIs(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func hostIsAny(host string, domains []string) bool {
	for _, d := range domains {
		if hostIs(host, d) {
			return true
		}
	}
	return false
}

// cleanHost is a host name in the form that is compared: lower case, one
// trailing dot and one leading www. removed. It refuses anything that is not
// a plain ASCII name of at least two labels whose last one is letters (so an
// IP number in any notation, localhost and a name with punycode are refused).
func cleanHost(h string) (string, bool) {
	for i := 0; i < len(h); i++ {
		if h[i] >= 0x80 { // before lower-casing: the Kelvin sign lower-cases to k
			return "", false
		}
	}
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if h == "" || len(h) > 253 {
		return "", false
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' || strings.HasPrefix(l, "xn--") {
			return "", false
		}
		for i := 0; i < len(l); i++ {
			if c := l[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", false
			}
		}
	}
	last := labels[len(labels)-1]
	if len(last) < 2 {
		return "", false
	}
	for i := 0; i < len(last); i++ {
		if last[i] < 'a' || last[i] > 'z' {
			return "", false
		}
	}
	if rest, ok := strings.CutPrefix(h, "www."); ok && strings.Contains(rest, ".") {
		h = rest
	}
	return h, true
}

// linkPhrase is the short form of a kind for a line of text: "a ted.com talk
// page", "a video link".
func linkPhrase(k linkKind) string {
	switch {
	case k.Label == labelTedTalk:
		return "a ted.com talk page"
	case k.Kind == linkTed:
		return "a ted.com page"
	case k.Kind == linkTedx:
		return "a TEDx event site"
	case k.Kind == linkVideo:
		return "a video link"
	case k.Kind == linkSocial:
		return "a social profile"
	case k.Kind == linkOther:
		return "another website"
	}
	return "an unusual link"
}

// linkSummary is a line about a person's links: "2 links, 1 looks like a
// ted.com talk page, 1 looks like a video link". It is empty for no links.
func linkSummary(kinds []linkKind) string {
	if len(kinds) == 0 {
		return ""
	}
	order := []string{"a ted.com talk page", "a ted.com page", "a TEDx event site", "a video link", "a social profile", "another website", "an unusual link"}
	counts := map[string]int{}
	for _, k := range kinds {
		counts[linkPhrase(k)]++
	}
	parts := []string{countNoun(len(kinds), "link", "links")}
	for _, p := range order {
		switch n := counts[p]; {
		case n == 1:
			parts = append(parts, "1 looks like "+p)
		case n > 1:
			parts = append(parts, strconv.Itoa(n)+" look like "+p)
		}
	}
	return strings.Join(parts, ", ")
}
