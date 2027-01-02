package cache

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestCachedResponseGenerationAndPrivacy(t *testing.T) {
	m, err := NewManager(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	fk := FeaturesKey(FeaturesParams{Workspace: "maps", Collection: "cities"})
	ck := CollectionsKey("maps")
	for _, body := range []string{"original", "replacement"} {
		m.SetFeatures(fk, []byte(body), time.Minute)
		m.SetCollections(ck, []byte(body))
		m.features.Wait()
		m.collections.Wait()
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Go(func() {
				r := httptest.NewRequest("GET", "/items?limit=100", nil)
				if i%2 == 1 {
					r.Header.Set("Authorization", "Bearer private")
				}
				want := validator([]byte(body))
				for _, kind := range []CacheType{CacheTypeFeatures, CacheTypeCollections} {
					w := httptest.NewRecorder()
					var data []byte
					var tag string
					if kind == CacheTypeFeatures {
						var ok bool
						data, tag, ok = m.FeatureResponse(w, r, fk, true, time.Minute)
						if !ok {
							t.Error("feature cache miss")
						}
					} else {
						var source LoadSource
						var err error
						data, tag, source, err = m.CollectionsResponse(w, r, ck, true, func(context.Context) ([]byte, error) { t.Error("unexpected reload"); return nil, nil })
						if err != nil || source != LoadSourceHit {
							t.Error(source, err)
						}
					}
					if string(data) != body || tag != want || w.Header().Get("ETag") != want {
						t.Error("validator mismatch", kind, tag)
					}
					if (w.Header().Get("Cache-Control") == "private, no-store") != (i%2 == 1) {
						t.Error("incorrect credential scope")
					}
				}
			})
		}
		wg.Wait()
		m.InvalidateWorkspace("maps")
		if _, _, ok := m.FeatureResponse(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), fk, true, time.Minute); ok {
			t.Fatal("stale feature")
		}
	}
}
