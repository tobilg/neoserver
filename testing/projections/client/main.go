// Command client measures alternating loopback HTTP batches for interleave.mjs.
// One long-lived transport serves both sides, independent of fixture setup,
// IPC and writing samples. Timings include draining the decoded response.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

type batch struct {
	URL                string
	Count, Concurrency int
	Uncached           bool
}

type sample struct {
	MS    float64 `json:"ms"`
	Bytes int64   `json:"bytes"`
	Cache string  `json:"cache"`
}

func main() {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.MaxIdleConnsPerHost = 64
	tr.MaxIdleConns = 128
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	scanner := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var b batch
		if err := json.Unmarshal(scanner.Bytes(), &b); err != nil {
			log.Fatal(err)
		}
		u, err := url.Parse(b.URL)
		if err != nil || u.Hostname() != "127.0.0.1" || u.Scheme != "http" || b.Count <= 0 || b.Concurrency <= 0 {
			log.Fatal("invalid loopback batch")
		}
		samples := make([]sample, b.Count)
		var next atomic.Int64
		var wg sync.WaitGroup
		start := time.Now()
		for range min(b.Concurrency, b.Count) {
			wg.Go(func() {
				var head [512]byte
				for {
					i := next.Add(1) - 1
					if i >= int64(b.Count) {
						return
					}
					s, err := measure(client, b, head[:])
					if err != nil {
						log.Fatal(err)
					}
					samples[i] = s
				}
			})
		}
		wg.Wait()
		elapsed := float64(time.Since(start)) / float64(time.Millisecond)
		if err := enc.Encode(map[string]any{"samples": samples, "elapsed": elapsed}); err != nil {
			log.Fatal(err)
		}
	}
	if err := scanner.Err(); err != nil {
		log.Fatal(err)
	}
}

func measure(client *http.Client, b batch, head []byte) (sample, error) {
	start := time.Now()
	req, err := http.NewRequest(http.MethodGet, b.URL, nil)
	if err != nil {
		return sample{}, err
	}
	if b.Uncached {
		req.Header.Set("Cache-Control", "no-store")
	}
	resp, err := client.Do(req)
	if err != nil {
		return sample{}, err
	}
	defer resp.Body.Close()
	n, err := io.ReadFull(resp.Body, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return sample{}, err
	}
	size, err := io.Copy(io.Discard, resp.Body)
	if err != nil {
		return sample{}, err
	}
	ms := float64(time.Since(start)) / float64(time.Millisecond)
	cache := resp.Header.Get("X-Cache")
	if resp.StatusCode != 200 || n == 0 || bytes.Contains(head[:n], []byte("ExceptionReport")) || bytes.Contains(head[:n], []byte("ServiceException")) || b.Uncached && cache == "HIT" {
		return sample{}, fmt.Errorf("unexpected response from %s (status %d, cache %s)", b.URL, resp.StatusCode, cache)
	}
	return sample{ms, int64(n) + size, cache}, nil
}
