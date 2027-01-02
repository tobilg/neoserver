package store

import (
	"errors"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/tobilg/neoserver/internal/projection"
)

const removeProjectionColumns = `
ALTER TABLE workspaces DROP COLUMN projection_settings;
ALTER TABLE layers DROP COLUMN target_crs;
ALTER TABLE layers DROP COLUMN projection_override;
ALTER TABLE coverages DROP COLUMN target_crs;
ALTER TABLE coverages DROP COLUMN projection_override;
ALTER TABLE layer_groups DROP COLUMN projection_override;`

func TestProjectionMigrationAndIsolation(t *testing.T) {
	ctx := t.Context()
	cfg := Config{Path: filepath.Join(t.TempDir(), "catalog.db"), EncryptionKey: "abc123"}
	db, _, err := Init(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := db.CreateWorkspace(ctx, CreateWorkspaceInput{Name: "regional"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateWorkspace(ctx, CreateWorkspaceInput{Name: "unrelated"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec(removeProjectionColumns + "UPDATE schema_info SET version=28"); err != nil {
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
	svc, err := db.CreateService(ctx, CreateServiceInput{Name: "data", WorkspaceID: ws.ID, Type: ServiceTypePostGIS})
	if err != nil {
		t.Fatal(err)
	}
	l, err := db.CreateLayer(ctx, CreateLayerInput{ServiceID: svc.ID, SourceLayer: "roads", PublicID: "roads"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := db.GetProjectionSettings(ctx, ws.ID)
	if err != nil || s.PreferredReadCRS != "" || s.Revision < 1 {
		t.Fatal(s, err)
	}
	s.PreferredReadCRS = "EPSG:7791"
	s.ResourceOverrides = []projection.Override{{Kind: "layer", ID: l.ID, AdditionalReadCRS: &[]string{}}}
	if err = db.UpdateProjectionSettings(ctx, ws.ID, s); err != nil {
		t.Fatal(err)
	}
	if err = db.UpdateProjectionSettings(ctx, ws.ID, s); !errors.Is(err, ErrProjectionConflict) {
		t.Fatal(err)
	}
	o, err := db.GetProjectionSettings(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	o.ResourceOverrides = s.ResourceOverrides
	if err = db.UpdateProjectionSettings(ctx, other.ID, o); !errors.Is(err, ErrProjectionConflict) {
		t.Fatal(err)
	}
	got, err := db.GetProjectionSettings(ctx, ws.ID)
	if err != nil || got.Revision != s.Revision+1 || got.PreferredReadCRS != s.PreferredReadCRS || len(got.ResourceOverrides) != 1 || got.ResourceOverrides[0].AdditionalReadCRS == nil {
		t.Fatal(got, err)
	}
	if err = db.DeleteLayer(ctx, l.ID); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetProjectionSettings(ctx, ws.ID)
	if err != nil || len(got.ResourceOverrides) != 0 {
		t.Fatal(got, err)
	}
}

func TestPublicationTargets(t *testing.T) {
	ctx := t.Context()
	cfg := Config{Path: filepath.Join(t.TempDir(), "targets.db"), EncryptionKey: "abc123"}
	db, _, err := Init(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := db.CreateWorkspace(ctx, CreateWorkspaceInput{Name: "regional"})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := db.CreateService(ctx, CreateServiceInput{Name: "data", WorkspaceID: ws.ID, Type: ServiceTypePostGIS})
	if err != nil {
		t.Fatal(err)
	}
	target := "EPSG:7791"
	layer, err := db.CreateLayer(ctx, CreateLayerInput{ServiceID: svc.ID, SourceLayer: "roads", PublicID: "roads", CRSDefault: 25832, TargetCRS: target})
	if err != nil || layer.TargetCRS != target {
		t.Fatal(layer, err)
	}
	cov, err := db.CreateCoverage(ctx, CreateCoverageInput{ServiceID: svc.ID, SourceCoverage: "dem", PublicID: "elevation", TargetCRS: target})
	if err != nil || cov.TargetCRS != target {
		t.Fatal(cov, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stale := "EPSG:3035"
	if _, err = db.UpdateLayer(ctx, layer.ID, UpdateLayerInput{TargetCRS: &stale, ExpectedRevision: 1}); !errors.Is(err, ErrProjectionConflict) {
		t.Fatalf("stale target update: %v", err)
	}
	renamed := "renamed"
	l, err := db.UpdateLayer(ctx, layer.ID, UpdateLayerInput{PublicID: &renamed})
	if err != nil || l.TargetCRS != target || l.CRSDefault != 25832 {
		t.Fatal(l, err)
	}
	c, err := db.UpdateCoverage(ctx, cov.ID, UpdateCoverageInput{Title: &renamed})
	if err != nil || c.TargetCRS != target {
		t.Fatal(c, err)
	}
	for _, value := range []string{"EPSG:2154", ""} {
		if _, err = db.UpdateLayer(ctx, layer.ID, UpdateLayerInput{TargetCRS: &value}); err != nil {
			t.Fatal(err)
		}
		if _, err = db.UpdateCoverage(ctx, cov.ID, UpdateCoverageInput{TargetCRS: &value}); err != nil {
			t.Fatal(err)
		}
		list, err := db.ListLayers(ctx, svc.ID)
		if err != nil || len(list) != 1 || list[0].TargetCRS != value || list[0].CRSDefault != 25832 || list[0].TileCacheGeneration != l.TileCacheGeneration {
			t.Fatal(list, err)
		}
		cc, err := db.ListCoverages(ctx, svc.ID)
		if err != nil || len(cc) != 1 || cc[0].TargetCRS != value || cc[0].TileCacheGeneration != c.TileCacheGeneration {
			t.Fatal(cc, err)
		}
	}
}

func TestGridCheckedReplacement(t *testing.T) {
	ctx := t.Context()
	s, cleanup := createTestStore(t)
	defer cleanup()
	ws, err := s.CreateWorkspace(ctx, CreateWorkspaceInput{Name: "regional"})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"id":"local"}`)
	item, err := s.UpsertCheckedGrid(ctx, "local", body, "one", GridChange{})
	if err != nil || item.Revision != 1 {
		t.Fatal(item, err)
	}
	settings, err := s.GetOGCTilesAPISettings(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	settings.Settings.TileMatrixSets = []string{"local"}
	if err = s.UpdateOGCTilesAPISettings(ctx, ws.ID, *settings); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteTileMatrixSet(ctx, "local"); !errors.Is(err, ErrProjectionConflict) {
		t.Fatal(err)
	}
	if _, err = s.UpsertCheckedGrid(ctx, "local", body, "two", GridChange{Revision: 1}); !errors.Is(err, ErrProjectionConflict) {
		t.Fatal(err)
	}
	item, err = s.UpsertCheckedGrid(ctx, "local", body, "two", GridChange{Revision: 1, ConfirmInUse: true})
	if err != nil || item.Revision != 2 {
		t.Fatal(item, err)
	}
	if _, err = s.UpsertCheckedGrid(ctx, "local", body, "three", GridChange{Revision: 1, ConfirmInUse: true}); !errors.Is(err, ErrProjectionConflict) {
		t.Fatal(err)
	}
}

func BenchmarkProjectionOverrideBatch(b *testing.B) {
	ctx := b.Context()
	db, _, err := Init(Config{Path: filepath.Join(b.TempDir(), "bench.db"), EncryptionKey: "abc123"})
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	ws, err := db.CreateWorkspace(ctx, CreateWorkspaceInput{Name: "bench"})
	if err != nil {
		b.Fatal(err)
	}
	svc, err := db.CreateService(ctx, CreateServiceInput{Name: "data", WorkspaceID: ws.ID, Type: ServiceTypePostGIS})
	if err != nil {
		b.Fatal(err)
	}
	if _, err = db.db.ExecContext(ctx, `INSERT INTO layers (id,service_id,source_layer,public_id) SELECT i::VARCHAR,?,'roads',i::VARCHAR FROM range(1000) t(i)`, svc.ID); err != nil {
		b.Fatal(err)
	}
	policy, err := db.GetProjectionSettings(ctx, ws.ID)
	if err != nil {
		b.Fatal(err)
	}
	for i := range 1000 {
		policy.ResourceOverrides = append(policy.ResourceOverrides, projection.Override{Kind: "layer", ID: strconv.Itoa(i), AdditionalReadCRS: &[]string{"EPSG:25832"}})
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := db.UpdateProjectionSettings(ctx, ws.ID, policy); err != nil {
			b.Fatal(err)
		}
		policy.Revision++
	}
	got, err := db.GetProjectionSettings(ctx, ws.ID)
	if err != nil || len(got.ResourceOverrides) != 1000 {
		b.Fatal(err, len(got.ResourceOverrides))
	}
}
