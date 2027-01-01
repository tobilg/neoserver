package tilearchive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/datasource/pathpolicy"
	"github.com/tobilg/neoserver/internal/store"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("../../../testing/fixtures/tilearchives", name))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func service(path string, kind store.ServiceType) *store.Service {
	raw, _ := json.Marshal(map[string]string{"path": path})
	return &store.Service{ID: "archive", Type: kind, ConnectionInfo: raw}
}

func TestReaders(t *testing.T) {
	pathpolicy.Configure([]string{fixture(t, "") + "/**"})
	f := NewFactory(conf.Config{TileArchives: conf.TileArchives{DirectoryCacheBytes: 1024}})
	var first []byte
	for _, name := range []string{"sample.mbtiles", "sample.pmtiles", "raster.pmtiles"} {
		r, err := f.Open(t.Context(), service(fixture(t, name), store.ServiceType(filepath.Ext(name)[1:])))
		if err != nil {
			t.Fatal(name, err)
		}
		b, err := r.Read(t.Context(), 4, 8, 5, store.OGCTilesAPIInnerSettings{})
		if err != nil {
			t.Fatal(name, err)
		}
		if r.meta.Format == MVT {
			if len(r.meta.Layers) != 2 || !bytes.Contains(b, []byte("roads")) || !bytes.Contains(b, []byte("places")) {
				t.Fatal(r.meta)
			}
			if first != nil && !bytes.Equal(first, b) {
				t.Fatal("different MVT bytes")
			}
			first = b
			if _, err = r.Read(t.Context(), 4, 8, 5, store.OGCTilesAPIInnerSettings{MaxFeatures: 1}); !errors.Is(err, ErrLimit) {
				t.Fatal(err)
			}
		} else if len(b) != 761 {
			t.Fatal(len(b))
		}
		if _, err = r.Read(t.Context(), 4, 5, 8, store.OGCTilesAPIInnerSettings{}); !errors.Is(err, ErrEmpty) {
			t.Fatal(err)
		}
		if _, err = r.Read(t.Context(), 4, 8, 5, store.OGCTilesAPIInnerSettings{MaxTileBytes: 1}); !errors.Is(err, ErrLimit) {
			t.Fatal(err)
		}
		if err = r.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if f.directories.used != 0 || len(f.files) != 0 {
		t.Fatal("leaked reader")
	}
}

func TestS3Range(t *testing.T) {
	data, err := os.ReadFile(fixture(t, "sample.pmtiles"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/bucket/map.pmtiles" || r.Header.Get("Authorization") == "" || r.Header.Get("Range") == "" {
			t.Error("expected signed, ranged GET")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(w, r, "file", time.Time{}, bytes.NewReader(data))
	}))
	defer server.Close()
	t.Setenv("AWS_ACCESS_KEY_ID", "testing")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "testing")
	pathpolicy.Configure([]string{"s3://bucket/**"})
	f := NewFactory(conf.Config{TileArchives: conf.TileArchives{S3Endpoint: server.URL, S3UsePathStyle: true, S3Region: "us-east-1"}})
	reader, err := f.Open(t.Context(), service("s3://bucket/map.pmtiles", store.ServiceTypePMTiles))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	b, err := reader.Read(context.Background(), 4, 8, 5, store.OGCTilesAPIInnerSettings{})
	if err != nil || !bytes.Contains(b, []byte("roads")) {
		t.Fatal(err)
	}
}
