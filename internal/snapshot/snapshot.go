// Package snapshot copies WhatsApp Desktop's SQLite databases into a private
// directory, one consistent copy per database, without ever writing to
// WhatsApp's own container.
package snapshot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // database/sql driver "sqlite"
)

const (
	// ManifestName is written after every successful run.
	ManifestName = "manifest.json"
	// ErrorName holds the last failure; a successful run removes it.
	ErrorName     = "last_error.json"
	formatVersion = 1
)

// ErrNoAccess means macOS refused to let this process read the container.
var ErrNoAccess = errors.New("no access to the WhatsApp container")

// DefaultOnly is what Run copies when Options.Only is empty: chats, groups
// and messages, the address book (with its LID-to-phone map), and LID.sqlite.
var DefaultOnly = []string{"ChatStorage.sqlite", "ContactsV2.sqlite", "LID.sqlite"}

// forbidden reports whether a database may hold the account's keys:
// Axolotl.sqlite has the end-to-end encryption keys and the *KeyValue
// stores hold settings and tokens. Run never copies them, whatever Only says.
func forbidden(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "axolotl") || strings.Contains(n, "key")
}

// Options says what to copy and where.
type Options struct {
	SourceDir string
	DestDir   string
	// Only lists database file names to copy; empty means DefaultOnly,
	// where a missing LID.sqlite or ContactsV2.sqlite is skipped.
	Only []string
}

// File describes one copied database.
type File struct {
	Name           string    `json:"name"`
	Bytes          int64     `json:"bytes"`
	SourceBytes    int64     `json:"source_bytes"`
	SourceWALBytes int64     `json:"source_wal_bytes"`
	SourceModified time.Time `json:"source_modified"`
	DurationMS     int64     `json:"duration_ms"`
}

// Manifest describes one snapshot.
type Manifest struct {
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	SourceDir string    `json:"source_dir"`
	Files     []File    `json:"files"`
}

// LastError is what ErrorName holds.
type LastError struct {
	At    time.Time `json:"at"`
	Error string    `json:"error"`
}

// ReadOnlyDSN is a SQLite URI that opens path read-only. immutable also
// tells SQLite that nobody writes the file, so it takes no locks and creates
// no -wal or -shm file next to it.
func ReadOnlyDSN(path string, immutable bool) string {
	q := "mode=ro"
	if immutable {
		q += "&immutable=1"
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: q}
	return u.String()
}

// Run copies the databases and writes the manifest.
func Run(ctx context.Context, o Options) (*Manifest, error) {
	src, err := filepath.Abs(o.SourceDir)
	if err != nil {
		return nil, err
	}
	dst, err := filepath.Abs(o.DestDir)
	if err != nil {
		return nil, err
	}
	if inside(dst, src) {
		return nil, fmt.Errorf("refusing to write the snapshot inside the source %s", src)
	}
	names, err := candidates(src, o.Only)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("%w %s (%v): give wa-snapshot Full Disk Access and run it from launchd, see the README", ErrNoAccess, src, err)
		}
		return nil, err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dst, 0o700); err != nil {
		return nil, err
	}
	m := &Manifest{Version: formatVersion, SourceDir: src}
	for _, name := range names {
		f, err := copyOne(ctx, src, dst, name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		m.Files = append(m.Files, f)
	}
	if err := removeStale(dst, names); err != nil {
		return nil, err
	}
	m.CreatedAt = time.Now().UTC()
	if err := writeJSON(filepath.Join(dst, ManifestName), m); err != nil {
		return nil, err
	}
	_ = os.Remove(filepath.Join(dst, ErrorName))
	return m, nil
}

// RecordError writes err to the snapshot directory so wa can show it.
func RecordError(dst string, err error) {
	if os.MkdirAll(dst, 0o700) != nil {
		return
	}
	_ = writeJSON(filepath.Join(dst, ErrorName), LastError{At: time.Now().UTC(), Error: err.Error()})
}

// ReadManifest reads the manifest of dst; a missing one is (nil, nil).
func ReadManifest(dst string) (*Manifest, error) {
	var m Manifest
	ok, err := readJSON(filepath.Join(dst, ManifestName), &m)
	if !ok {
		return nil, err
	}
	return &m, err
}

// ReadLastError reads the last recorded failure; none is (nil, nil).
func ReadLastError(dst string) (*LastError, error) {
	var e LastError
	ok, err := readJSON(filepath.Join(dst, ErrorName), &e)
	if !ok {
		return nil, err
	}
	return &e, err
}

func candidates(src string, only []string) ([]string, error) {
	explicit := len(only) > 0
	if !explicit {
		only = DefaultOnly
	}
	want := map[string]bool{}
	for _, n := range only {
		if forbidden(n) {
			return nil, fmt.Errorf("refusing to copy %s: it may hold the account's keys", n)
		}
		want[n] = true
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if e.Type().IsRegular() && want[n] && !forbidden(n) {
			names = append(names, n)
			found[n] = true
		}
	}
	var missing []string
	for n := range want {
		if !found[n] {
			missing = append(missing, n)
		}
	}
	sort.Strings(missing)
	if explicit && len(missing) > 0 {
		return nil, fmt.Errorf("not in %s: %s", src, strings.Join(missing, ", "))
	}
	if !explicit && !found["ChatStorage.sqlite"] {
		return nil, fmt.Errorf("no ChatStorage.sqlite in %s", src)
	}
	sort.Strings(names)
	return names, nil
}

func copyOne(ctx context.Context, srcDir, dstDir, name string) (File, error) {
	start := time.Now()
	srcPath := filepath.Join(srcDir, name)
	st, err := os.Stat(srcPath)
	if err != nil {
		return File{}, err
	}
	f := File{Name: name, SourceBytes: st.Size(), SourceModified: st.ModTime().UTC()}
	// With a -wal file present WhatsApp may be writing: read through SQLite's
	// own locking so the copy is one consistent transaction. Without one the
	// database is fully checkpointed and nobody has it open, and immutable
	// keeps SQLite from creating -wal or -shm files in WhatsApp's container.
	immutable := true
	if wst, err := os.Stat(srcPath + "-wal"); err == nil {
		f.SourceWALBytes = wst.Size()
		immutable = false
	}
	tmp := filepath.Join(dstDir, "."+name+".tmp")
	_ = os.Remove(tmp)
	if err := vacuumInto(ctx, ReadOnlyDSN(srcPath, immutable), tmp); err != nil {
		_ = os.Remove(tmp)
		return f, err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return f, err
	}
	if err := opens(ctx, tmp); err != nil {
		_ = os.Remove(tmp)
		return f, fmt.Errorf("the copy does not open: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dstDir, name)); err != nil {
		_ = os.Remove(tmp)
		return f, err
	}
	if cst, err := os.Stat(filepath.Join(dstDir, name)); err == nil {
		f.Bytes = cst.Size()
	}
	f.DurationMS = time.Since(start).Milliseconds()
	return f, nil
}

// vacuumInto writes a consistent copy of the database behind dsn to out.
// VACUUM INTO only reads the source, so a read-only connection is enough.
func vacuumInto(ctx context.Context, dsn, out string) error {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout = 15000"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", out); err != nil {
		return fmt.Errorf("vacuum into: %w", err)
	}
	return nil
}

func opens(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", ReadOnlyDSN(path, true))
	if err != nil {
		return err
	}
	defer db.Close()
	var n int
	return db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&n)
}

// removeStale deletes databases and leftover temporary files of earlier
// runs that this run did not write.
func removeStale(dst string, keep []string) error {
	k := map[string]bool{}
	for _, n := range keep {
		k[n] = true
	}
	entries, err := os.ReadDir(dst)
	if err != nil {
		return err
	}
	for _, e := range entries {
		n := e.Name()
		stale := strings.HasSuffix(n, ".sqlite") && !k[n]
		leftover := strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".tmp")
		if e.Type().IsRegular() && (stale || leftover) {
			if err := os.Remove(filepath.Join(dst, n)); err != nil {
				return err
			}
		}
	}
	return nil
}

func inside(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) (bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}
