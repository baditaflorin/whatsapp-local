package snapshot

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// liveDB makes a WAL database with an open writer, the way WhatsApp keeps it,
// and returns the writer so the caller can add rows after the copy.
func liveDB(t *testing.T, dir, name string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		"PRAGMA journal_mode = WAL",
		"CREATE TABLE ZWACHATSESSION (Z_PK INTEGER PRIMARY KEY, ZPARTNERNAME TEXT)",
		"INSERT INTO ZWACHATSESSION VALUES (1, 'Familie'), (2, 'Survival Week')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return db
}

func count(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", ReadOnlyDSN(path, true))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM ZWACHATSESSION").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRunCopiesALiveWALDatabase(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "snap")
	w := liveDB(t, src, "ChatStorage.sqlite")
	if _, err := os.Stat(filepath.Join(src, "ChatStorage.sqlite-wal")); err != nil {
		t.Fatalf("the fixture should have a -wal file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	m, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files) != 1 || m.Files[0].Name != "ChatStorage.sqlite" || m.Files[0].SourceWALBytes == 0 {
		t.Fatalf("manifest files = %+v", m.Files)
	}
	if n := count(t, filepath.Join(dst, "ChatStorage.sqlite")); n != 2 {
		t.Fatalf("copy has %d rows, want 2 (rows still in the WAL must be included)", n)
	}
	st, err := os.Stat(dst)
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("snapshot dir mode = %v, %v; want 0700", st.Mode().Perm(), err)
	}
	if got, _ := ReadManifest(dst); got == nil || got.CreatedAt.IsZero() {
		t.Fatalf("manifest not readable: %+v", got)
	}

	// A later run sees new rows and replaces the copy.
	if _, err := w.Exec("INSERT INTO ZWACHATSESSION VALUES (3, 'Hike')"); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, filepath.Join(dst, "ChatStorage.sqlite")); n != 3 {
		t.Fatalf("second copy has %d rows, want 3", n)
	}
}

func TestRunCopiesAClosedDatabaseWithoutTouchingTheSource(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	w := liveDB(t, src, "ContactsV2.sqlite")
	w.Close() // the last connection checkpoints and removes -wal and -shm
	before, _ := os.ReadDir(src)

	if _, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst, Only: []string{"ContactsV2.sqlite"}}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadDir(src)
	if len(after) != len(before) {
		t.Fatalf("source dir changed: %d entries before, %d after", len(before), len(after))
	}
	if n := count(t, filepath.Join(dst, "ContactsV2.sqlite")); n != 2 {
		t.Fatalf("copy has %d rows, want 2", n)
	}
}

func TestRunRemovesStaleCopies(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	liveDB(t, src, "ChatStorage.sqlite")
	for _, n := range []string{"Old.sqlite", ".ChatStorage.sqlite.tmp"} {
		if err := os.WriteFile(filepath.Join(dst, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"Old.sqlite", ".ChatStorage.sqlite.tmp"} {
		if _, err := os.Stat(filepath.Join(dst, n)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s should be gone, stat err = %v", n, err)
		}
	}
}

// The container as WhatsApp 26.45 lays it out. 0.1.0 let every file that
// sorts after the last wanted one through, LocalKeyValue.sqlite included.
func TestRunCopiesOnlyTheDefaultListAndNeverKeys(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, n := range []string{"Axolotl.sqlite", "BackedUpKeyValue.sqlite", "CallHistory.sqlite",
		"ChatStorage.sqlite", "ContactsV2.sqlite", "LID.sqlite", "Labels.sqlite", "LocalKeyValue.sqlite", "Sticker.sqlite"} {
		liveDB(t, src, n)
	}
	m, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range m.Files {
		got = append(got, f.Name)
	}
	if strings.Join(got, ",") != "ChatStorage.sqlite,ContactsV2.sqlite,LID.sqlite" {
		t.Fatalf("copied %v", got)
	}
	entries, _ := os.ReadDir(dst)
	for _, e := range entries {
		if forbidden(e.Name()) {
			t.Fatalf("%s reached the snapshot", e.Name())
		}
	}
	for _, only := range [][]string{{"Axolotl.sqlite"}, {"ChatStorage.sqlite", "LocalKeyValue.sqlite"}} {
		if _, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst, Only: only}); err == nil {
			t.Fatalf("Only %v should be refused", only)
		}
	}
}

func TestRunDefaultNeedsChatStorageOnly(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	liveDB(t, src, "ContactsV2.sqlite")
	if _, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst}); err == nil {
		t.Fatal("want an error without ChatStorage.sqlite")
	}
	liveDB(t, src, "ChatStorage.sqlite")
	m, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst})
	if err != nil || len(m.Files) != 2 {
		t.Fatalf("files = %+v, %v; want ChatStorage and ContactsV2, LID.sqlite skipped", m, err)
	}
}

func TestRunRefusesADestinationInsideTheSource(t *testing.T) {
	src := t.TempDir()
	liveDB(t, src, "ChatStorage.sqlite")
	_, err := Run(context.Background(), Options{SourceDir: src, DestDir: filepath.Join(src, "snap")})
	if err == nil {
		t.Fatal("want a refusal")
	}
}

func TestRunOnlyAndMissingNames(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	liveDB(t, src, "ChatStorage.sqlite")
	liveDB(t, src, "ContactsV2.sqlite")
	m, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst, Only: []string{"ContactsV2.sqlite"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files) != 1 || m.Files[0].Name != "ContactsV2.sqlite" {
		t.Fatalf("files = %+v", m.Files)
	}
	if _, err := Run(context.Background(), Options{SourceDir: src, DestDir: dst, Only: []string{"Nope.sqlite"}}); err == nil {
		t.Fatal("want an error for a missing name")
	}
}

func TestRunNamesThePermissionProblem(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	src := t.TempDir()
	if err := os.Chmod(src, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(src, 0o700) })
	_, err := Run(context.Background(), Options{SourceDir: src, DestDir: t.TempDir()})
	if !errors.Is(err, ErrNoAccess) {
		t.Fatalf("err = %v, want ErrNoAccess", err)
	}
}

func TestRecordAndReadLastError(t *testing.T) {
	dst := t.TempDir()
	RecordError(dst, errors.New("boom"))
	e, err := ReadLastError(dst)
	if err != nil || e == nil || e.Error != "boom" {
		t.Fatalf("got %+v, %v", e, err)
	}
	if m, err := ReadManifest(dst); m != nil || err != nil {
		t.Fatalf("no manifest expected, got %+v, %v", m, err)
	}
}
