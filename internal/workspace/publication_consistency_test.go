package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tobilg/neoserver/internal/cache"
	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/store"
)

func newPublicationFixture(t *testing.T) (*Registry, *cache.Manager, string, string) {
	t.Helper()
	ctx := context.Background()
	catalog, _, err := store.Init(store.Config{Path: filepath.Join(t.TempDir(), "catalog.db"), EncryptionKey: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { catalog.Close() })
	r := NewRegistry(catalog, func(*store.Service) (datasource.DataSource, error) { return &leaseTestSource{}, nil })
	m, err := cache.NewManager(cache.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	t.Cleanup(func() { r.Close() })
	r.SetCacheManager(m)
	ws, err := r.CreateWorkspace(ctx, store.CreateWorkspaceInput{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := r.CreateService(ctx, store.CreateServiceInput{WorkspaceID: ws.ID, Name: "source", Type: store.ServiceTypePostGIS, Enabled: true, ConnectionInfo: json.RawMessage(`{"host":"old"}`)})
	if err != nil {
		t.Fatal(err)
	}
	return r, m, ws.ID, svc.ID
}

func TestCountAfterLayerReplacement(t *testing.T) {
	r, m, ws, svc := newPublicationFixture(t)
	ctx := context.Background()
	add := func(source string) *Layer {
		layer, err := r.CreateLayer(ctx, ws, svc, store.CreateLayerInput{ServiceID: svc, SourceLayer: source, PublicID: "roads", Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		return layer
	}
	old := add("roads_old")
	key := cache.FeaturesKey(cache.FeaturesParams{Workspace: ws, Collection: "roads"}) + ":count"
	m.SetCount(key, 37, m.BeginFill(cache.CacheTypeCounts, key))
	until := time.Now().Add(time.Second)
	for {
		if _, ok := m.GetCount(key); ok {
			break
		}
		if time.Now().After(until) {
			t.Fatal("count was not admitted")
		}
		time.Sleep(time.Millisecond)
	}
	if err := r.DeleteLayer(ctx, ws, svc, old.ID); err != nil {
		t.Fatal(err)
	}
	add("roads_new")
	n, _, err := m.LoadCount(ctx, key, func(context.Context) (int, error) { return 9, nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("old=37 replacement=9 returned=%d", n)
	if n != 9 {
		t.Error("count survived replacement")
	}
}

func TestDetachedFillRetainsRetiredSource(t *testing.T) {
	r, m, ws, svc := newPublicationFixture(t)
	snapshot, release, ok := r.Acquire("demo")
	if !ok {
		t.Fatal("missing workspace")
	}
	leased, done := cache.WithFillLease(context.Background(), release)
	ctx, cancel := context.WithCancel(leased)
	defer cancel()
	started, resume := make(chan struct{}), make(chan struct{})
	health, returned := make(chan error, 1), make(chan error, 1)
	go func() {
		_, _, err := m.LoadBytes(ctx, cache.CacheTypeTiles, "ws:review", time.Minute, func(loadCtx context.Context) ([]byte, error) {
			close(started)
			<-resume
			err := snapshot.GetService(svc).DataSource.Health(loadCtx)
			health <- err
			return nil, err
		})
		returned <- err
	}()
	<-started
	cancel()
	if err := <-returned; !errors.Is(err, context.Canceled) {
		t.Fatalf("request got %v", err)
	}
	done()
	replacement := json.RawMessage(`{"host":"new"}`)
	_, err := r.UpdateService(context.Background(), ws, svc, store.UpdateServiceInput{ConnectionInfo: &replacement})
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-health; err != nil {
		t.Errorf("original handle during detached fill: %v", err)
	}
	if err := m.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := snapshot.GetService(svc).DataSource.(*leaseTestSource).closes.Load(); n != 1 {
		t.Fatalf("close count %d", n)
	}
}

type brokenSettingsStore struct{ *mockStore }

func (*brokenSettingsStore) GetOGCAPISettings(context.Context, string) (*store.OGCAPISettings, error) {
	return nil, errors.New("simulated settings error")
}

func TestRegistryRejectsUnreadableSettings(t *testing.T) {
	ctx := context.Background()
	s := &brokenSettingsStore{newMockStore()}
	if _, err := s.CreateWorkspace(ctx, store.CreateWorkspaceInput{Name: "demo"}); err != nil {
		t.Fatal(err)
	}
	r := NewRegistry(s, nil)
	defer r.Close()
	if err := r.Load(ctx); err == nil {
		t.Fatal("expected settings failure")
	}
	ws, ok := r.Get("demo")
	if ok {
		t.Errorf("workspace loaded despite failed read, ogc enabled=%v public=%v", ws.Settings.OGCAPI.Enabled, ws.Settings.OGCAPI.Public)
	}
}

// Hold both operations after the registry's uniqueness check. Each still
// uses the real store and its normal serialized writer for the insert.
type insertBarrier struct {
	store.Store
	reached chan struct{}
	proceed chan struct{}
}

func (s *insertBarrier) CreateLayer(ctx context.Context, in store.CreateLayerInput) (*store.Layer, error) {
	s.reached <- struct{}{}
	select {
	case <-s.proceed:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.Store.CreateLayer(ctx, in)
}

func TestConcurrentPublicationAcrossServices(t *testing.T) {
	r, _, ws, first := newPublicationFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	other, err := r.CreateService(ctx, store.CreateServiceInput{WorkspaceID: ws, Name: "second", Type: store.ServiceTypePostGIS, Enabled: true, ConnectionInfo: json.RawMessage(`{"host":"second"}`)})
	if err != nil {
		t.Fatal(err)
	}
	b := &insertBarrier{r.store, make(chan struct{}, 2), make(chan struct{})}
	r.store = b
	results := make(chan error, 2)
	for _, id := range []string{first, other.ID} {
		go func() {
			_, err := r.CreateLayer(ctx, ws, id, store.CreateLayerInput{ServiceID: id, SourceLayer: "roads", PublicID: "roads", Enabled: true})
			results <- err
		}()
	}
	for range 2 {
		select {
		case <-b.reached:
		case <-ctx.Done():
			t.Fatal("barrier not reached")
		}
	}
	close(b.proceed)
	a, c := <-results, <-results
	state, _ := r.Get("demo")
	if a == nil {
		a, c = c, a
	}
	if c != nil || !errors.Is(a, store.ErrDuplicateKey) || len(state.GetAllLayers()) != 1 {
		t.Fatalf("unexpected publication results: %v, %v, %d layers", a, c, len(state.GetAllLayers()))
	}
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	loaded, _ := r.Get("demo")
	if len(loaded.GetAllLayers()) != 1 {
		t.Fatal("expected a single publication after reload")
	}
}

func TestUnavailableServiceRecoversAndInvalidatesCachedView(t *testing.T) {
	r, _, ws, id := newPublicationFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	calls := 0
	r.dataSourceFactory = func(*store.Service) (datasource.DataSource, error) {
		calls++
		if calls < 3 {
			return nil, errors.New("offline")
		}
		return &leaseTestSource{}, nil
	}
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	before, release, _ := r.Acquire("demo")
	defer release()
	if r.ServiceAvailable(ws, id) {
		t.Fatal("failed source marked available")
	}
	r.RecoverUnavailable(ctx, time.Millisecond)
	after, release, _ := r.Acquire("demo")
	defer release()
	if !r.ServiceAvailable(ws, id) || before.Services[id].DataSource != nil || after.Services[id].DataSource == nil || calls != 3 {
		t.Fatalf("unexpected recovery after %d attempts", calls)
	}
}

func TestPublicationNameSharedByLayersGroupsAndCoverages(t *testing.T) {
	r, _, ws, svc := newPublicationFixture(t)
	ctx := t.Context()
	if _, err := r.CreateLayer(ctx, ws, svc, store.CreateLayerInput{ServiceID: svc, SourceLayer: "roads", PublicID: "roads", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Exercise the durable check directly, bypassing preflight in the registry.
	if _, err := r.store.(store.CoverageStore).CreateCoverage(ctx, store.CreateCoverageInput{ServiceID: svc, SourceCoverage: "dem", PublicID: "roads"}); !errors.Is(err, store.ErrDuplicateKey) {
		t.Fatalf("coverage: %v", err)
	}
	if _, err := r.store.(store.LayerGroupStore).CreateLayerGroup(ctx, store.CreateLayerGroupInput{WorkspaceID: ws, PublicID: "roads"}); !errors.Is(err, store.ErrDuplicateKey) {
		t.Fatalf("group: %v", err)
	}
}
