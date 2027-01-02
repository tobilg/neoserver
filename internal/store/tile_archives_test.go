package store

import (
	"path/filepath"
	"testing"
)

func TestArchiveMigrationFrom27(t *testing.T) {
	cfg := Config{Path: filepath.Join(t.TempDir(), "catalog.db"), EncryptionKey: "abc123"}
	db, _, err := Init(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := db.CreateWorkspace(t.Context(), CreateWorkspaceInput{Name: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec(removeProjectionColumns + "DROP TABLE tile_archives; UPDATE schema_info SET version=27"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.GetWorkspace(t.Context(), ws.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.db.QueryRow("SELECT count(*) FROM tile_archives").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
