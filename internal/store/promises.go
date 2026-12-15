package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// A promise is a message of yours that says you will do something: "îți
// trimit mâine", "revin cu detalii", "I'll send it tonight". Promises finds
// them with a short list of phrases and tells whether you wrote in that chat
// after each one.

// promisePhrase is one way to promise. It matches whole words, whatever the
// case, the diacritics and the apostrophes ("Iti trimit", "Ill send").
type promisePhrase struct {
	text      string   // as people write it; Promise.Phrase shows it so
	notBefore []string // it does not count right after one of these words
	notAfter  []string // nor right before one of these
	words     []string // text as promiseWords writes it
}

// promiseRecover are the words before "revin" that make it "I recover" or
// "it falls to", not "I'll get back to you": "îmi revin", "îi revin".
var promiseRecover = []string{"îmi", "îți", "își", "îi", "ne", "vă", "le"}

// promiseOthers are the words before "will send" that make it someone
// else's promise: "they will send it".
var promiseOthers = []string{"he", "she", "it", "they", "you", "who", "which", "that", "this"}

// promisePhrases is the list, most specific first: the first phrase that
// matches names the promise. On top of each phrase's own guards, no phrase
// counts in a clause that has a negation before it ("nu te sun", "n-o să-ți
// trimit") or in the last clause of a question ("Îți trimit mâine?", but
// "Îți trimit mâine, bine?" counts).
var promisePhrases = compilePhrases([]promisePhrase{
	// Romanian.
	{text: "o să-ți trimit"},
	{text: "o să vă trimit"},
	{text: "îți trimit"},
	{text: "vă trimit"},
	{text: "ți-l trimit"},
	{text: "ți-o trimit"},
	{text: "vi-l trimit"},
	{text: "vi-o trimit"},
	{text: "trimit mâine"},
	{text: "trimit diseară"},
	{text: "trimit imediat"},
	{text: "voi trimite"},
	{text: "revin cu", notBefore: promiseRecover},
	{text: "revin", notBefore: promiseRecover, notAfter: []string{"acasă"}},
	{text: "te sun"},
	{text: "vă sun"},
	{text: "te anunț", notAfter: []string{"că"}},
	{text: "vă anunț", notAfter: []string{"că"}},
	{text: "te țin la curent"},
	{text: "vă țin la curent"},
	{text: "îți dau un telefon"},
	{text: "îți dau de veste"},
	{text: "mă uit", notAfter: []string{"la"}},
	{text: "verific și"},
	{text: "o să verific"},
	{text: "verific mâine"},
	{text: "mă ocup eu"},
	// English.
	{text: "I'll send"},
	{text: "I will send"},
	{text: "will send", notBefore: promiseOthers},
	{text: "I'll get back", notAfter: []string{"home"}},
	{text: "I will get back", notAfter: []string{"home"}},
	{text: "will get back to you", notBefore: promiseOthers},
	{text: "let me check"},
	{text: "I'll check"},
	{text: "I'll call"},
	{text: "I will call"},
	{text: "I'll look into"},
	{text: "I'll have a look"},
	{text: "I'll take a look"},
	{text: "I'll share"},
	{text: "I'll forward"},
	{text: "I'll let you know"},
	{text: "I will let you know"},
	{text: "I'll keep you posted"},
	{text: "I'll follow up"},
	{text: "I'll come back to you"},
})

// promiseNegations turn a promise around when they come before it in the
// same clause. "n" is what "n-o să" and "n-am să" leave.
var promiseNegations = []string{"nu", "n", "nici", "not", "never", "dont", "wont", "cant"}

func compilePhrases(ps []promisePhrase) []promisePhrase {
	norm := func(ws []string) []string {
		var out []string
		for _, w := range ws {
			out = append(out, promiseWords(w)...)
		}
		return out
	}
	for i := range ps {
		ps[i].words = promiseWords(ps[i].text)
		ps[i].notBefore, ps[i].notAfter = norm(ps[i].notBefore), norm(ps[i].notAfter)
	}
	return ps
}

// phraseFolds are the letters with diacritics people leave out or type in
// either form: Romanian ș and ț with a comma or a cedilla, and the accents
// of the other languages people write in.
var phraseFolds = map[rune]rune{
	'ă': 'a', 'â': 'a', 'î': 'i', 'ș': 's', 'ş': 's', 'ț': 't', 'ţ': 't',
	'á': 'a', 'à': 'a', 'ä': 'a', 'å': 'a', 'ã': 'a', 'é': 'e', 'è': 'e', 'ê': 'e', 'ë': 'e',
	'í': 'i', 'ì': 'i', 'ï': 'i', 'ó': 'o', 'ò': 'o', 'ö': 'o', 'ô': 'o', 'õ': 'o',
	'ú': 'u', 'ù': 'u', 'ü': 'u', 'û': 'u', 'ç': 'c', 'ñ': 'n',
}

// phraseFold is a lower-case letter without its diacritics.
func phraseFold(r rune) rune {
	if f, ok := phraseFolds[r]; ok {
		return f
	}
	return r
}

// phraseFoldText is s in lower case without diacritics.
func phraseFoldText(s string) string { return strings.Map(phraseFold, strings.ToLower(s)) }

// promiseWords splits text into lower-case words without diacritics or
// apostrophes ("I'll" and "Ill" are both "ill"); a hyphen splits words
// ("să-ți" is "sa ti"), and a comma or another mark between clauses
// becomes the word ",", which no phrase spans.
func promiseWords(text string) []string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case strings.ContainsRune("'’‘ʼ`´", r):
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(phraseFold(r))
		case strings.ContainsRune(",;:()[]{}\"«»„“”—–", r):
			b.WriteString(" , ")
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Fields(b.String())
}

// promiseSentence is one sentence of a message as words, and whether it
// ends with a question mark.
type promiseSentence struct {
	words    []string
	question bool
}

// promiseSentences splits text at the marks that end a sentence and at line
// ends.
func promiseSentences(text string) []promiseSentence {
	const ends = ".!?…\n"
	var out []promiseSentence
	add := func(s string, q bool) {
		if ws := promiseWords(s); len(ws) > 0 {
			out = append(out, promiseSentence{ws, q})
		}
	}
	rs := []rune(text)
	start := 0
	for i := 0; i < len(rs); i++ {
		if !strings.ContainsRune(ends, rs[i]) {
			continue
		}
		s, q := string(rs[start:i]), false
		for ; i < len(rs) && strings.ContainsRune(ends+" \t\r", rs[i]); i++ {
			q = q || rs[i] == '?'
		}
		add(s, q)
		start = i
		i--
	}
	add(string(rs[start:]), false)
	return out
}

// in says whether the phrase promises something in the sentence.
func (p promisePhrase) in(s promiseSentence) bool {
	w, n := s.words, len(p.words)
next:
	for i := 0; i+n <= len(w); i++ {
		for j, pw := range p.words {
			if w[i+j] != pw {
				continue next
			}
		}
		if i > 0 && slices.Contains(p.notBefore, w[i-1]) {
			continue
		}
		if i+n < len(w) && slices.Contains(p.notAfter, w[i+n]) {
			continue
		}
		start := i
		for start > 0 && w[start-1] != "," {
			start--
		}
		for _, x := range w[start:i] {
			if slices.Contains(promiseNegations, x) {
				continue next
			}
		}
		if s.question && !slices.Contains(w[i+n:], ",") {
			continue
		}
		return true
	}
	return false
}

// promiseIn is the first phrase of promisePhrases with which text promises
// something, or "".
func promiseIn(text string) string {
	ss := promiseSentences(text)
	for _, p := range promisePhrases {
		for _, s := range ss {
			if p.in(s) {
				return p.text
			}
		}
	}
	return ""
}

// followUpKind is what a message of yours sent after a promise is: text,
// link, photo, video, voice, file, contact, location, sticker or poll; ""
// for the message types wa does not know, which have no text and no media
// (in WhatsApp 26.45 mostly types 14, 59 and 66) and do not count as a
// follow-up.
func followUpKind(typ int64, text string) string {
	switch typ {
	case 0:
		l := strings.ToLower(text)
		if strings.Contains(l, "http://") || strings.Contains(l, "https://") || strings.Contains(l, "www.") {
			return "link"
		}
		return "text"
	case 1:
		return "photo"
	case 2:
		return "video"
	case 3:
		return "voice"
	case 4:
		return "contact"
	case 5:
		return "location"
	case 7:
		return "link"
	case 8:
		return "file"
	case 15:
		return "sticker"
	case 46:
		return "poll"
	}
	return ""
}

// Promise is a message of yours that promises something, with what happened
// in that chat after it.
type Promise struct {
	Message
	Phrase string       `json:"phrase"` // the first phrase of the list it matched
	State  string       `json:"state"`  // PromiseOpen or PromiseFollowedUp
	After  PromiseAfter `json:"after"`
}

// The states of a promise.
const (
	PromiseOpen       = "open"        // you have not written in that chat since
	PromiseFollowedUp = "followed_up" // you wrote there after it
)

// PromiseAfter is what was written in a promise's chat after it.
type PromiseAfter struct {
	Yours      int64      `json:"yours"`                 // your messages that count as a follow-up
	FirstYours *time.Time `json:"first_yours,omitempty"` // the first of them
	Kinds      []string   `json:"kinds,omitempty"`       // what they were (see followUpKind), first sent first
	Theirs     int64      `json:"theirs"`                // the others' messages, events and notices left out
}

// PromiseFilter narrows Promises.
type PromiseFilter struct {
	ChatJID string    // only this chat: a group, or a person by number JID or @lid; "" is every chat
	Since   time.Time // only promises made since then
}

// promiseMine is one message of yours as Promises reads it.
type promiseMine struct {
	id   int64
	chat string // the chat's canonical JID
	d    float64
	typ  int64
	text string
}

// Promises finds your messages in direct and group chats that promise
// something (see promisePhrases), newest first, each with what you and the
// others wrote in that chat after it. A person's chats under their number
// and their @lid are one chat; your chat with yourself, broadcast lists,
// channels and status updates are left out. A photo's or video's caption
// counts as its text; a link preview's title does not.
func (s *Store) Promises(ctx context.Context, f PromiseFilter) ([]Promise, error) {
	const t = "main.ZWAMESSAGE"
	if !s.has(t, "ZISFROMME") || !s.has(t, "ZTEXT") || !s.has(t, "ZMESSAGEDATE") {
		return nil, errors.New("this snapshot does not say which messages are yours (ZWAMESSAGE.ZISFROMME, ZTEXT)")
	}
	typ := "0"
	if s.has(t, "ZMESSAGETYPE") {
		typ = "coalesce(m.ZMESSAGETYPE, 0)"
	}
	caption, join := "''", ""
	if s.has(t, "ZMEDIAITEM") && s.has("main.ZWAMEDIAITEM", "ZTITLE") {
		caption, join = "coalesce(mi.ZTITLE, '')", "LEFT JOIN ZWAMEDIAITEM mi ON mi.Z_PK = m.ZMEDIAITEM"
	}
	rows, err := s.conn.QueryContext(ctx, fmt.Sprintf(`SELECT m.Z_PK, coalesce(a.canon, cs.ZCONTACTJID), m.ZMESSAGEDATE, %[1]s,
			coalesce(m.ZTEXT, ''), %[2]s
		FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
		LEFT JOIN alias a ON a.alias = cs.ZCONTACTJID %[3]s
		WHERE m.ZISFROMME = 1 AND m.ZMESSAGEDATE >= ? AND %[1]s NOT IN %[4]s
			AND (cs.ZCONTACTJID LIKE '%%@g.us' OR cs.ZCONTACTJID LIKE '%%@s.whatsapp.net' OR cs.ZCONTACTJID LIKE '%%@lid')
		ORDER BY m.ZMESSAGEDATE, m.Z_PK`, typ, caption, join, notWritten), toApple(f.Since))
	if err != nil {
		return nil, err
	}
	byChat := map[string][]promiseMine{}
	for rows.Next() {
		var m promiseMine
		var caption string
		if err := rows.Scan(&m.id, &m.chat, &m.d, &m.typ, &m.text, &caption); err != nil {
			rows.Close()
			return nil, err
		}
		if m.text == "" && (m.typ == 1 || m.typ == 2) {
			m.text = caption
		}
		if s.me != "" && m.chat == s.me {
			continue // notes to yourself
		}
		byChat[m.chat] = append(byChat[m.chat], m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	want := ""
	if f.ChatJID != "" {
		want = s.Canon(ctx, f.ChatJID)
	}
	type hit struct {
		m      promiseMine
		phrase string
		after  []promiseMine // your later messages in the chat
	}
	var hits []hit
	chats := map[string]bool{}
	earliest := math.Inf(1)
	for chat, ms := range byChat {
		if want != "" && chat != want {
			continue
		}
		for i, m := range ms {
			if p := promiseIn(m.text); p != "" {
				hits = append(hits, hit{m, p, ms[i+1:]})
				chats[chat] = true
				earliest = min(earliest, m.d)
			}
		}
	}
	if len(hits) == 0 {
		return nil, nil
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].m.d != hits[j].m.d {
			return hits[i].m.d > hits[j].m.d
		}
		return hits[i].m.id > hits[j].m.id
	})
	theirs, err := s.promiseTheirs(ctx, chats, earliest)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i] = h.m.id
	}
	msgs, err := s.messagesByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Promise, 0, len(hits))
	for _, h := range hits {
		p := Promise{Message: msgs[h.m.id], Phrase: h.phrase, State: PromiseOpen}
		for _, a := range h.after {
			k := followUpKind(a.typ, a.text)
			if k == "" {
				continue
			}
			if p.After.Yours == 0 {
				p.After.FirstYours = fromApple(sql.NullFloat64{Float64: a.d, Valid: true})
			}
			p.After.Yours++
			if !slices.Contains(p.After.Kinds, k) {
				p.After.Kinds = append(p.After.Kinds, k)
			}
		}
		if p.After.Yours > 0 {
			p.State = PromiseFollowedUp
		}
		ds := theirs[h.m.chat]
		p.After.Theirs = int64(len(ds) - sort.Search(len(ds), func(i int) bool { return ds[i] > h.m.d }))
		out = append(out, p)
	}
	return out, nil
}

// promiseTheirs is when the others wrote in each of these chats (canonical
// JIDs) after since, oldest first. Group events and system notices do not
// count.
func (s *Store) promiseTheirs(ctx context.Context, chats map[string]bool, since float64) (map[string][]float64, error) {
	out := map[string][]float64{}
	rows, err := s.conn.QueryContext(ctx, `SELECT cs.Z_PK, coalesce(a.canon, cs.ZCONTACTJID) FROM ZWACHATSESSION cs
		LEFT JOIN alias a ON a.alias = cs.ZCONTACTJID WHERE cs.ZCONTACTJID IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	canonOf := map[int64]string{}
	var sessions []any
	for rows.Next() {
		var id int64
		var canon string
		if err := rows.Scan(&id, &canon); err != nil {
			rows.Close()
			return nil, err
		}
		if chats[canon] {
			canonOf[id] = canon
			sessions = append(sessions, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	typ := "1 = 1"
	if s.has("main.ZWAMESSAGE", "ZMESSAGETYPE") {
		typ = "coalesce(m.ZMESSAGETYPE, 0) NOT IN " + notWritten
	}
	for len(sessions) > 0 {
		n := min(len(sessions), 500)
		rows, err := s.conn.QueryContext(ctx, `SELECT m.ZCHATSESSION, m.ZMESSAGEDATE FROM ZWAMESSAGE m
			WHERE coalesce(m.ZISFROMME, 0) = 0 AND m.ZMESSAGEDATE > ? AND `+typ+`
			AND m.ZCHATSESSION IN (`+strings.TrimSuffix(strings.Repeat("?,", n), ",")+`)`,
			append([]any{since}, sessions[:n]...)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var d float64
			if err := rows.Scan(&id, &d); err != nil {
				rows.Close()
				return nil, err
			}
			out[canonOf[id]] = append(out[canonOf[id]], d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		sessions = sessions[n:]
	}
	for _, ds := range out {
		sort.Float64s(ds)
	}
	return out, nil
}
