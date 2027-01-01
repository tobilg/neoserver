package tilearchive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/datasource/pathpolicy"
	"github.com/tobilg/neoserver/internal/store"
)

func TestHTTPSGeneration(t *testing.T) {
	data, err := os.ReadFile(fixture(t, "sample.pmtiles"))
	if err != nil {
		t.Fatal(err)
	}
	// Padding simulates an object much larger than the requested tile and directory.
	data = append(data, make([]byte, 1<<20)...)
	var replaced atomic.Bool
	var requests atomic.Int64
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) > 1 && r.Header.Get("If-Match") != `"one"` {
			t.Error("missing precondition")
		}
		if r.Header.Get("Range") == "" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("unbounded read")
		}
		if replaced.Load() {
			w.WriteHeader(412)
			return
		}
		w.Header().Set("ETag", `"one"`)
		http.ServeContent(w, r, "map.pmtiles", time.Time{}, bytes.NewReader(data))
	}))
	defer origin.Close()
	pathpolicy.Configure([]string{"https://example.test/tiles/**"})
	f := NewFactory(conf.Config{TileArchives: conf.TileArchives{DirectoryCacheBytes: 1024}})
	f.rangeClient = func() *http.Client {
		client := origin.Client()
		client.Transport = redirectTransport{client.Transport, strings.TrimPrefix(origin.URL, "https://")}
		return client
	}
	r, err := f.Open(t.Context(), service("https://example.test/tiles/map.pmtiles", store.ServiceTypePMTiles))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	before := requests.Load()
	_, err = r.Read(t.Context(), 4, 8, 5, store.OGCTilesAPIInnerSettings{})
	if err != nil || requests.Load()-before != 1 {
		t.Fatal(err, requests.Load()-before)
	}
	replaced.Store(true)
	for range 2 {
		if _, err = r.Read(t.Context(), 4, 8, 5, store.OGCTilesAPIInnerSettings{}); err == nil {
			t.Fatal("mixed versions")
		}
	}
	if requests.Load()-before != 2 {
		t.Fatal("reused invalid generation")
	}
}

type redirectTransport struct {
	http.RoundTripper
	host string
}

func (rt redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.URL.Host = rt.host
	return rt.RoundTripper.RoundTrip(r)
}

func TestRangeValidation(t *testing.T) {
	for _, test := range []struct {
		code            int
		span, tag, body string
	}{
		{200, "bytes 1-2/4", `"one"`, "ab"},
		{206, "bytes 2-3/4", `"one"`, "ab"},
		{206, "bytes 1-2/4", `W/"one"`, "ab"},
		{206, "bytes 1-2/4", `"one"`, "a"},
		{206, "bytes 1-2/4", `"one"`, "abc"},
	} {
		o := object{get: func(context.Context, string, string) (*http.Response, error) {
			return &http.Response{StatusCode: test.code, Body: io.NopCloser(strings.NewReader(test.body)), Header: http.Header{"Content-Range": {test.span}, "Etag": {test.tag}}}, nil
		}}
		if _, err := o.remote(t.Context(), section{1, 2}); err == nil {
			t.Fatal(test)
		}
	}
}

func TestMinIOArchive(t *testing.T) {
	endpoint := os.Getenv("NEOSRV_MINIO_ENDPOINT")
	if endpoint == "" {
		t.Skip("requires disposable MinIO")
	}
	const region = "us-east-1"
	bucket := "archives-" + uuid.NewString()
	key := "test.pmtiles"
	cfg, err := config.LoadDefaultConfig(t.Context(), config.WithRegion(region))
	if err != nil {
		t.Fatal(err)
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) { o.BaseEndpoint = &endpoint; o.UsePathStyle = true })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for {
		_, err = client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &bucket})
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	defer client.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: &bucket})
	put := func(name string) {
		data, err := os.ReadFile(fixture(t, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = client.PutObject(ctx, &s3.PutObjectInput{Bucket: &bucket, Key: &key, Body: bytes.NewReader(data), ContentType: aws.String("application/vnd.pmtiles")}); err != nil {
			t.Fatal(err)
		}
	}
	put("sample.pmtiles")
	defer client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &bucket, Key: &key})
	pathpolicy.Configure([]string{fmt.Sprintf("s3://%s/**", bucket)})
	f := NewFactory(conf.Config{TileArchives: conf.TileArchives{S3Endpoint: endpoint, S3Region: region, S3UsePathStyle: true}})
	reader, err := f.Open(ctx, service("s3://"+bucket+"/"+key, store.ServiceTypePMTiles))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	b, err := reader.Read(ctx, 4, 8, 5, store.OGCTilesAPIInnerSettings{})
	if err != nil || len(b) != 91 {
		t.Fatal(err, len(b))
	}
	put("raster.pmtiles")
	if _, err = reader.Read(ctx, 4, 8, 5, store.OGCTilesAPIInnerSettings{}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("replacement", err)
	}
}

func TestArchiveLocationAndRedirectPolicy(t *testing.T) {
	pathpolicy.Configure([]string{"https://example.test/tiles/**", "s3://bucket/tiles/**"})
	for _, path := range []string{"http://example.test/tiles/public", "https://example.test/tiles/m.pmtiles?secret=1", "https://user:pass@example.test/tiles/x", "https://example.test/tiles/../other", "s3://other/tiles/file", "s3://bucket/elsewhere/file", "https://localhost/tiles/a"} {
		if _, err := Location(service(path, store.ServiceTypePMTiles)); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	if _, err := Location(service("https://example.test/tiles/map", store.ServiceTypeMBTiles)); err == nil {
		t.Fatal("remote SQLite")
	}
	client := pathpolicy.RangeClient()
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		url     string
		allowed bool
	}{
		{"https://example.test/tiles/v2", true},
		{"https://example.test/private/v2", false},
		{"https://other.test/tiles/v2", false},
		{"https://example.test/tiles/v2?sig=secret", false},
		{"http://example.test/tiles/v2", false},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if (client.CheckRedirect(req, nil) == nil) != tc.allowed {
			t.Errorf("redirect %s", tc.url)
		}
	}
}

func TestRemoteFailureNeverBecomesSparse(t *testing.T) {
	for _, status := range []int{401, 403, 404, 412, 500} {
		o := object{etag: `"old"`, size: 100, get: func(context.Context, string, string) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: http.NoBody}, nil
		}}
		if _, err := o.remote(t.Context(), section{0, 1}); err == nil || errors.Is(err, ErrEmpty) {
			t.Fatal(status, err)
		}
		if o.stale.Load() != (status == 412) {
			t.Fatal("unexpected generation state", status)
		}
	}
}
