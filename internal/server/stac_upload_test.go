package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tobilg/neoserver/internal/identity"
)

func TestSTACUploadExtendsTransportDeadline(t *testing.T) {
	t.Setenv("NEOSRV_STAC_UPLOADIDLETIMEOUTSEC", "1")
	t.Setenv("NEOSRV_STAC_MAXUPLOADBYTES", "512")
	f := newSTACTestServer(t)
	f.createCollection(t, "scenes", false, nil)
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.srv.http.Handler.ServeHTTP(w, r.WithContext(identity.WithIdentity(r.Context(), stacSuperAdmin)))
	}))
	ts.Config.ReadTimeout = 250 * time.Millisecond
	ts.Config.WriteTimeout = f.srv.http.WriteTimeout
	ts.Config.ReadHeaderTimeout = f.srv.http.ReadHeaderTimeout
	ts.Start()
	defer ts.Close()
	client := ts.Client()
	client.Timeout = 12 * time.Second
	url := ts.URL + "/base/api/v1/workspaces/one/stac/imports?collection_id=scenes"
	for _, delay := range []time.Duration{0, 500 * time.Millisecond, 1500 * time.Millisecond} {
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			data := stacItemJSON("scenes", "one")
			io.WriteString(writer, data[:25])
			time.Sleep(delay)
			io.WriteString(writer, data[25:])
		}()
		start := time.Now()
		res, err := client.Post(url, "application/x-ndjson", reader)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		t.Logf("delay=%v status=%v elapsed=%v readTimeout=%v", delay, res.StatusCode, time.Since(start), ts.Config.ReadTimeout)
		want := http.StatusCreated
		if delay > time.Second {
			want = http.StatusRequestTimeout
		}
		if res.StatusCode != want {
			t.Errorf("STAC upload returned %d, want %d", res.StatusCode, want)
		}
	}

	res, err := client.Post(url, "application/x-ndjson", strings.NewReader(stacItemJSON("scenes", "large")+strings.Repeat(" ", 512)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized STAC upload returned %d", res.StatusCode)
	}
	jobs, err := f.srv.stac.Catalog.Jobs(t.Context(), f.one.ID)
	if err != nil {
		t.Fatal(err)
	}
	failed := 0
	for _, job := range jobs {
		if job.Status == "failed" {
			failed++
		}
	}
	if failed != 2 {
		t.Fatalf("expected timeout and oversized upload marked failed, got %d", failed)
	}
}
