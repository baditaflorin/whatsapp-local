// Package store answers questions about a WhatsApp snapshot: chats, groups,
// members, people and messages. It opens the copies read-only and works
// with whichever optional columns this WhatsApp version has.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/snapshot"
)

// appleEpoch is 2001-01-01T00:00:00Z, the zero of WhatsApp's timestamps.
const appleEpoch = 978307200

// Kind is what a JID names.
type Kind string

const (
	KindGroup     Kind = "group"
	KindPerson    Kind = "person"
	KindBroadcast Kind = "broadcast"
	KindChannel   Kind = "channel"
	KindStatus    Kind = "status" // someone's status updates, not a chat
	KindOther     Kind = "other"
)

// KindOf classifies a JID by its suffix.
func KindOf(jid string) Kind {
	switch {
	case strings.HasSuffix(jid, "@g.us"):
		return KindGroup
	case strings.HasSuffix(jid, "@s.whatsapp.net"), strings.HasSuffix(jid, "@lid"):
		return KindPerson
	case strings.HasSuffix(jid, "@broadcast"):
		return KindBroadcast
	case strings.HasSuffix(jid, "@newsletter"):
		return KindChannel
	case strings.HasSuffix(jid, "@status"), strings.HasSuffix(jid, "@lid.status"):
		return KindStatus
	}
	return KindOther
}

// Phone is the international number of a phone JID, or "".
func Phone(jid string) string {
	if n, ok := strings.CutSuffix(jid, "@s.whatsapp.net"); ok && n != "" {
		return "+" + n
	}
	return ""
}

// Store is an open snapshot.
type Store struct {
	db       *sql.DB
	conn     *sql.Conn
	cols     map[string]map[string]bool // "main.ZWAMESSAGE" -> column set
	attached []string                   // schemas: main, then c and l when present
	me       string                     // your own canonical JID, when it can be told
}

// ErrNoSnapshot means wa-snapshot has not written a copy yet.
var ErrNoSnapshot = errors.New("no snapshot yet: run `wa refresh`")

// Open opens the snapshot in dir.
func Open(ctx context.Context, dir string) (*Store, error) {
	main := filepath.Join(dir, "ChatStorage.sqlite")
	if _, err := os.Stat(main); errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoSnapshot
	}
	db, err := sql.Open("sqlite", snapshot.ReadOnlyDSN(main, true))
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db, conn: conn, cols: map[string]map[string]bool{}}
	if err := s.init(ctx, dir); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the snapshot.
func (s *Store) Close() error {
	if s.conn != nil {
		s.conn.Close()
	}
	return s.db.Close()
}

func (s *Store) init(ctx context.Context, dir string) error {
	if _, err := s.conn.ExecContext(ctx, "PRAGMA temp_store = MEMORY"); err != nil {
		return err
	}
	s.attached = []string{"main"}
	// c: the address book. l: LID.sqlite, whose ZWAZACCOUNT maps the @lid
	// ids of people outside the address book to their numbers.
	for _, a := range []struct{ file, schema string }{{"ContactsV2.sqlite", "c"}, {"LID.sqlite", "l"}} {
		path := filepath.Join(dir, a.file)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		if _, err := s.conn.ExecContext(ctx, "ATTACH DATABASE ? AS "+a.schema, snapshot.ReadOnlyDSN(path, true)); err != nil {
			return fmt.Errorf("attach %s: %w", a.file, err)
		}
		s.attached = append(s.attached, a.schema)
	}
	for _, schema := range s.attached {
		tables, err := s.strings(ctx, "SELECT name FROM "+schema+".sqlite_master WHERE type = 'table'")
		if err != nil {
			return err
		}
		for _, t := range tables {
			cs, err := s.strings(ctx, "SELECT name FROM pragma_table_info(?, ?)", t, schema)
			if err != nil {
				return err
			}
			set := map[string]bool{}
			for _, c := range cs {
				set[c] = true
			}
			s.cols[schema+"."+t] = set
		}
	}
	if !s.has("main.ZWACHATSESSION", "ZCONTACTJID") {
		return errors.New("ChatStorage.sqlite has no ZWACHATSESSION.ZCONTACTJID: unknown WhatsApp schema, look with `wa schema`")
	}
	if err := s.buildNames(ctx); err != nil {
		return fmt.Errorf("names: %w", err)
	}
	if err := s.findMe(ctx); err != nil {
		return fmt.Errorf("me: %w", err)
	}
	// From here on nothing may write, not even to temp tables.
	_, err := s.conn.ExecContext(ctx, "PRAGMA query_only = 1")
	return err
}

func (s *Store) has(table, col string) bool { return s.cols[table][col] }

// col is alias.col when the column exists, else NULL.
func (s *Store) col(alias, table, col string) string {
	if s.has(table, col) {
		return alias + "." + col
	}
	return "NULL"
}

// buildNames fills three temp tables. lid2pn maps an @lid id to the phone
// JID of the same person, from the address book and LID.sqlite: WhatsApp
// names most group members by lid, not by number. alias maps both ids of a
// person to the phone JID, their canonical id. names holds the best display
// name of every JID, address book first, then chat titles, then names
// people chose for themselves, under both ids of a person.
func (s *Store) buildNames(ctx context.Context) error {
	stmts := []string{
		"CREATE TEMP TABLE lid2pn (lid TEXT PRIMARY KEY, pn TEXT) WITHOUT ROWID",
		"CREATE TEMP TABLE alias (alias TEXT PRIMARY KEY, canon TEXT) WITHOUT ROWID",
		"CREATE TEMP TABLE name_src (jid TEXT, name TEXT, prio INT)",
	}
	if s.has("c.ZWAADDRESSBOOKCONTACT", "ZLID") && s.has("c.ZWAADDRESSBOOKCONTACT", "ZWHATSAPPID") {
		stmts = append(stmts, `INSERT OR IGNORE INTO lid2pn SELECT ZLID, ZWHATSAPPID FROM c.ZWAADDRESSBOOKCONTACT
			WHERE ZLID LIKE '%@lid' AND ZWHATSAPPID LIKE '%@s.whatsapp.net'`)
	}
	if s.has("l.ZWAZACCOUNT", "ZIDENTIFIER") && s.has("l.ZWAZACCOUNT", "ZPHONENUMBER") {
		stmts = append(stmts, `INSERT OR IGNORE INTO lid2pn SELECT ZIDENTIFIER, ZPHONENUMBER || '@s.whatsapp.net' FROM l.ZWAZACCOUNT
			WHERE ZIDENTIFIER LIKE '%@lid' AND ZPHONENUMBER GLOB '[0-9]*' AND ZPHONENUMBER NOT GLOB '*[^0-9]*'`)
	}
	stmts = append(stmts,
		"CREATE INDEX temp.lid2pn_pn ON lid2pn (pn)",
		"INSERT OR IGNORE INTO alias SELECT lid, pn FROM lid2pn",
		"INSERT OR IGNORE INTO alias SELECT pn, pn FROM lid2pn",
		"CREATE INDEX temp.alias_canon ON alias (canon)")
	add := func(table, jidCol, nameCol string, prio int, extra string) {
		if !s.has(table, jidCol) || !s.has(table, nameCol) {
			return
		}
		stmts = append(stmts, fmt.Sprintf(
			"INSERT INTO name_src SELECT %s, %s, %d FROM %s WHERE %s IS NOT NULL AND trim(%s) <> '' AND %s NOT LIKE '%%∙%%' %s",
			jidCol, nameCol, prio, table, jidCol, nameCol, nameCol, extra))
	}
	add("c.ZWAADDRESSBOOKCONTACT", "ZWHATSAPPID", "ZFULLNAME", 1, "")
	add("c.ZWAADDRESSBOOKCONTACT", "ZLID", "ZFULLNAME", 1, "")
	add("main.ZWACHATSESSION", "ZCONTACTJID", "ZPARTNERNAME", 2, "AND ZCONTACTJID NOT LIKE '%@g.us'")
	add("main.ZWAGROUPMEMBER", "ZMEMBERJID", "ZCONTACTNAME", 3, "")
	add("main.ZWAPROFILEPUSHNAME", "ZJID", "ZPUSHNAME", 4, "")
	add("l.ZWAZACCOUNT", "ZIDENTIFIER", "ZUSERNAME", 5, "")
	// Not names in WhatsApp 26.45, so never read: ZWAGROUPMEMBER.ZFIRSTNAME
	// and ZWAMESSAGE.ZPUSHNAME are small base64 blobs ("+IAE="), and
	// l.ZWAZACCOUNT.ZDISPLAYNAME is a masked number ("+40∙∙∙∙∙∙∙12"). The
	// NOT LIKE above drops masked numbers from any source.
	stmts = append(stmts,
		`CREATE TEMP TABLE names AS SELECT jid, name FROM (
			SELECT jid, trim(name) AS name, row_number() OVER (PARTITION BY jid ORDER BY prio) AS rn FROM (
				SELECT jid, name, prio FROM name_src
				UNION ALL SELECT a.canon, n.name, n.prio FROM name_src n JOIN alias a ON a.alias = n.jid
				UNION ALL SELECT l.lid, n.name, n.prio FROM name_src n JOIN lid2pn l ON l.pn = n.jid
			)
		) WHERE rn = 1`,
		"CREATE UNIQUE INDEX temp.names_jid ON names (jid)",
		"DROP TABLE name_src")
	for _, q := range stmts {
		if _, err := s.conn.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	return nil
}

// findMe tells your own JID apart: WhatsApp lists you as a member of your
// groups, but the snapshot does not say which member is you. You are the one
// person in (nearly) every group you have written in.
func (s *Store) findMe(ctx context.Context) error {
	if !s.has("main.ZWAMESSAGE", "ZISFROMME") || !s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") || !s.has("main.ZWAGROUPMEMBER", "ZISACTIVE") {
		return nil
	}
	rows, err := s.conn.QueryContext(ctx, `WITH g AS (
			SELECT DISTINCT m.ZCHATSESSION AS chat FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION
			WHERE m.ZISFROMME = 1 AND cs.ZCONTACTJID LIKE '%@g.us')
		SELECT coalesce(a.canon, gm.ZMEMBERJID), count(DISTINCT gm.ZCHATSESSION), (SELECT count(*) FROM g)
		FROM ZWAGROUPMEMBER gm JOIN g ON g.chat = gm.ZCHATSESSION LEFT JOIN alias a ON a.alias = gm.ZMEMBERJID
		WHERE gm.ZISACTIVE = 1 GROUP BY 1 ORDER BY 2 DESC LIMIT 2`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var jids []string
	var counts []int64
	var total int64
	for rows.Next() {
		var jid string
		var n int64
		if err := rows.Scan(&jid, &n, &total); err != nil {
			return err
		}
		jids, counts = append(jids, jid), append(counts, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	switch {
	case len(jids) == 0 || total < 3 || counts[0]*10 < total*9:
	case len(jids) == 2 && counts[1]*2 > total:
	default:
		s.me = jids[0]
	}
	return nil
}

// Me is your own phone JID (or lid), or "" when the snapshot does not show it.
func (s *Store) Me() string { return s.me }

func (s *Store) strings(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := s.conn.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Chat is one conversation.
type Chat struct {
	ID          int64      `json:"-"`
	JID         string     `json:"jid"`
	Name        string     `json:"name"`
	Kind        Kind       `json:"kind"`
	LastMessage *time.Time `json:"last_message,omitempty"`
	Messages    int64      `json:"messages"`
	Members     int64      `json:"members,omitempty"`
	Created     *time.Time `json:"created,omitempty"`
	Archived    bool       `json:"archived,omitempty"`
	// Unread is WhatsApp's unread count; below zero when you marked the
	// chat unread yourself.
	Unread int64 `json:"unread,omitempty"`
	// LastText is the preview WhatsApp shows under the chat's name.
	LastText string `json:"last_text,omitempty"`
}

// ChatFilter narrows Chats.
type ChatFilter struct {
	Kind   Kind   // "" is every kind
	Query  string // substring of the name or JID
	Since  time.Time
	Unread bool // only chats with unread messages or marked unread
	Limit  int
}

// Chats lists conversations, most recent first.
func (s *Store) Chats(ctx context.Context, f ChatFilter) ([]Chat, error) {
	const t = "main.ZWACHATSESSION"
	created := "NULL"
	join := ""
	if s.has(t, "ZGROUPINFO") && s.has("main.ZWAGROUPINFO", "ZCREATIONDATE") {
		created = "gi.ZCREATIONDATE"
		join = "LEFT JOIN ZWAGROUPINFO gi ON gi.Z_PK = cs.ZGROUPINFO"
	}
	members := "0"
	if s.has("main.ZWAGROUPMEMBER", "ZCHATSESSION") {
		active := ""
		if s.has("main.ZWAGROUPMEMBER", "ZISACTIVE") {
			active = "AND gm.ZISACTIVE = 1"
		}
		members = "(SELECT count(*) FROM ZWAGROUPMEMBER gm WHERE gm.ZCHATSESSION = cs.Z_PK " + active + ")"
	}
	msgs := "0"
	if s.has("main.ZWAMESSAGE", "ZCHATSESSION") {
		msgs = "(SELECT count(*) FROM ZWAMESSAGE m WHERE m.ZCHATSESSION = cs.Z_PK)"
	}
	partner := s.col("cs", t, "ZPARTNERNAME")
	// A group is named by its subject, kept in the chat session; a person
	// by the best name temp.names has for them.
	name := fmt.Sprintf("CASE WHEN cs.ZCONTACTJID LIKE '%%@g.us' THEN coalesce(%s, '') ELSE coalesce(n.name, %s, '') END", partner, partner)
	q := fmt.Sprintf(`SELECT cs.Z_PK, cs.ZCONTACTJID, %s, %s, %s, %s, %s, coalesce(%s, 0), coalesce(%s, 0), coalesce(%s, '')
		FROM ZWACHATSESSION cs
		LEFT JOIN names n ON n.jid = cs.ZCONTACTJID
		%s
		WHERE cs.ZCONTACTJID IS NOT NULL`,
		name, s.col("cs", t, "ZLASTMESSAGEDATE"), msgs, members, created, s.col("cs", t, "ZARCHIVED"),
		s.col("cs", t, "ZUNREADCOUNT"), s.col("cs", t, "ZLASTMESSAGETEXT"), join)
	var args []any
	if f.Unread {
		if !s.has(t, "ZUNREADCOUNT") {
			return nil, errors.New("this snapshot has no unread counts (ZWACHATSESSION.ZUNREADCOUNT)")
		}
		q += " AND coalesce(cs.ZUNREADCOUNT, 0) <> 0"
	}
	if f.Query != "" {
		q += ` AND (coalesce(n.name, '') LIKE ? ESCAPE '\' OR ` + s.col("cs", t, "ZPARTNERNAME") + ` LIKE ? ESCAPE '\' OR cs.ZCONTACTJID LIKE ? ESCAPE '\')`
		like := likeArg(f.Query)
		args = append(args, like, like, like)
	}
	if !f.Since.IsZero() && s.has(t, "ZLASTMESSAGEDATE") {
		q += " AND cs.ZLASTMESSAGEDATE >= ?"
		args = append(args, toApple(f.Since))
	}
	q += " ORDER BY 4 DESC NULLS LAST"
	rows, err := s.conn.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Chat
	for rows.Next() {
		var c Chat
		var last, created sql.NullFloat64
		var archived sql.NullInt64
		if err := rows.Scan(&c.ID, &c.JID, &c.Name, &last, &c.Messages, &c.Members, &created, &archived, &c.Unread, &c.LastText); err != nil {
			return nil, err
		}
		c.Kind = KindOf(c.JID)
		if f.Kind != "" && c.Kind != f.Kind {
			continue
		}
		c.LastMessage, c.Created = fromApple(last), fromApple(created)
		c.Archived = archived.Int64 != 0
		if c.Kind != KindGroup {
			c.Members = 0
		}
		out = append(out, c)
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out, rows.Err()
}

// AmbiguousError lists the chats a name matched.
type AmbiguousError struct {
	Query   string
	Matches []Chat
}

func (e *AmbiguousError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%q matches %d chats, give more of the name or the JID:", e.Query, len(e.Matches))
	for i, c := range e.Matches {
		if i == 15 {
			fmt.Fprintf(&b, "\n  ... and %d more", len(e.Matches)-i)
			break
		}
		fmt.Fprintf(&b, "\n  %s  %s (%s)", c.JID, c.Name, c.Kind)
	}
	return b.String()
}

// FindChat resolves a JID, an exact name or a unique part of a name.
func (s *Store) FindChat(ctx context.Context, query string, kind Kind) (Chat, error) {
	if strings.HasSuffix(query, "@s.whatsapp.net") || strings.HasSuffix(query, "@lid") {
		return s.personChat(ctx, query, kind)
	}
	all, err := s.Chats(ctx, ChatFilter{Kind: kind, Query: query})
	if err != nil {
		return Chat{}, err
	}
	var exact []Chat
	for _, c := range all {
		if c.JID == query {
			return c, nil
		}
		if strings.EqualFold(c.Name, query) {
			exact = append(exact, c)
		}
	}
	switch {
	case len(exact) == 1:
		return exact[0], nil
	case len(all) == 1:
		return all[0], nil
	case len(all) == 0:
		return Chat{}, fmt.Errorf("no chat matches %q", query)
	case len(exact) > 1:
		return Chat{}, &AmbiguousError{Query: query, Matches: exact}
	}
	return Chat{}, &AmbiguousError{Query: query, Matches: all}
}

// personChat finds the chat of the person with this address. wa lists people
// by their number, but WhatsApp may keep the chat under their @lid id, or the
// other way round. A full address is never matched in part: one number can be
// the end of another.
func (s *Store) personChat(ctx context.Context, jid string, kind Kind) (Chat, error) {
	same, err := s.samePersonChats(ctx, jid)
	if err != nil {
		return Chat{}, err
	}
	var found *Chat
	for i, c := range same {
		if kind != "" && c.Kind != kind {
			continue
		}
		if c.JID == jid {
			return c, nil
		}
		if found == nil {
			found = &same[i]
		}
	}
	if found == nil {
		return Chat{}, fmt.Errorf("no chat matches %q", jid)
	}
	return *found, nil
}

// Member is one participant of a group.
type Member struct {
	JID    string `json:"jid"`
	Name   string `json:"name"`
	Phone  string `json:"phone,omitempty"`
	Admin  bool   `json:"admin,omitempty"`
	Active bool   `json:"active"`
	Me     bool   `json:"me,omitempty"`
}

// Members lists a group's participants; former ones only when all is set.
func (s *Store) Members(ctx context.Context, chat Chat, all bool) ([]Member, error) {
	const t = "main.ZWAGROUPMEMBER"
	if !s.has(t, "ZMEMBERJID") || !s.has(t, "ZCHATSESSION") {
		return nil, errors.New("this snapshot has no ZWAGROUPMEMBER table")
	}
	q := fmt.Sprintf(`SELECT gm.ZMEMBERJID, coalesce(n.name, nc.name, ''), coalesce(a.canon, gm.ZMEMBERJID),
			coalesce(%s, 0), coalesce(%s, 1)
		FROM ZWAGROUPMEMBER gm
		LEFT JOIN names n ON n.jid = gm.ZMEMBERJID
		LEFT JOIN alias a ON a.alias = gm.ZMEMBERJID
		LEFT JOIN names nc ON nc.jid = a.canon
		WHERE gm.ZCHATSESSION = ?`, s.col("gm", t, "ZISADMIN"), s.col("gm", t, "ZISACTIVE"))
	rows, err := s.conn.QueryContext(ctx, q, chat.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		var canon string
		var admin, active int64
		if err := rows.Scan(&m.JID, &m.Name, &canon, &admin, &active); err != nil {
			return nil, err
		}
		m.Admin, m.Active, m.Phone, m.Me = admin != 0, active != 0, Phone(canon), s.me != "" && canon == s.me
		if !m.Active && !all {
			continue
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Admin != out[j].Admin {
			return out[i].Admin
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, rows.Err()
}

// Person is someone the snapshot knows, under one id even when WhatsApp
// uses both their phone JID and their @lid.
type Person struct {
	JID          string     `json:"jid"`
	LID          string     `json:"lid,omitempty"`
	Name         string     `json:"name"`
	Phone        string     `json:"phone,omitempty"`
	CommonGroups int64      `json:"common_groups"`
	LastDirect   *time.Time `json:"last_direct_message,omitempty"`
}

// People lists everyone but you who is in a group with you, has a chat with
// you or has a name, most shared groups first. query matches the name, the number
// or either JID.
func (s *Store) People(ctx context.Context, query string, limit int) ([]Person, error) {
	const person = "(%[1]s LIKE '%%@s.whatsapp.net' OR %[1]s LIKE '%%@lid')"
	members := "SELECT NULL AS canon, NULL AS chat WHERE 0"
	if s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") && s.has("main.ZWAGROUPMEMBER", "ZCHATSESSION") {
		active := ""
		if s.has("main.ZWAGROUPMEMBER", "ZISACTIVE") {
			active = "AND gm.ZISACTIVE = 1"
		}
		members = fmt.Sprintf(`SELECT coalesce(a.canon, gm.ZMEMBERJID) AS canon, gm.ZCHATSESSION AS chat
			FROM ZWAGROUPMEMBER gm LEFT JOIN alias a ON a.alias = gm.ZMEMBERJID
			WHERE `+person+` %s`, "gm.ZMEMBERJID", active)
	}
	dWhere, kWhere := fmt.Sprintf(person, "cs.ZCONTACTJID"), fmt.Sprintf(person, "n.jid")
	q := fmt.Sprintf(`WITH m AS (%s),
		g AS (SELECT canon, count(DISTINCT chat) AS groups FROM m GROUP BY canon),
		d AS (SELECT coalesce(a.canon, cs.ZCONTACTJID) AS canon, max(%s) AS last
			FROM ZWACHATSESSION cs LEFT JOIN alias a ON a.alias = cs.ZCONTACTJID
			WHERE %s GROUP BY 1),
		k AS (SELECT coalesce(a.canon, n.jid) AS canon FROM names n LEFT JOIN alias a ON a.alias = n.jid WHERE %s),
		p AS (SELECT canon FROM g UNION SELECT canon FROM d UNION SELECT canon FROM k),
		q AS (SELECT canon, (SELECT lid FROM lid2pn WHERE pn = p.canon LIMIT 1) AS lid FROM p)
		SELECT q.canon, coalesce(q.lid, ''), coalesce(n1.name, n2.name, ''), coalesce(g.groups, 0), d.last
		FROM q
		LEFT JOIN g ON g.canon = q.canon
		LEFT JOIN d ON d.canon = q.canon
		LEFT JOIN names n1 ON n1.jid = q.canon
		LEFT JOIN names n2 ON n2.jid = q.lid
		WHERE q.canon <> ?`, members, s.col("cs", "main.ZWACHATSESSION", "ZLASTMESSAGEDATE"), dWhere, kWhere)
	args := []any{s.me}
	if query != "" {
		q += ` AND (coalesce(n1.name, n2.name, '') LIKE ? ESCAPE '\' OR q.canon LIKE ? ESCAPE '\' OR q.lid LIKE ? ESCAPE '\')`
		like := likeArg(strings.TrimPrefix(query, "+"))
		args = append(args, like, like, like)
	}
	q += " ORDER BY 4 DESC, 5 DESC NULLS LAST, 3"
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := s.conn.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		var p Person
		var last sql.NullFloat64
		if err := rows.Scan(&p.JID, &p.LID, &p.Name, &p.CommonGroups, &last); err != nil {
			return nil, err
		}
		p.Phone, p.LastDirect = Phone(p.JID), fromApple(last)
		out = append(out, p)
	}
	return out, rows.Err()
}

// GroupsOf lists the groups a person is an active member of, under their
// phone JID or their @lid.
func (s *Store) GroupsOf(ctx context.Context, jid string) ([]Chat, error) {
	if !s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") {
		return nil, nil
	}
	active := ""
	if s.has("main.ZWAGROUPMEMBER", "ZISACTIVE") {
		active = "AND gm.ZISACTIVE = 1"
	}
	ids, err := s.strings(ctx, `SELECT DISTINCT cs.ZCONTACTJID FROM ZWAGROUPMEMBER gm
		JOIN ZWACHATSESSION cs ON cs.Z_PK = gm.ZCHATSESSION
		WHERE (gm.ZMEMBERJID = ?1 OR gm.ZMEMBERJID IN (SELECT alias FROM alias WHERE canon = ?1)) `+active, jid)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	all, err := s.Chats(ctx, ChatFilter{Kind: KindGroup})
	if err != nil {
		return nil, err
	}
	var out []Chat
	for _, c := range all {
		if want[c.JID] {
			out = append(out, c)
		}
	}
	return out, nil
}

// Message is one message.
type Message struct {
	ID        int64      `json:"-"` // the row in ZWAMESSAGE
	Time      *time.Time `json:"time"`
	Chat      string     `json:"chat"`
	ChatJID   string     `json:"chat_jid"`
	FromMe    bool       `json:"from_me"`
	Sender    string     `json:"sender"`
	SenderJID string     `json:"sender_jid,omitempty"`
	Text      string     `json:"text"`
	// Caption is the text attached to the message's media: what was
	// written under a photo or video, or the title of a link preview.
	Caption string `json:"caption,omitempty"`
	Type    int64  `json:"type"`
}

// MessageFilter narrows Messages.
type MessageFilter struct {
	ChatID int64   // 0 is every chat
	IDs    []int64 // when set, only these messages
	Text   string  // substring
	Since  time.Time
	Until  time.Time
	Limit  int
}

// Messages returns the newest matching messages in time order.
func (s *Store) Messages(ctx context.Context, f MessageFilter) ([]Message, error) {
	const t = "main.ZWAMESSAGE"
	if !s.has(t, "ZCHATSESSION") {
		return nil, errors.New("this snapshot has no ZWAMESSAGE table")
	}
	member, join := "NULL", ""
	if s.has(t, "ZGROUPMEMBER") && s.has("main.ZWAGROUPMEMBER", "ZMEMBERJID") {
		member, join = "gm.ZMEMBERJID", "LEFT JOIN ZWAGROUPMEMBER gm ON gm.Z_PK = m.ZGROUPMEMBER"
	}
	// A photo's or video's caption is not in ZTEXT but in its media item.
	caption := "NULL"
	if s.has(t, "ZMEDIAITEM") && s.has("main.ZWAMEDIAITEM", "ZTITLE") {
		caption = "mi.ZTITLE"
		join += " LEFT JOIN ZWAMEDIAITEM mi ON mi.Z_PK = m.ZMEDIAITEM"
	}
	text := s.col("m", t, "ZTEXT")
	q := fmt.Sprintf(`SELECT m.Z_PK, %s, cs.ZCONTACTJID, coalesce(%s, ''), coalesce(%s, 0), %s, %s, coalesce(%s, ''), coalesce(%s, ''), coalesce(%s, 0)
		FROM ZWAMESSAGE m JOIN ZWACHATSESSION cs ON cs.Z_PK = m.ZCHATSESSION %s WHERE 1 = 1`,
		s.col("m", t, "ZMESSAGEDATE"), s.col("cs", "main.ZWACHATSESSION", "ZPARTNERNAME"),
		s.col("m", t, "ZISFROMME"), member, s.col("m", t, "ZFROMJID"), text, caption,
		s.col("m", t, "ZMESSAGETYPE"), join)
	var args []any
	if f.ChatID != 0 {
		q += " AND m.ZCHATSESSION = ?"
		args = append(args, f.ChatID)
	}
	if len(f.IDs) > 0 {
		q += " AND m.Z_PK IN (" + strings.TrimSuffix(strings.Repeat("?,", len(f.IDs)), ",") + ")"
		for _, id := range f.IDs {
			args = append(args, id)
		}
	}
	if f.Text != "" {
		like := likeArg(f.Text)
		q += fmt.Sprintf(` AND (%s LIKE ? ESCAPE '\' OR %s LIKE ? ESCAPE '\')`, text, caption)
		args = append(args, like, like)
	}
	if !f.Since.IsZero() {
		q += " AND m.ZMESSAGEDATE >= ?"
		args = append(args, toApple(f.Since))
	}
	if !f.Until.IsZero() {
		q += " AND m.ZMESSAGEDATE < ?"
		args = append(args, toApple(f.Until))
	}
	q += " ORDER BY m.ZMESSAGEDATE DESC"
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	rows, err := s.conn.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	senders := map[string]bool{}
	for rows.Next() {
		var m Message
		var when sql.NullFloat64
		var fromMe int64
		var member, from sql.NullString
		if err := rows.Scan(&m.ID, &when, &m.ChatJID, &m.Chat, &fromMe, &member, &from, &m.Text, &m.Caption, &m.Type); err != nil {
			return nil, err
		}
		m.Time, m.FromMe = fromApple(when), fromMe != 0
		switch {
		case m.FromMe:
			m.Sender = "me"
		case KindOf(m.ChatJID) == KindGroup:
			m.SenderJID = member.String
		default:
			m.SenderJID = m.ChatJID
		}
		if m.SenderJID == "" && from.Valid && KindOf(from.String) == KindPerson {
			m.SenderJID = from.String
		}
		senders[m.SenderJID] = true
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	names, err := s.namesOf(ctx, senders)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Sender == "" {
			n := names[out[i].SenderJID]
			out[i].Sender = firstNonEmpty(n.name, Phone(n.canon), out[i].SenderJID)
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

type senderName struct{ name, canon string }

func (s *Store) namesOf(ctx context.Context, jids map[string]bool) (map[string]senderName, error) {
	out := map[string]senderName{}
	for jid := range jids {
		if jid == "" {
			continue
		}
		var n senderName
		err := s.conn.QueryRowContext(ctx, `SELECT coalesce((SELECT name FROM names WHERE jid = ?1), ''),
			coalesce((SELECT canon FROM alias WHERE alias = ?1), ?1)`, jid).Scan(&n.name, &n.canon)
		if err != nil {
			return nil, err
		}
		out[jid] = n
	}
	return out, nil
}

// Table is one table of the snapshot.
type Table struct {
	Name    string   `json:"name"`
	Rows    int64    `json:"rows"`
	Columns []string `json:"columns"`
}

// Schema lists the tables of both databases.
func (s *Store) Schema(ctx context.Context) ([]Table, error) {
	var names []string
	for n := range s.cols {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []Table
	for _, n := range names {
		t := Table{Name: n}
		for c := range s.cols[n] {
			t.Columns = append(t.Columns, c)
		}
		sort.Strings(t.Columns)
		schema, table, _ := strings.Cut(n, ".")
		if err := s.conn.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM %s."%s"`, schema, table)).Scan(&t.Rows); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// Query runs one read-only SELECT and returns the column names and rows.
func (s *Store) Query(ctx context.Context, q string) ([]string, [][]any, error) {
	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(q), ";"))
	head := ""
	if f := strings.Fields(trimmed); len(f) > 0 {
		head = strings.ToUpper(f[0])
	}
	if (head != "SELECT" && head != "WITH") || strings.Contains(trimmed, ";") {
		return nil, nil, errors.New("only one SELECT or WITH statement is allowed")
	}
	rows, err := s.conn.QueryContext(ctx, trimmed)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	var out [][]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = fmt.Sprintf("<%d bytes>", len(b))
			}
		}
		out = append(out, vals)
	}
	return cols, out, rows.Err()
}

func likeArg(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

func toApple(t time.Time) float64 { return float64(t.Unix() - appleEpoch) }

func fromApple(v sql.NullFloat64) *time.Time {
	if !v.Valid || v.Float64 == 0 {
		return nil
	}
	t := time.Unix(int64(v.Float64)+appleEpoch, 0).UTC()
	return &t
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
