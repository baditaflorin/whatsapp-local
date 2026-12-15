package main

// The private view of wa admin: the real page, on your real chats, with
// everything that identifies a person taken out before it leaves the server.
// Counts, dates, kinds and states stay real, so the page looks and works as
// it does for you: "Contact 7 · reply · 3 d" instead of a name, a number
// shown as "+•• ••••", a message shown as bullets.
//
// It is done on the server, not in the browser. A browser-side blur would
// still hold every name in the page, where a tooltip, the address bar, a
// copied cell, the developer tools or a missed corner of the layout shows it.
// Here the browser never receives them.
//
// And it is a default-deny. A string leaves the server only if it is a
// timestamp, or the value of a field that holds one of a few fixed words
// (kind, status, state...), or a label this file made. Every other string,
// whatever its field is called, is turned into bullets. A field added to wa
// tomorrow is therefore hidden until someone decides it is safe, and
// TestPrivateViewHidesEveryInventedString checks the whole page against a
// world whose every name, number, message and link is known.
//
// Where it is on: the cookie wa_private, set by visiting /private/on and
// removed by /private/off (a link in the page), or always, for a server
// started as `wa admin --private`, which has no way off. While it is on the
// page is read-only: an action would have to take a label back to a real
// chat, and the view is for showing, not for working.

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

const (
	adminPrivateCookie = "wa_private"
	adminPrivatePort   = 8767
	adminPrivateOn     = "/private/on"
	adminPrivateOff    = "/private/off"
	// adminPrivateMeta tells the page it is the private view. content is
	// "forced" when there is no way back.
	adminPrivateMeta       = `<meta name="wa-private" content="1">`
	adminPrivateMetaForced = `<meta name="wa-private" content="forced">`

	redactedPhone = "+•• •••• ••••••"

	// adminPrivatePromise is what wa admin --private says it does.
	adminPrivatePromise = "Your own chats, with names, numbers and messages hidden before they reach the browser, and read-only: there is no way to show them from this page."
	privateIDLen        = 12 // hex digits of a chat's label in the address bar
	privateMaxIDs       = 200000
)

// privacy turns what a wa command printed into what the private view shows.
// One lives as long as the server, so a person is "Contact 7" on every tab
// until it stops.
type privacy struct {
	mu     sync.Mutex
	key    []byte
	labels map[string]string // a real name -> its label
	counts map[string]int    // a label prefix -> how many were given
	ids    map[string]string // a chat's address-bar label -> the real JID
}

func newPrivacy() *privacy {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic(err) // no randomness: no private view, rather than a guessable one
	}
	return &privacy{key: k, labels: map[string]string{}, counts: map[string]int{}, ids: map[string]string{}}
}

// The kinds of strings that need no hiding, by the field that holds them. The
// value must also look like what the field holds: a word or two of
// lower-case letters, so a name stored in the wrong field is still hidden.
var privateWordKeys = map[string]bool{
	"kind": true, "kinds": true, "status": true, "state": true, "what": true,
	"owes": true, "owe": true, "wrote_last": true, "draft_status": true,
}

var (
	privateWordRE = regexp.MustCompile(`^[a-z][a-z0-9_ ()-]{0,39}$`)
	privateTimeRE = regexp.MustCompile(`^\d{4}-\d{2}(-\d{2}(T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2}))?)?$`)
	privateJIDRE  = regexp.MustCompile(`@(s\.whatsapp\.net|lid|g\.us|broadcast|newsletter|c\.us)$`)
	privateIDRE   = regexp.MustCompile(`^id[0-9a-f]{` + fmt.Sprint(privateIDLen) + `}$`)
	// What wa itself says about why a chat is on the list: fixed sentences.
	privateWhyRE = regexp.MustCompile(`^(wrote last|replied to you|mentioned you|marked unread|snooze ended|you promised|no answer to your last message|draft #\d+ (waits to be opened|opened, not seen sent))$`)
	// And the ones that carry a group's name after a fixed start.
	// The state after the group is one of wa's own words (requests.go).
	privateWhyGroupRE = regexp.MustCompile(`^(answered your request to join |asked to join )(.+?)((?:, (?:new|drafted|opened|asked|answered|draft opened))?)$`)
)

// Fields that hold a name, and what to call the people or things in them.
var privateNameKeys = map[string]string{
	"name": "Contact", "chat": "Contact", "sender": "Contact", "by": "Contact",
	"group": "Group", "groups": "Group", "campaign": "Round", "template": "Template",
}

// Fields that hold a chat's address, a phone number or a number's other form.
var (
	privateJIDKeys   = map[string]bool{"jid": true, "chat_jid": true, "group_jid": true, "sender_jid": true, "by_jid": true, "lid": true}
	privatePhoneKeys = map[string]bool{"phone": true, "old_phone": true}
)

// Routes whose strings are names of tables and columns of WhatsApp's own
// database: nothing of anyone's.
var privateSchemaKeys = map[string]bool{"name": true, "columns": true}

// Redact is body with everything identifying taken out. route is the page's
// name for the data ("today", "chats"...).
func (p *privacy) Redact(route string, body []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(p.walk(route, v, "", "", nil))
}

// walk copies v. key is the name of the field that holds it (an array's
// elements are held by the same field); holder is the field that holds the
// object a string sits in; parent is that object, to read its kind from.
func (p *privacy) walk(route string, v any, key, holder string, parent map[string]any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, c := range t {
			out[p.mapKey(key, k)] = p.walk(route, c, k, key, t)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, c := range t {
			out[i] = p.walk(route, c, key, holder, parent)
		}
		return out
	case string:
		return p.str(route, t, key, holder, parent)
	default: // numbers, booleans, null
		return v
	}
}

// mapKey is the key of a field. Keys are fixed words of wa's own JSON, except
// in the maps that wa keys by something a person named or typed.
func (p *privacy) mapKey(parentKey, k string) string {
	switch parentKey {
	case "templates":
		return p.label("Template", k)
	case "done":
		return p.id(k)
	}
	if privateJIDRE.MatchString(k) {
		return p.id(k)
	}
	return k
}

func (p *privacy) str(route, s, key, holder string, parent map[string]any) string {
	if s == "" {
		return s
	}
	switch {
	case privateTimeRE.MatchString(s):
		return s
	case route == "schema" && privateSchemaKeys[key]:
		return s
	case route == "doctor" && key == "name":
		return s // the name of a check is wa's own word ("schedule"), not a person's
	case route == "status" && key == "name":
		return maskText(s) // a file's name: nothing the page shows
	case privateWordKeys[key] && privateWordRE.MatchString(s):
		return s
	case key == "why":
		return p.why(s)
	case privateJIDKeys[key] || privateJIDRE.MatchString(s):
		return p.id(s)
	case privatePhoneKeys[key]:
		return redactedPhone
	case key == "detail" || key == "hint":
		if route == "doctor" && !strings.ContainsAny(s, "/~@\\") {
			return s // what the setup says about itself, with no path in it
		}
	case privateNameKeys[key] != "":
		if strings.EqualFold(s, "you") || strings.EqualFold(s, "me") {
			return s
		}
		prefix := privateNameKeys[key]
		if holder == "campaigns" || holder == "campaign" {
			prefix = "Round" // the name of a round of outreach, not of a person
		} else if prefix == "Contact" && parent != nil {
			if k, _ := parent["kind"].(string); k == "group" {
				prefix = "Group"
			} else if g, _ := parent["group"].(bool); g {
				prefix = "Group"
			}
		}
		return p.label(prefix, s)
	}
	return maskText(s)
}

// why keeps wa's fixed reasons and labels the group in the ones that name one.
func (p *privacy) why(s string) string {
	if privateWhyRE.MatchString(s) {
		return s
	}
	if m := privateWhyGroupRE.FindStringSubmatch(s); m != nil {
		return m[1] + p.label("Group", m[2]) + m[3]
	}
	return maskText(s)
}

// label is the same name for the same thing from now on: "Contact 7".
func (p *privacy) label(prefix, real string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if l, ok := p.labels[real]; ok {
		return l
	}
	p.counts[prefix]++
	l := fmt.Sprintf("%s %d", prefix, p.counts[prefix])
	p.labels[real] = l
	return l
}

// id is what stands for a chat's address in the page and its address bar. It
// is a keyed hash, so it says nothing about the number it came from, and the
// server remembers which chat it was so that a click can open it.
func (p *privacy) id(jid string) string {
	if privateIDRE.MatchString(jid) {
		return jid
	}
	m := hmac.New(sha256.New, p.key)
	m.Write([]byte(jid))
	id := "id" + hex.EncodeToString(m.Sum(nil))[:privateIDLen]
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.ids) < privateMaxIDs {
		p.ids[id] = jid
	}
	return id
}

// Resolve puts the real chat back in a request's parameters: the page asks
// for the chat it was shown, by label.
func (p *privacy) Resolve(q url.Values) url.Values {
	out := url.Values{}
	for k, vs := range q {
		for _, v := range vs {
			if k == "chat" && privateIDRE.MatchString(v) {
				p.mu.Lock()
				real, ok := p.ids[v]
				p.mu.Unlock()
				if ok {
					v = real
				}
			}
			out.Add(k, v)
		}
	}
	return out
}

// maskText keeps the shape of a text, its spaces and a little punctuation, so
// a hidden message still looks like one, and nothing else.
func maskText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := 0
	for _, r := range s {
		if n++; n > 400 {
			b.WriteString("…")
			break
		}
		switch {
		case r == ' ' || r == '\n' || r == '\t':
			b.WriteRune(r)
		case strings.ContainsRune(".,!?;:'\"-()", r):
			b.WriteRune(r)
		default:
			b.WriteRune('•')
		}
	}
	return b.String()
}

// isPrivate is whether this request gets the private view.
func (a *adminServer) isPrivate(r *http.Request) bool {
	if a.private {
		return true
	}
	c, err := r.Cookie(adminPrivateCookie)
	return err == nil && c.Value == "1"
}

// servePrivateSwitch turns the view on or off for this browser and sends it
// back to the start, with a fresh page that holds nothing of the other view.
func (a *adminServer) servePrivateSwitch(w http.ResponseWriter, r *http.Request) {
	on := r.URL.Path == adminPrivateOn
	if !on && a.private {
		http.Error(w, "this wa admin is the private view only: it has no way to show your chats", http.StatusForbidden)
		return
	}
	c := &http.Cookie{Name: adminPrivateCookie, Value: "0", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1}
	if on {
		c.Value, c.MaxAge = "1", 0 // until the browser closes
	}
	http.SetCookie(w, c)
	http.Redirect(w, r, "/#/today", http.StatusSeeOther)
}
