// Package demo writes an invented WhatsApp snapshot and an invented state
// file, so that `wa admin --demo` can be shown, filmed and tried without a
// single real name, number or message on the screen.
//
// Everything here is made up. The people are fictional, every phone number
// is in the range Ofcom keeps for drama (+44 7700 900000 to 900999, never
// given to anyone) and the story is a generic one: a retreat to plan, a
// writers' circle with people waiting to be let in, a few promises and
// follow-ups. Rule 3 of AGENTS.md still holds: a real name or number never
// goes into this package, and TestDemoHasOnlyInventedNumbers fails if a phone
// number outside the reserved range does.
//
// The files are the ones wa-snapshot writes (ChatStorage.sqlite,
// ContactsV2.sqlite, LID.sqlite and manifest.json, with the columns wa reads)
// plus wa's own state.json, so the same code that reads your real copy reads
// this one and the page behaves exactly as it does for real. Dates are
// relative to the moment Build runs, so the demo always looks current.
package demo

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // database/sql driver "sqlite"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
)

// appleEpoch is 2001-01-01T00:00:00Z, the zero of WhatsApp's timestamps.
const appleEpoch = 978307200

// World is where Build put the invented files.
type World struct {
	SnapshotDir string // what WA_SNAPSHOT_DIR should be
	StateFile   string // what WA_STATE_FILE should be
}

// person is someone in the invented world.
type person struct {
	name  string
	phone string // digits, country code first; always +44 7700 900xxx
	lid   string // digits of the @lid, for people WhatsApp shows without a number
	book  bool   // in the address book
}

func (p person) jid() string    { return p.phone + "@s.whatsapp.net" }
func (p person) lidJID() string { return p.lid + "@lid" }

// The cast. Askers have a @lid and are not in the address book, as in real life.
var (
	you    = person{"You", "447700900000", "88100000", false}
	maya   = person{"Maya Lindqvist", "447700900101", "", true}
	tomas  = person{"Tomás Ferreira", "447700900102", "", true}
	priya  = person{"Priya Raman", "447700900103", "", true}
	jonas  = person{"Jonas Weber", "447700900104", "", true}
	chloe  = person{"Chloe Dubois", "447700900109", "", true}
	ravi   = person{"Ravi Patel", "447700900110", "", true}
	elena  = person{"Elena Petrova", "447700900111", "", true}
	oliver = person{"Oliver Grant", "447700900112", "", true}

	amara   = person{"Amara Okafor", "447700900105", "55100105", false}  // answered with links
	luca    = person{"Luca Moretti", "447700900106", "55100106", false}  // asked for a link, no answer yet
	sofia   = person{"Sofia Alvarez", "447700900107", "55100107", false} // asked, no chat yet
	henrik  = person{"Henrik Aalto", "447700900108", "55100108", false}  // asked, wrote first with a link
	mei     = person{"Mei Tanaka", "447700900113", "55100113", false}    // asked and was let in
	fillers = func() []person {
		names := []string{"Dana Whitlock", "Kofi Mensah", "Ingrid Solberg", "Mateo Quintero", "Leila Haddad", "Bram de Vries",
			"Yuki Matsuda", "Noor Ahmadi", "Felix Brandt", "Zara Pennington", "Tariq Hossain", "Elise Moreau", "Anders Holm",
			"Ines Carvalho", "Pavel Novak", "Rosa Delgado", "Callum Reid", "Mira Kovacs", "Hugo Lambert", "Aisha Karim",
			"Ewan Brodie", "Lena Fischer", "Diego Navarro", "Sana Iqbal"}
		var ps []person
		for i, n := range names {
			ps = append(ps, person{n, fmt.Sprintf("4477009002%02d", i+1), "", true})
		}
		return ps
	}()
)

// group is a group chat of the invented world.
type group struct {
	key      string
	jid      string
	name     string
	created  int // days ago
	archived bool
	unread   int
	members  []person // besides you, who is admin everywhere
}

func groups() []group {
	f := fillers
	cat := func(a ...[]person) []person {
		var out []person
		for _, s := range a {
			out = append(out, s...)
		}
		return out
	}
	return []group{
		{"g1", "120363900000000001@g.us", "Alpine Retreat 2027", 40, false, 6, cat([]person{maya, tomas, priya}, f[0:8])},
		{"g2", "120363900000000002@g.us", "Mountain Writers Circle", 90, false, 0, cat([]person{ravi, mei}, f[4:22])},
		{"g3", "120363900000000003@g.us", "Weekend Hikers", 200, false, 0, cat([]person{tomas, ravi}, f[8:14])},
		{"g4", "120363900000000004@g.us", "Book Club", 300, false, 0, cat([]person{maya, elena}, f[14:18])},
		{"g5", "120363900000000005@g.us", "Neighbours", 500, true, 0, cat([]person{oliver}, f[18:24])},
	}
}

const (
	broadcastJID = "120363900000000100@broadcast"
	channelJID   = "120363900000000200@newsletter"
)

// op is one SQL statement.
type op struct {
	q    string
	args []any
}

type world struct {
	now      time.Time
	groupJID map[string]string // group chat key -> JID
	ops      []op
	chat     map[string]int64 // chat key -> Z_PK
	members  map[string]int64 // chat key + "/" + member jid -> Z_PK
	lastAt   map[int64]time.Time
	lastTxt  map[int64]string
	nextMsg  int64
	nextMem  int64
	nextMed  int64
	seed     uint32
}

func (w *world) exec(q string, args ...any) { w.ops = append(w.ops, op{q, args}) }

func apple(t time.Time) float64 {
	return float64(t.Unix()-appleEpoch) + float64(t.Nanosecond())/1e9
}

// ago is the day d days back at hh:mm local time, never later than a few
// minutes before now, so a script written for "today" never lands in the future.
func (w *world) ago(d, hh, mm int) time.Time {
	t := w.now.AddDate(0, 0, -d)
	t = time.Date(t.Year(), t.Month(), t.Day(), hh, mm, 0, 0, w.now.Location())
	if limit := w.now.Add(-7 * time.Minute); t.After(limit) {
		t = limit
	}
	return t
}

func (w *world) rnd(n int) int {
	w.seed = w.seed*1664525 + 1013904223
	return int(w.seed>>8) % n
}

func (w *world) newChat(key, jid, partner string, created time.Time, isGroup, archived bool, unread int) int64 {
	pk := int64(len(w.chat) + 1)
	w.chat[key] = pk
	var info any
	if isGroup {
		w.exec(`INSERT INTO ZWAGROUPINFO VALUES (?, ?)`, pk, apple(created))
		info = pk
	}
	var name any
	if partner != "" {
		name = partner
	}
	arch := 0
	if archived {
		arch = 1
	}
	w.exec(`INSERT INTO ZWACHATSESSION (Z_PK, ZCONTACTJID, ZPARTNERNAME, ZARCHIVED, ZGROUPINFO, ZUNREADCOUNT, ZREMOVED, ZHIDDEN) VALUES (?, ?, ?, ?, ?, ?, 0, 0)`,
		pk, jid, name, arch, info, unread)
	return pk
}

func (w *world) member(chatKey string, p person, admin, active bool) {
	w.nextMem++
	jid := p.jid()
	if p.lid != "" && !p.book {
		jid = p.lidJID()
	}
	w.members[chatKey+"/"+jid] = w.nextMem
	b := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	w.exec(`INSERT INTO ZWAGROUPMEMBER (Z_PK, ZCHATSESSION, ZMEMBERJID, ZISADMIN, ZISACTIVE) VALUES (?, ?, ?, ?, ?)`,
		w.nextMem, w.chat[chatKey], jid, b(admin), b(active))
}

// say adds a text message. by is nil for you. In a group the sender is a member.
func (w *world) say(chatKey string, t time.Time, by *person, text string) {
	w.insert(chatKey, t, by, text, 0, 0, nil)
}

// photo adds a picture with a caption.
func (w *world) photo(chatKey string, t time.Time, by *person, caption string) {
	w.nextMed++
	w.exec(`INSERT INTO ZWAMEDIAITEM (Z_PK, ZMESSAGE, ZTITLE, ZMETADATA) VALUES (?, ?, ?, NULL)`, w.nextMed, w.nextMsg+1, caption)
	m := w.nextMed
	w.insert(chatKey, t, by, "", 1, 0, &m)
}

func (w *world) insert(chatKey string, t time.Time, by *person, text string, typ, event int, media *int64) {
	w.nextMsg++
	pk := w.chat[chatKey]
	var txt, from, member, med any
	if text != "" {
		txt = text
	}
	if media != nil {
		med = *media
	}
	fromMe := 0
	switch {
	case by == nil:
		fromMe = 1
	case w.isGroup(chatKey):
		from = w.groupJID[chatKey]
		jid := by.jid()
		if by.lid != "" && !by.book {
			jid = by.lidJID()
		}
		member = w.members[chatKey+"/"+jid]
	default:
		from = by.jid()
	}
	w.exec(`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZFROMJID, ZTEXT, ZMESSAGETYPE, ZGROUPMEMBER, ZGROUPEVENTTYPE, ZSTANZAID, ZMEDIAITEM)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.nextMsg, pk, fromMe, apple(t), from, txt, typ, member, event, fmt.Sprintf("DEMO%06d", w.nextMsg), med)
	// Group notices and calls do not count as the last thing said.
	if typ == 0 || typ == 1 {
		if t.After(w.lastAt[pk]) {
			w.lastAt[pk] = t
			w.lastTxt[pk] = text
			if typ == 1 {
				w.lastTxt[pk] = "📷 Photo"
			}
		}
	}
}

// ask is a "wants to join" notice in a group (message type 6, event 38).
func (w *world) ask(chatKey string, t time.Time, p person) {
	w.nextMsg++
	jid := p.lidJID()
	w.exec(`INSERT INTO ZWAMESSAGE (Z_PK, ZCHATSESSION, ZISFROMME, ZMESSAGEDATE, ZFROMJID, ZTEXT, ZMESSAGETYPE, ZGROUPMEMBER, ZGROUPEVENTTYPE, ZSTANZAID)
		VALUES (?, ?, 0, ?, ?, NULL, 6, ?, 38, ?)`,
		w.nextMsg, w.chat[chatKey], apple(t), w.groupJID[chatKey], w.members[chatKey+"/"+jid], fmt.Sprintf("DEMO%06d", w.nextMsg))
}

func (w *world) isGroup(key string) bool { _, ok := w.groupJID[key]; return ok }

// Build writes the invented snapshot and state under root, which must exist.
// now is the moment the story is told from.
func Build(root string, now time.Time) (World, error) {
	snap := filepath.Join(root, "snapshot")
	if err := os.MkdirAll(snap, 0o700); err != nil {
		return World{}, err
	}
	w := &world{now: now, chat: map[string]int64{}, members: map[string]int64{}, lastAt: map[int64]time.Time{}, lastTxt: map[int64]string{}, seed: 20271}
	w.story()

	if err := writeDB(filepath.Join(snap, "ChatStorage.sqlite"), chatSchema, w.ops); err != nil {
		return World{}, err
	}
	if err := writeDB(filepath.Join(snap, "ContactsV2.sqlite"), contactsSchema, w.contactOps()); err != nil {
		return World{}, err
	}
	if err := writeDB(filepath.Join(snap, "LID.sqlite"), lidSchema, w.lidOps()); err != nil {
		return World{}, err
	}
	if err := writeManifest(snap, now.Add(-4*time.Minute)); err != nil {
		return World{}, err
	}
	state := filepath.Join(root, "state.json")
	if err := writeState(state, now); err != nil {
		return World{}, err
	}
	return World{SnapshotDir: snap, StateFile: state}, nil
}

func writeDB(path string, schema []string, ops []op) error {
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	for _, q := range schema {
		if _, err := tx.Exec(q); err != nil {
			tx.Rollback()
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	for _, o := range ops {
		if _, err := tx.Exec(o.q, o.args...); err != nil {
			tx.Rollback()
			return fmt.Errorf("%s: %w", o.q, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if _, err := db.Exec(`PRAGMA journal_mode = DELETE`); err != nil {
		return err
	}
	db.Close()
	return os.Chmod(path, 0o600)
}

var chatSchema = []string{
	`CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZCONTACTJID TEXT, ZPARTNERNAME TEXT, ZLASTMESSAGEDATE REAL, ZARCHIVED INTEGER,
		ZGROUPINFO INTEGER, ZUNREADCOUNT INTEGER, ZLASTMESSAGETEXT TEXT, ZREMOVED INTEGER, ZHIDDEN INTEGER)`,
	`CREATE TABLE ZWAGROUPINFO (Z_PK INTEGER PRIMARY KEY, ZCREATIONDATE REAL)`,
	`CREATE TABLE ZWAGROUPMEMBER (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZMEMBERJID TEXT, ZCONTACTNAME TEXT, ZFIRSTNAME TEXT,
		ZISADMIN INTEGER, ZISACTIVE INTEGER)`,
	`CREATE TABLE ZWAPROFILEPUSHNAME (Z_PK INTEGER PRIMARY KEY, ZJID TEXT, ZPUSHNAME TEXT)`,
	`CREATE TABLE ZWAMEDIAITEM (Z_PK INTEGER PRIMARY KEY, ZMESSAGE INTEGER, ZTITLE TEXT, ZMETADATA BLOB)`,
	`CREATE TABLE ZWAMESSAGE (Z_PK INTEGER PRIMARY KEY, ZCHATSESSION INTEGER, ZISFROMME INTEGER, ZMESSAGEDATE REAL, ZFROMJID TEXT, ZTEXT TEXT,
		ZMESSAGETYPE INTEGER, ZGROUPMEMBER INTEGER, ZGROUPEVENTTYPE INTEGER, ZSTANZAID TEXT, ZMEDIAITEM INTEGER)`,
}

var contactsSchema = []string{
	`CREATE TABLE ZWAADDRESSBOOKCONTACT (Z_PK INTEGER PRIMARY KEY, ZWHATSAPPID TEXT, ZFULLNAME TEXT, ZLID TEXT)`,
}

var lidSchema = []string{
	`CREATE TABLE ZWAZACCOUNT (Z_PK INTEGER PRIMARY KEY, ZIDENTIFIER TEXT, ZPHONENUMBER TEXT, ZDISPLAYNAME TEXT, ZUSERNAME TEXT)`,
}

// everyone is the whole cast, for the address book and the number map.
func everyone() []person {
	all := []person{you, maya, tomas, priya, jonas, chloe, ravi, elena, oliver, amara, luca, sofia, henrik, mei}
	return append(all, fillers...)
}

func (w *world) contactOps() []op {
	var ops []op
	n := 0
	for _, p := range everyone() {
		if !p.book {
			continue
		}
		n++
		ops = append(ops, op{`INSERT INTO ZWAADDRESSBOOKCONTACT VALUES (?, ?, ?, ?)`, []any{n, p.jid(), p.name, nil}})
	}
	return ops
}

func (w *world) lidOps() []op {
	var ops []op
	n := 0
	for _, p := range everyone() {
		if p.lid == "" {
			continue
		}
		n++
		masked := "+44∙∙∙∙∙∙∙" + p.phone[len(p.phone)-2:]
		ops = append(ops, op{`INSERT INTO ZWAZACCOUNT VALUES (?, ?, ?, ?, NULL)`, []any{n, p.lidJID(), p.phone, masked}})
	}
	return ops
}

func writeManifest(dir string, at time.Time) error {
	m := snapshot.Manifest{Version: 1, CreatedAt: at.UTC(), SourceDir: "demo"}
	for _, name := range []string{"ChatStorage.sqlite", "ContactsV2.sqlite", "LID.sqlite"} {
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		m.Files = append(m.Files, snapshot.File{Name: name, Bytes: st.Size(), SourceBytes: st.Size(), DurationMS: 700})
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, snapshot.ManifestName), append(b, '\n'), 0o600)
}

func writeState(path string, now time.Time) error {
	plus := func(p person) string { return "+" + p.phone }
	_, err := drafts.Update(path, func(st *drafts.State) error {
		st.Templates = map[string]string{
			"circle-intro": "Hi {first}, thanks for asking to join Mountain Writers Circle. Could you share a link to your writing before I add you?",
			"hike":         "Hi {first}, we're planning a weekend hike on the 17th. Interested?",
		}
		st.Campaigns = map[string]drafts.Campaign{}
		camp := func(name, tmpl, text string, created time.Time, people ...person) {
			c := drafts.Campaign{Name: name, Template: tmpl, Text: text, Created: created}
			for _, p := range people {
				c.People = append(c.People, p.jid())
			}
			st.Campaigns[name] = c
		}
		circle := st.Templates["circle-intro"]
		hike := st.Templates["hike"]
		camp("circle-intro", "circle-intro", circle, now.AddDate(0, 0, -5), amara, luca, henrik)
		camp("hike-17th", "hike", hike, now.AddDate(0, 0, -5), tomas, ravi, elena)

		add := func(p person, camp, tmpl, text string, status drafts.Status, daysAgo int, opened, sent *time.Time) {
			st.Add(drafts.Draft{ChatJID: p.jid(), Chat: p.name, Phone: plus(p), Text: text, Campaign: camp, Template: tmpl}, now.AddDate(0, 0, -daysAgo))
			d := &st.Drafts[len(st.Drafts)-1]
			d.Status, d.Opened, d.Sent = status, opened, sent
		}
		at := func(days, hh, mm int) *time.Time {
			t := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location()).AddDate(0, 0, -days)
			return &t
		}
		fill := func(tmpl string, p person) string { s, _ := drafts.Fill(tmpl, p.name); return s }
		add(amara, "circle-intro", "circle-intro", fill(circle, amara), drafts.StatusSent, 5, at(5, 9, 58), at(5, 10, 0))
		add(luca, "circle-intro", "circle-intro", fill(circle, luca), drafts.StatusSent, 4, at(4, 11, 58), at(4, 12, 0))
		add(henrik, "circle-intro", "circle-intro", fill(circle, henrik), drafts.StatusDraft, 1, nil, nil)
		add(tomas, "hike-17th", "hike", fill(hike, tomas), drafts.StatusSent, 5, at(5, 10, 13), at(5, 10, 15))
		add(ravi, "hike-17th", "hike", fill(hike, ravi), drafts.StatusDraft, 2, nil, nil)
		add(elena, "hike-17th", "hike", fill(hike, elena), drafts.StatusOpened, 2, at(2, 17, 40), nil)
		add(maya, "", "", "Hi Maya! Yes: I'll send you the venue list tonight, and the dates are confirmed for 17–20 May.", drafts.StatusDraft, 0, nil, nil)

		st.Done = map[string]drafts.Done{
			chloe.jid():  {At: now.AddDate(0, 0, -10), Until: ptr(now.AddDate(0, 0, -1))},
			oliver.jid(): {At: now.AddDate(0, 0, -12)},
		}
		_, err := st.AddSuggestion(drafts.Suggestion{ChatJID: jonas.jid(), Chat: jonas.name, Phone: plus(jonas),
			Text: "That view is incredible! Where was it taken? We should plan a hike there.",
			Why:  "He shared a photo three days ago and has had no reply."}, now.Add(-2*time.Hour))
		return err
	})
	return err
}

func ptr[T any](v T) *T { return &v }

// Sensitive is every string of this world that identifies someone or says
// something: the names, numbers, group and round names, every message and
// caption, every draft and suggestion. A test of the private view hides them
// all and then looks for any that survived. (The world is invented, so this
// list is as safe to print as the world itself.)
func (w World) Sensitive() ([]string, error) {
	var out []string
	for _, p := range everyone() {
		out = append(out, p.name, p.phone, "+"+p.phone, p.jid())
		if p.lid != "" {
			out = append(out, p.lid, p.lidJID())
		}
	}
	for _, g := range groups() {
		out = append(out, g.name, g.jid)
	}
	out = append(out, "Retreat updates", "Daily Peaks", broadcastJID, channelJID)

	db, err := sql.Open("sqlite", "file:"+filepath.Join(w.SnapshotDir, "ChatStorage.sqlite")+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT ZTEXT FROM ZWAMESSAGE WHERE ZTEXT IS NOT NULL UNION SELECT ZTITLE FROM ZWAMEDIAITEM WHERE ZTITLE IS NOT NULL
		UNION SELECT ZLASTMESSAGETEXT FROM ZWACHATSESSION WHERE ZLASTMESSAGETEXT IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	st, err := drafts.Load(w.StateFile)
	if err != nil {
		return nil, err
	}
	for name, text := range st.Templates {
		out = append(out, name, text)
	}
	for name, c := range st.Campaigns {
		out = append(out, name, c.Text)
	}
	for _, d := range st.Drafts {
		out = append(out, d.Text, d.Chat)
	}
	for _, s := range st.Suggestions {
		out = append(out, s.Text, s.Why)
	}
	return out, nil
}
