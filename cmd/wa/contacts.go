package main

// wa contacts: one row per direct chat with a person, for a People sheet or
// CRM of your own: who, when you last wrote to each other, who wrote
// last, who owes whom an answer, whether you marked it done, and how many
// messages each side wrote in 90 days. It reads the snapshot and the state
// file and writes nothing unless --out names a file; it prints names and
// numbers, so it is for the person's own sheet and is never an MCP tool.

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/baditaflorin/whatsapp-local/internal/drafts"
	"github.com/baditaflorin/whatsapp-local/internal/store"
)

func init() {
	commands["contacts"] = command{
		usage: "  wa contacts [--csv | --json] [--since D] [--limit N] [--out FILE]\n" +
			"                                  one row per direct chat: last contact, who wrote\n" +
			"                                  last, who owes whom, messages in 90 days. It\n" +
			"                                  prints names and numbers, for your own sheet:\n" +
			"                                  --out writes a 0600 file outside any git repository\n",
		run: runContacts,
	}
}

// contactsWindow is how far back the message counts reach.
const contactsWindow = 90 * 24 * time.Hour

// contactsNow is the clock of wa contacts; tests replace it.
var contactsNow = time.Now

// contactRow is one person you have a direct chat with.
type contactRow struct {
	Name           string `json:"name"`
	Phone          string `json:"phone"`        // digits only, with the country code; empty when unknown
	LastContact    string `json:"last_contact"` // RFC 3339, UTC: the last message either of you wrote
	LastFrom       string `json:"last_from"`    // "you" or "them"
	DaysQuiet      int    `json:"days_quiet"`   // whole days since that message
	Owes           string `json:"owes"`         // "you": they wrote last; "them": you wrote last
	Done           bool   `json:"done"`         // marked done or snoozed in wa, and the mark still holds
	WrittenYou90d  int64  `json:"written_you_90d"`
	WrittenThem90d int64  `json:"written_them_90d"`
}

// contactsOneCell keeps a name on one cell of the text table.
var contactsOneCell = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")

var contactsHeader = []string{"name", "phone", "last_contact", "last_from", "days_quiet", "owes", "done", "written_you_90d", "written_them_90d"}

func runContacts(ctx context.Context, w io.Writer, s *store.Store, dir string, pos []string, o opts, since, until time.Time) error {
	switch {
	case len(pos) != 0 || o.until != "":
		return fmt.Errorf("%w: wa contacts [--csv | --json] [--since D] [--limit N] [--out FILE]", errUsage)
	case o.json && o.csv:
		return fmt.Errorf("%w: --json or --csv, not both", errUsage)
	case o.limit < 0:
		return fmt.Errorf("%w: --limit is a positive number", errUsage)
	}
	var outPath string
	if o.out != "" {
		var err error
		if outPath, err = contactsOutPath(o.out); err != nil {
			return err
		}
	}
	st, err := drafts.Load(drafts.DefaultPath())
	if err != nil {
		return err
	}
	now := contactsNow()
	rows, err := gatherContacts(ctx, s, st, since, now)
	if err != nil {
		return err
	}
	if o.limit > 0 && len(rows) > o.limit {
		rows = rows[:o.limit]
	}
	if outPath != "" {
		var b bytes.Buffer
		if o.json {
			err = writeJSON(&b, rows)
		} else {
			err = writeContactsCSV(&b, rows)
		}
		if err != nil {
			return err
		}
		if err := writeContactsFile(outPath, b.Bytes()); err != nil {
			return contactsOutError(outPath, err)
		}
		n := fmt.Sprintf("%d rows", len(rows))
		if len(rows) == 1 {
			n = "1 row"
		}
		fmt.Fprintf(w, "wrote %s to %s\n", n, filepath.Base(outPath))
		return nil
	}
	switch {
	case o.json:
		return writeJSON(w, rows)
	case o.csv:
		return writeContactsCSV(w, rows)
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "no direct chat with a written message")
		return nil
	}
	return table(w, []string{"LAST", "FROM", "QUIET", "OWES", "DONE", "YOU 90D", "THEM 90D", "NAME", "PHONE"}, len(rows), func(i int) []string {
		r := rows[i]
		done := ""
		if r.Done {
			done = "done"
		}
		return []string{r.LastContact[:10], r.LastFrom, fmt.Sprintf("%dd", r.DaysQuiet), r.Owes, done,
			itoa(r.WrittenYou90d), itoa(r.WrittenThem90d), contactsOneCell.Replace(r.Name), r.Phone}
	})
}

// gatherContacts is a row per person you have a direct chat with, newest
// last contact first. Who wrote last comes from Waiting, asked once for each
// side, so the rules are those of wa owe and wa followup; a person with a
// chat under their @lid and one under their number is one row, the newer
// message deciding. since leaves out people whose last message is older.
func gatherContacts(ctx context.Context, s *store.Store, st *drafts.State, since, now time.Time) ([]contactRow, error) {
	counts, err := s.WrittenCounts(ctx, now.Add(-contactsWindow))
	if err != nil {
		return nil, err
	}
	type person struct {
		jid, name, phone string
		last             time.Time
		fromMe           bool
	}
	people := map[string]*person{}
	var order []string
	// Theirs first: when two chats of one person have a last message at the
	// same moment, they wrote last.
	for _, fromMe := range []bool{false, true} {
		ws, err := s.Waiting(ctx, store.WaitFilter{FromMe: fromMe, Since: since})
		if err != nil {
			return nil, err
		}
		for _, x := range ws {
			if x.Last.Time == nil {
				continue
			}
			jid := s.Canon(ctx, x.Chat.JID)
			p := people[jid]
			if p == nil {
				p = &person{jid: jid}
				people[jid] = p
				order = append(order, jid)
			}
			if p.name == "" {
				p.name = x.Chat.Name
			}
			if p.phone == "" {
				p.phone = strings.TrimPrefix(x.Phone, "+")
			}
			if p.last.IsZero() || x.Last.Time.After(p.last) {
				p.last, p.fromMe = *x.Last.Time, fromMe
			}
		}
	}
	rows := make([]contactRow, 0, len(order))
	sort.SliceStable(order, func(i, j int) bool {
		a, b := people[order[i]], people[order[j]]
		switch {
		case !a.last.Equal(b.last):
			return a.last.After(b.last)
		case !strings.EqualFold(a.name, b.name):
			return strings.ToLower(a.name) < strings.ToLower(b.name)
		}
		return a.jid < b.jid
	})
	for _, jid := range order {
		p := people[jid]
		last := p.last
		from, owes := "them", "you"
		if p.fromMe {
			from, owes = "you", "them"
		}
		rows = append(rows, contactRow{
			Name: p.name, Phone: p.phone, LastContact: last.UTC().Format(time.RFC3339), LastFrom: from,
			DaysQuiet: daysSince(&last, now), Owes: owes, Done: st.Hidden(jid, &last, now),
			WrittenYou90d: counts[jid].Mine, WrittenThem90d: counts[jid].Theirs,
		})
	}
	return rows, nil
}

// writeContactsCSV writes the header and one line per row. A cell that a
// spreadsheet would read as a formula is made text first.
func writeContactsCSV(w io.Writer, rows []contactRow) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(contactsHeader); err != nil {
		return err
	}
	for _, r := range rows {
		rec := []string{r.Name, r.Phone, r.LastContact, r.LastFrom, itoa(int64(r.DaysQuiet)), r.Owes,
			fmt.Sprint(r.Done), itoa(r.WrittenYou90d), itoa(r.WrittenThem90d)}
		for i := range rec {
			rec[i] = contactsCell(rec[i])
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// contactsCell is a cell a spreadsheet shows as written. One that starts with =,
// +, -, @, a tab or a carriage return would be run as a formula, which a
// contact's name can abuse (spreadsheet formula injection), so it gets a
// single quote in front.
func contactsCell(s string) string {
	if s != "" && strings.IndexByte("=+-@\t\r", s[0]) >= 0 {
		return "'" + s
	}
	return s
}

// contactsOutPath is where --out writes, as an absolute path, or why it may
// not: not inside any git work tree (so a list of names and numbers cannot
// be committed by accident) and not over something that is not a regular
// file. It touches nothing.
func contactsOutPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: --out %v", errUsage, err)
	}
	base := filepath.Base(abs)
	if strings.HasSuffix(path, string(filepath.Separator)) || base == "." || base == string(filepath.Separator) {
		return "", fmt.Errorf("%w: --out names a file, not a folder", errUsage)
	}
	switch fi, err := os.Lstat(abs); {
	case err == nil && !fi.Mode().IsRegular():
		return "", fmt.Errorf("--out %s exists and is not a regular file: wa writes only a plain file", base)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", contactsOutError(abs, err)
	}
	if repo := contactsGitTree(filepath.Dir(abs)); repo != "" {
		return "", fmt.Errorf("--out %s would be inside a git work tree: the rows are names and numbers and must not be committed. Write to a folder outside every repository, for example ~/Documents/whatsapp-contacts/", base)
	}
	return abs, nil
}

// contactsGitTree is the nearest folder, dir or above it, that holds a .git (a
// folder, or the file a linked work tree has), or "". Links on the way are
// followed, so a path that goes through a link into a repository is found;
// folders that do not exist yet count by their place.
func contactsGitTree(dir string) string {
	dir = contactsResolve(dir)
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// contactsResolve is p with the links of its existing part resolved: the
// longest existing prefix is resolved, the folders still to be made follow.
func contactsResolve(p string) string {
	rest := ""
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, rest)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// Seams of writeContactsFile; tests make them fail.
var (
	contactsRename    = os.Rename
	contactsWriteTemp = func(f *os.File, b []byte) (int, error) { return f.Write(b) }
)

// writeContactsFile writes data to path, mode 0600, through a temporary file
// in the same folder and one rename, so the file is either what it was or
// all of the new rows, never half. Missing folders are made 0700. A failure
// leaves no temporary file behind.
func writeContactsFile(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".wa-contacts-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp.Name())
		}
	}()
	if err = tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err = contactsWriteTemp(tmp, data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return contactsRename(tmp.Name(), path)
}

// contactsOutError is err without the path the system put in it: only the file's
// base name is shown.
func contactsOutError(path string, err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("--out %s: %v", filepath.Base(path), err)
}
