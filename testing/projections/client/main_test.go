package main

import (
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMeasure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hit":
			w.Header().Set("X-Cache", "HIT")
		case "/uncached":
			if r.Header.Get("Cache-Control") != "no-store" {
				t.Error("missing no-store")
			}
		case "/exception":
			fmt.Fprint(w, "<ExceptionReport/>")
			return
		case "/empty":
			return
		case "/error":
			http.Error(w, "error", 500)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		fmt.Fprint(z, strings.Repeat("x", 700))
		z.Close()
	}))
	defer srv.Close()
	for _, tc := range []struct {
		path         string
		uncached, ok bool
	}{
		{"/hit", false, true}, {"/uncached", true, true}, {"/hit", true, false}, {"/exception", false, false}, {"/empty", false, false}, {"/error", false, false},
	} {
		got, err := measure(srv.Client(), batch{URL: srv.URL + tc.path, Uncached: tc.uncached}, make([]byte, 512))
		if (err == nil) != tc.ok || tc.ok && (got.Bytes != 700 || got.MS <= 0 || tc.path == "/hit" && got.Cache != "HIT") {
			t.Errorf("%+v => %+v %v", tc, got, err)
		}
	}
}
