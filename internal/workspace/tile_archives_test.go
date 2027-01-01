package workspace

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/datasource/pathpolicy"
	"github.com/tobilg/neoserver/internal/store"
)

func TestArchiveRefreshAndRecovery(t *testing.T) {
	ctx := t.Context()
	temp := t.TempDir()
	pathpolicy.Configure([]string{temp + "/**"})
	file := filepath.Join(temp, "source.pmtiles")
	replace := func(name string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("../../testing/fixtures/tilearchives", name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file+".new", b, 0600); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(file+".new", file); err != nil {
			t.Fatal(err)
		}
	}
	replace("sample.pmtiles")
	cfg := store.Config{Path: filepath.Join(temp, "catalog.db"), EncryptionKey: "abc123"}
	db, _, err := store.Init(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(db, datasource.CreateFromService)
	defer func() { reg.Close(); db.Close() }()
	ws, err := reg.CreateWorkspace(ctx, store.CreateWorkspaceInput{Name: "maps"})
	if err != nil {
		t.Fatal(err)
	}
	info, _ := json.Marshal(map[string]string{"path": file})
	create := func(name string) *Service {
		t.Helper()
		svc, err := reg.CreateService(ctx, store.CreateServiceInput{WorkspaceID: ws.ID, Name: name, Type: store.ServiceTypePMTiles, ConnectionInfo: info, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	first, second := create("first"), create("second")
	type outcome struct {
		svc *Service
		err error
	}
	results := make(chan outcome, 2)
	for _, svc := range []*Service{first, second} {
		go func() {
			_, err := reg.ChangeArchive(ctx, ws.ID, svc.ID, &store.TileArchive{PublicID: "shared", Enabled: true, AllowedRoles: []string{"editor"}}, true, false)
			results <- outcome{svc, err}
		}()
	}
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || !errors.Is(b.err, store.ErrDuplicateKey) {
		t.Fatal(a.err, b.err)
	}
	id := a.svc.ID
	old, release, ok := reg.AcquireByID(ws.ID)
	if !ok {
		t.Fatal("workspace missing")
	}
	defer release()
	original := old.Services[id].ArchiveSource
	replace("raster.pmtiles")
	if _, err = reg.ChangeArchive(ctx, ws.ID, id, nil, false, true); !errors.Is(err, ErrArchiveIncompatible) {
		t.Fatal(err)
	}
	replace("sample.pmtiles")
	current, err := reg.ChangeArchive(ctx, ws.ID, id, nil, false, true)
	if err != nil || current.Generation != 2 || original == a.svc.ArchiveSource {
		t.Fatal(err, current)
	}
	if _, err = original.Read(ctx, 4, 8, 5, store.OGCTilesAPIInnerSettings{}); err != nil {
		t.Fatal(err)
	}
	release()
	if err = reg.Close(); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(file, file+".away"); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db = reopened
	reg = NewRegistry(db, datasource.CreateFromService)
	if err = reg.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if reg.ServiceAvailable(ws.ID, id) {
		t.Fatal("missing source available")
	}
	replace("raster.pmtiles")
	reg.reopen(ctx, ws.ID, id)
	if reg.ServiceAvailable(ws.ID, id) {
		t.Fatal("incompatible source recovered")
	}
	replace("sample.pmtiles")
	reg.reopen(ctx, ws.ID, id)
	if !reg.ServiceAvailable(ws.ID, id) {
		t.Fatal("source unavailable after recovery")
	}
	if _, err = reg.ChangeArchive(ctx, ws.ID, id, nil, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(file); err != nil {
		t.Fatal(err)
	}
}
