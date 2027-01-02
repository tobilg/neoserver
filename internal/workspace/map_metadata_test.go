package workspace

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/datasource/rasterfile"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/store"
)

type countedRaster struct {
	*rasterfile.DataSource
	infoCalls, descriptorCalls int
}

func (s *countedRaster) GetCoverageInfo(ctx context.Context, id string) (*datasource.CoverageInfo, error) {
	s.infoCalls++
	return s.DataSource.GetCoverageInfo(ctx, id)
}
func (s *countedRaster) DescribeCoverage(ctx context.Context, id string) (*datasource.CoverageDescriptor, error) {
	s.descriptorCalls++
	return s.DataSource.DescribeCoverage(ctx, id)
}

func projectionRasterFixture(t testing.TB) (*Workspace, *countedRaster) {
	t.Helper()
	raster, err := rasterfile.New("source", filepath.Join("..", "..", "testing", "fixtures", "raster", "runtime-grid.tif"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raster.Close() })
	src := &countedRaster{DataSource: raster}
	svc := &Service{ID: "source", Type: store.ServiceTypeRasterFile, Enabled: true, DataSource: src, CoverageSource: src, Coverages: map[string]*Coverage{}}
	for _, id := range []string{"a", "b"} {
		svc.Coverages[id] = &Coverage{ID: id, PublicID: id, SourceCoverage: "raster", Enabled: true}
	}
	ws := &Workspace{Settings: &store.WorkspaceSettings{WCS: store.WCSSettings{Extensions: []string{"crs"}, AllowedOutputCRS: []string{"EPSG:7791", "EPSG:3857"}, AllowedSubsettingCRS: []string{"EPSG:7791"}}}, Services: map[string]*Service{"source": svc}}
	return ws, src
}

func TestIndependentCoverageVerificationAndMetadata(t *testing.T) {
	ws, src := projectionRasterFixture(t)
	r := NewRegistry(nil, nil)
	for i, reads := range [][]string{nil, {"EPSG:7791"}} {
		if err := r.compiler(ws, projection.Settings{AdditionalReadCRS: reads}).compile(t.Context(), ws); err != nil {
			t.Fatal(err)
		}
		snapshot := snapshotWorkspace(ws)
		for _, cov := range snapshot.Services["source"].Coverages {
			p := cov.Projection
			if p == nil || p.WCS == nil || !slices.Equal(p.WCS.Output, []int{3857}) || len(p.WCS.Subsetting) != 0 || p.HasReadPolicy() != (i == 1) {
				t.Fatalf("unexpected eligibility: %+v", p)
			}
			for range 4 {
				info, err := cov.Info(t.Context(), src)
				if err != nil || cov.Descriptor(t.Context(), src, info) == nil || cov.MapMetadata(info) != cov.mapMetadata {
					t.Fatal(err)
				}
			}
		}
		if src.infoCalls != i+1 || src.descriptorCalls != i+1 {
			t.Fatal(src.infoCalls, src.descriptorCalls)
		}
	}
}

func BenchmarkPublishedCoverageMetadata(b *testing.B) {
	ws, src := projectionRasterFixture(b)
	r := NewRegistry(nil, nil)
	if err := r.compiler(ws, projection.Settings{}).compile(b.Context(), ws); err != nil {
		b.Fatal(err)
	}
	c := ws.Services["source"].Coverages["a"]
	for _, mode := range []string{"source", "published"} {
		b.Run(mode, func(b *testing.B) {
			cov := *c
			if mode == "source" {
				cov.coverageInfo = nil
				cov.mapMetadata = nil
			}
			b.ReportAllocs()
			for b.Loop() {
				info, err := cov.Info(b.Context(), src)
				if err != nil || cov.Descriptor(b.Context(), src, info) == nil || len(cov.MapMetadata(info).Boxes) == 0 {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestWCSSettingsRepublishCoverage(t *testing.T) {
	ctx := t.Context()
	db, _, err := store.Init(store.Config{Path: filepath.Join(t.TempDir(), "wcs.db"), EncryptionKey: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w, err := db.CreateWorkspace(ctx, store.CreateWorkspaceInput{Name: "wcs"})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := db.CreateService(ctx, store.CreateServiceInput{WorkspaceID: w.ID, Name: "raster", Type: store.ServiceTypeRasterFile, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(db, func(*store.Service) (datasource.DataSource, error) {
		return rasterfile.New("source", filepath.Join("..", "..", "testing", "fixtures", "raster", "runtime-grid.tif"))
	})
	defer reg.Close()
	if err := reg.Load(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = reg.CreateCoverage(ctx, w.ID, store.CreateCoverageInput{ServiceID: svc.ID, SourceCoverage: "raster", PublicID: "dem", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	old, release, _ := reg.Acquire("wcs")
	defer release()
	settings := store.WCSSettings{Enabled: true, Extensions: []string{"crs"}, AllowedOutputCRS: []string{"EPSG:7791", "EPSG:3857"}}
	if err = reg.UpdateWCSSettings(ctx, w.ID, settings); err != nil {
		t.Fatal(err)
	}
	next, release, _ := reg.Acquire("wcs")
	defer release()
	p := next.GetResource("dem").ProjectionPlan()
	if old.GetResource("dem").ProjectionPlan() != nil || next.CapabilitiesRevision() <= old.CapabilitiesRevision() || p == nil || p.WCS == nil || !slices.Equal(p.WCS.Output, []int{3857}) {
		t.Fatal(old.CapabilitiesRevision(), next.CapabilitiesRevision(), p)
	}
	settings.Extensions = nil
	if err = reg.UpdateWCSSettings(ctx, w.ID, settings); err != nil {
		t.Fatal(err)
	}
	off, _ := reg.GetByID(w.ID)
	if off.GetResource("dem").ProjectionPlan() != nil {
		t.Fatal("disabled WCS extension retained a plan")
	}
}
