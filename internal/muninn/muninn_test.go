package muninn

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
)

// home returns a database path inside a temporary VALKYRIE_HOME.
func home(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("VALKYRIE_HOME", h)
	return filepath.Join(h, FileName)
}

func mustOpen(t *testing.T, p string) *DB {
	t.Helper()
	db, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestCreateAndReopen(t *testing.T) {
	p := home(t)
	db := mustOpen(t, p)
	if v, _ := db.Version(); v != SchemaVersion {
		t.Fatalf("version %d", v)
	}
	types, err := db.FileTypes()
	if err != nil || len(types) != len(rules.BuiltinExtensions()) {
		t.Fatalf("seeded types: %d %v", len(types), err)
	}
	if _, err := db.Confirm(Suggestion{Kind: "ext", Pattern: "cr3", Category: "Raw"}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db2 := mustOpen(t, p)
	rs, _ := db2.Rules()
	if len(rs) != 1 {
		t.Fatal("rule lost on reopen")
	}
	if _, err := os.Stat(p + ".v1.bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("no backup should be made when nothing is upgraded")
	}
}

// unchanged asserts the file at p still has exactly the given bytes.
func unchanged(t *testing.T, p string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("the database file was changed")
	}
	matches, _ := filepath.Glob(p + "*")
	if len(matches) != 1 {
		t.Fatalf("extra files appeared: %v", matches)
	}
}

func TestRefusesGarbage(t *testing.T) {
	p := home(t)
	junk := []byte(strings.Repeat("this is not a database\n", 400))
	if err := os.WriteFile(p, junk, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(p)
	if !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "move it aside") {
		t.Fatalf("got %v", err)
	}
	unchanged(t, p, junk)
}

func TestRefusesEmptyFile(t *testing.T) {
	p := home(t)
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v", err)
	}
	unchanged(t, p, nil)
}

func TestRefusesDamagedPages(t *testing.T) {
	p := home(t)
	db := mustOpen(t, p)
	for i := 0; i < 300; i++ {
		s, _ := Suggest("file.x"+strings.Repeat("y", i%50)+string(rune('a'+i%26)), "Others", "Things")
		if _, err := db.Confirm(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 3*4096 {
		t.Fatalf("database too small to damage: %d", len(data))
	}
	// Overwrite the middle of the second page (a table b-tree page).
	for i := 4096 + 8; i < 4096+600; i++ {
		data[i] = 0xA5
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v", err)
	}
	unchanged(t, p, data)
}

func rawSQLite(t *testing.T, p string, stmts ...string) []byte {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(p, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	b, _ := os.ReadFile(p)
	return b
}

func TestRefusesNewerSchema(t *testing.T) {
	p := home(t)
	db := mustOpen(t, p)
	db.Close()
	data := rawSQLite(t, p, "PRAGMA user_version = 99")
	_, err := Open(p)
	if !errors.Is(err, ErrTooNew) || !strings.Contains(err.Error(), "schema 99") {
		t.Fatalf("got %v", err)
	}
	unchanged(t, p, data)
}

func TestRefusesForeignDatabase(t *testing.T) {
	p := home(t)
	data := rawSQLite(t, p, "CREATE TABLE photos (id INTEGER)", "INSERT INTO photos VALUES (1)")
	if _, err := Open(p); !errors.Is(err, ErrNotOurs) {
		t.Fatalf("got %v", err)
	}
	unchanged(t, p, data)
}

func TestUpgradeBacksUpAndIsAtomic(t *testing.T) {
	p := home(t)
	db := mustOpen(t, p)
	if _, err := db.Confirm(Suggestion{Kind: "ext", Pattern: "cr3", Category: "Raw"}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	v1, _ := os.ReadFile(p)

	// A broken next step must leave the current version intact.
	bad := append(append([]migration(nil), migrations...), migration{SchemaVersion + 1, "ALTER TABLE user_rules ADD COLUMN x TEXT; THIS IS NOT SQL"})
	if _, err := open(p, bad); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("schema %d", SchemaVersion+1)) {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(p + fmt.Sprintf(".v%d.bak", SchemaVersion)); !bytes.Equal(b, v1) {
		t.Fatal("backup missing or different")
	}
	db = mustOpen(t, p)
	if v, _ := db.Version(); v != SchemaVersion {
		t.Fatalf("version after failed upgrade: %d", v)
	}
	var cols int
	_ = db.db.QueryRow("SELECT count(*) FROM pragma_table_info('user_rules') WHERE name = 'x'").Scan(&cols)
	if cols != 0 {
		t.Fatal("half-applied upgrade")
	}
	db.Close()

	good := append(append([]migration(nil), migrations...), migration{SchemaVersion + 1, "ALTER TABLE user_rules ADD COLUMN x TEXT"})
	db2, err := open(p, good)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if v, _ := db2.Version(); v != SchemaVersion+1 {
		t.Fatalf("version %d", v)
	}
	if rs, _ := db2.Rules(); len(rs) != 1 {
		t.Fatal("data lost in upgrade")
	}
}

func TestSuggestWritesNothing(t *testing.T) {
	p := home(t)
	db := mustOpen(t, p)
	s, err := Suggest("IMG_0001.CR3", "Others", "Raw")
	if err != nil {
		t.Fatal(err)
	}
	if s.Kind != "ext" || s.Pattern != "cr3" || s.Describe() != "Always sort .cr3 files into Raw" {
		t.Fatalf("suggestion %+v %q", s, s.Describe())
	}
	if rs, _ := db.Rules(); len(rs) != 0 {
		t.Fatal("a suggestion was saved without confirmation")
	}
	noExt, err := Suggest("Makefile", "Others", "Code")
	if err != nil || noExt.Kind != "glob" || noExt.Pattern != "Makefile" {
		t.Fatalf("glob suggestion %+v %v", noExt, err)
	}
	if _, err := Suggest("weird*name", "Others", "Code"); err == nil {
		t.Fatal("a name with glob characters must not become a rule that matches other files")
	}
	for _, bad := range [][3]string{{"a.txt", "Documents", "Documents"}, {"a.txt", "Documents", "../x"}, {"a.txt", "Documents", ""}} {
		if _, err := Suggest(bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestConfirmListForget(t *testing.T) {
	db := mustOpen(t, home(t))
	r1, err := db.Confirm(Suggestion{Kind: "ext", Pattern: "cr3", Category: "Raw"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := db.Confirm(Suggestion{Kind: "ext", Pattern: "txt", Category: "Notes"})
	if err != nil {
		t.Fatal(err)
	}
	// Confirming the same pattern again replaces the category.
	if r, err := db.Confirm(Suggestion{Kind: "ext", Pattern: "cr3", Category: "RAW files"}); err != nil || r.ID != r1.ID || r.Category != "RAW files" {
		t.Fatalf("re-confirm: %+v %v", r, err)
	}
	rs, _ := db.Rules()
	if len(rs) != 2 {
		t.Fatalf("rules %v", rs)
	}
	learned, _ := db.LearnedRules()
	if learned[0].Label != "learned rule 1" || !learned[0].Matches("a.CR3") {
		t.Fatalf("learned %+v", learned[0])
	}
	cat := func(ext string) (string, string) {
		for _, ft := range mustTypes(t, db) {
			if ft.Ext == ext {
				return ft.Category, ft.Origin
			}
		}
		return "", ""
	}
	if c, o := cat("txt"); c != "Notes" || o != "rule" {
		t.Fatalf("txt: %s %s", c, o)
	}
	if err := db.Forget(r2.ID); err != nil {
		t.Fatal(err)
	}
	if c, o := cat("txt"); c != "Documents" || o != "builtin" {
		t.Fatalf("txt after forget: %s %s", c, o)
	}
	if err := db.Forget(r2.ID); !errors.Is(err, ErrNoRule) {
		t.Fatalf("forget twice: %v", err)
	}
	if rs, _ := db.Rules(); len(rs) != 1 || rs[0].Pattern != "cr3" {
		t.Fatalf("after forget: %v", rs)
	}
}

func mustTypes(t *testing.T, db *DB) []FileType {
	t.Helper()
	ts, err := db.FileTypes()
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func TestNoteSeen(t *testing.T) {
	db := mustOpen(t, home(t))
	if err := db.NoteSeen(map[string]string{"xyz": "Others", "jpg": "Images"}); err != nil {
		t.Fatal(err)
	}
	for _, ft := range mustTypes(t, db) {
		switch ft.Ext {
		case "xyz":
			if ft.Origin != "seen" || ft.LastSeen == "" {
				t.Errorf("xyz %+v", ft)
			}
		case "jpg":
			if ft.Origin != "builtin" || ft.LastSeen == "" {
				t.Errorf("jpg %+v", ft)
			}
		}
	}
}

func TestSyncRun(t *testing.T) {
	db := mustOpen(t, home(t))
	run := RunRecord{ID: "r1", Source: "/s", Dest: "/d", ManifestSHA: "x", Status: RunRunning}
	a := CopiedFile{Source: "/s/a", Dest: "/d/a", Hash: "h1", Size: 1, State: FilePresent}
	b := CopiedFile{Source: "/s/b", Dest: "/d/b", Hash: "h2", Size: 2, State: FilePresent}
	if err := db.FileCopied(run, a); err != nil {
		t.Fatal(err)
	}
	// Sync twice: idempotent, adds b, keeps a.
	for i := 0; i < 2; i++ {
		if err := db.SyncRun(run, []CopiedFile{a, b}); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := db.RunFiles("r1")
	if len(files) != 2 {
		t.Fatalf("files %v", files)
	}
	if got := db.CopiedTo("h1"); len(got) != 1 || got[0] != "/d/a" {
		t.Fatalf("CopiedTo %v", got)
	}
	// The journal no longer lists a; b was edited and kept.
	b.State = FileChanged
	b.Source = "" // undo does not know sources; the stored one stays
	run.Status = RunUndone
	if err := db.SyncRun(run, []CopiedFile{b}); err != nil {
		t.Fatal(err)
	}
	files, _ = db.RunFiles("r1")
	if files[0].State != FileRemoved || files[1].State != FileChanged || files[1].Source != "/s/b" {
		t.Fatalf("after undo sync: %+v", files)
	}
	if len(db.CopiedTo("h1")) != 0 || len(db.CopiedTo("h2")) != 0 {
		t.Fatal("removed or changed files still offered as copies")
	}
	runs, _ := db.Runs(context.Background())
	if len(runs) != 1 || runs[0].Status != RunUndone {
		t.Fatalf("runs %+v", runs)
	}
	if err := db.SyncRun(run, []CopiedFile{{Dest: "/d/c", State: "weird"}}); err == nil {
		t.Fatal("bad state accepted")
	}
}

func TestDSNEscapes(t *testing.T) {
	d := dsn("/tmp/a?b#c%d/muninn.db", "rw")
	if !strings.HasPrefix(d, "file:///tmp/a%3fb%23c%25d/muninn.db?mode=rw") {
		t.Fatalf("dsn %s", d)
	}
	// A folder with those characters works end to end.
	// Windows forbids ? in file names; # and % are fine everywhere.
	name := "we?ird#na%me"
	if runtime.GOOS == "windows" {
		name = "we&ird#na%me"
	}
	p := filepath.Join(t.TempDir(), name, FileName)
	db := mustOpen(t, p)
	db.Close()
	if _, err := os.Stat(p); err != nil {
		t.Fatal("database not at the expected path:", err)
	}
}

// A schema-1 database learns the new built-in types on upgrade, and a type
// the user set with a rule keeps the user's category.
func TestUpgradeRefreshesBuiltinTypes(t *testing.T) {
	p := home(t)
	v1, err := open(p, migrations[:1])
	if err != nil {
		t.Fatal(err)
	}
	// As an old build left it: zip seen as Others, epub set by the user.
	for _, q := range []string{
		"DELETE FROM file_types WHERE ext IN ('zip', 'epub', 'psd')",
		"INSERT INTO file_types (ext, category, origin, last_seen) VALUES ('zip', 'Others', 'seen', '2026-01-01T00:00:00Z')",
		"INSERT INTO file_types (ext, category, origin) VALUES ('epub', 'Books', 'rule')",
	} {
		if _, err := v1.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	v1.Close()

	db := mustOpen(t, p)
	if v, _ := db.Version(); v != SchemaVersion {
		t.Fatalf("version %d", v)
	}
	got := map[string]FileType{}
	for _, ft := range mustTypes(t, db) {
		got[ft.Ext] = ft
	}
	if ft := got["zip"]; ft.Category != rules.Archives || ft.Origin != "builtin" || ft.LastSeen == "" {
		t.Errorf("zip %+v", ft)
	}
	if ft := got["epub"]; ft.Category != "Books" || ft.Origin != "rule" {
		t.Errorf("user's epub rule changed: %+v", ft)
	}
	if ft := got["psd"]; ft.Category != rules.Design {
		t.Errorf("psd %+v", ft)
	}
	if len(got) < len(rules.BuiltinExtensions()) {
		t.Errorf("%d types, want at least %d", len(got), len(rules.BuiltinExtensions()))
	}
}
