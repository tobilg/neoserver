// Package tilearchive reads immutable, prebuilt WebMercatorQuad tiles.
package tilearchive

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/datasource/pathpolicy"
	"github.com/tobilg/neoserver/internal/store"
	_ "golang.org/x/image/webp"
)

const MVT = "application/vnd.mapbox-vector-tile"

var (
	ErrEmpty       = errors.New("empty archive tile")
	ErrInvalid     = errors.New("invalid archive data")
	ErrLimit       = errors.New("archive limit exceeded")
	ErrUnavailable = errors.New("archive unavailable")
)

type Factory struct {
	rangeClient  func() *http.Client
	config       conf.TileArchives
	limits       limits
	files, reads chan struct{}
	directories  directoryCache
}

type limits struct{ bytes, features, vertices int }

func fallback(i, def int) int {
	if i > 0 {
		return i
	}
	return def
}

func NewFactory(cfg conf.Config) *Factory {
	a := cfg.TileArchives
	a.MaxMetadataBytes = fallback(a.MaxMetadataBytes, 2<<20)
	a.MaxDirectoryBytes = fallback(a.MaxDirectoryBytes, 4<<20)
	a.ReadTimeoutMS = fallback(a.ReadTimeoutMS, 10000)
	return &Factory{
		rangeClient: pathpolicy.RangeClient,
		config:      a,
		limits: limits{
			bytes:    fallback(cfg.Tiles.MaxTileBytes, 10<<20),
			features: fallback(cfg.Tiles.MaxFeatures, 50000),
			vertices: fallback(cfg.Tiles.MaxVertices, 5000000),
		},
		files:       make(chan struct{}, fallback(a.MaxOpenFiles, 128)),
		reads:       make(chan struct{}, fallback(a.MaxConcurrentReads, 8)),
		directories: directoryCache{budget: a.DirectoryCacheBytes},
	}
}

type Reader struct {
	factory   *Factory
	id        string
	kind      store.ServiceType
	meta      store.ArchiveMetadata
	source    source
	lease     *pathpolicy.Lease
	transport string
	layerIDs  map[string]bool
	once      sync.Once
	closeErr  error
}

type source interface {
	tile(context.Context, int, int, int, int) ([]byte, error)
	close() error
}

func (r *Reader) ID() string              { return r.id }
func (r *Reader) Type() store.ServiceType { return r.kind }
func (r *Reader) Health(ctx context.Context) error {
	if src, ok := r.source.(*pmtiles); ok && src.file.stale.Load() {
		return ErrUnavailable
	}
	return ctx.Err()
}
func (r *Reader) Metadata() store.ArchiveMetadata { return r.meta }
func (r *Reader) Close() error {
	r.once.Do(func() {
		defer func() { <-r.factory.files }()
		if r.lease != nil {
			defer r.lease.Release()
		}
		if r.source != nil {
			r.closeErr = r.source.close()
		}
	})
	return r.closeErr
}

func Location(svc *store.Service) (*url.URL, error) {
	var c struct {
		Path string `json:"path"`
	}
	d := json.NewDecoder(bytes.NewReader(svc.ConnectionInfo))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(&struct{}{}) != io.EOF || strings.TrimSpace(c.Path) == "" || c.Path != strings.TrimSpace(c.Path) || strings.ContainsAny(c.Path, "?#%\\\x00") {
		return nil, errors.New("expected a plain archive path without options")
	}
	u, err := url.Parse(c.Path)
	if err != nil || u.User != nil || u.Opaque != "" || u.Path == "" || (u.Scheme != "" && u.RawPath != "") || (u.Scheme == "" && u.Host != "") {
		return nil, errors.New("invalid archive location")
	}
	if u.Scheme != "" && (svc.Type != store.ServiceTypePMTiles || (u.Scheme != "https" && u.Scheme != "s3") || u.Host == "" || (u.Scheme == "s3" && u.Port() != "")) {
		return nil, errors.New("only PMTiles supports remote HTTPS or S3 paths")
	}
	if svc.CacheSettings != nil {
		return nil, errors.New("archive services do not accept tile cache settings")
	}
	if pathpolicy.Check(c.Path) != nil {
		return nil, errors.New("archive location outside allowed paths")
	}
	return u, nil
}

func (f *Factory) Open(ctx context.Context, svc *store.Service) (*Reader, error) {
	loc, err := Location(svc)
	if err != nil {
		return nil, err
	}
	select {
	case f.files <- struct{}{}:
	default:
		return nil, ErrLimit
	}
	r := &Reader{factory: f, id: svc.ID, kind: svc.Type, transport: loc.Scheme}
	if r.transport == "" {
		r.transport = "local"
	}
	success := false
	defer func() {
		if !success {
			r.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(f.config.ReadTimeoutMS)*time.Millisecond)
	defer cancel()
	select {
	case f.reads <- struct{}{}:
		defer func() { <-f.reads }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if loc.Scheme == "" {
		r.lease, err = pathpolicy.Acquire(ctx, loc.Path)
		if err != nil {
			return nil, ErrUnavailable
		}
		info, err := os.Stat(r.lease.Path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("archive must be an accessible regular file")
		}
	}
	var sample []byte
	if svc.Type == store.ServiceTypeMBTiles {
		sample, err = r.openMB(ctx)
	} else {
		sample, err = r.openPM(ctx, loc)
	}
	if err != nil {
		return nil, err
	}
	if err = normalize(&r.meta); err != nil {
		return nil, err
	}
	if r.meta.Format == MVT {
		r.layerIDs = make(map[string]bool, len(r.meta.Layers))
		for _, layer := range r.meta.Layers {
			r.layerIDs[layer.ID] = true
		}
	}
	if _, err = r.validate(sample, f.limits); err != nil {
		return nil, fmt.Errorf("invalid sample tile: %w", err)
	}
	success = true
	return r, nil
}

func normalize(m *store.ArchiveMetadata) error {
	m.Matrix = "WebMercatorQuad"
	if m.MinZoom < 0 || m.MaxZoom > 31 || m.MinZoom > m.MaxZoom {
		return errors.New("invalid archive zoom range")
	}
	if len(m.Bounds) == 0 {
		m.Bounds = []float64{-180, -85.05112878, 180, 85.05112878}
		m.Warnings = append(m.Warnings, "Missing bounds. Using the full Web Mercator extent.")
	}
	b := m.Bounds
	if len(b) != 4 || !validPoint(b) || !validPoint(b[2:]) || b[1] > b[3] {
		return errors.New("invalid archive bounds")
	}
	if len(m.Center) != 3 || !validPoint(m.Center) || !(m.Center[2] >= float64(m.MinZoom) && m.Center[2] <= float64(m.MaxZoom)) {
		m.Center = nil
	}
	if m.Format == MVT {
		if len(m.Layers) == 0 {
			return errors.New("vector_layers with source layer IDs required")
		}
		seen := map[string]bool{}
		for i, l := range m.Layers {
			if strings.TrimSpace(l.ID) == "" || seen[l.ID] {
				return errors.New("missing or duplicate vector layer ID")
			}
			seen[l.ID] = true
			if l.Fields == nil {
				m.Layers[i].Fields = map[string]string{}
			}
		}
	} else {
		m.Layers = nil
	}
	return nil
}

func validPoint(p []float64) bool { return p[0] >= -180 && p[0] <= 180 && p[1] >= -90 && p[1] <= 90 }

func (r *Reader) Read(ctx context.Context, z, x, y int, settings store.OGCTilesAPIInnerSettings) (result []byte, readErr error) {
	start := time.Now()
	defer func() { r.observe(ctx, start, len(result), readErr) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if z < r.meta.MinZoom || z > r.meta.MaxZoom || x < 0 || y < 0 || x >= 1<<z || y >= 1<<z {
		return nil, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.factory.config.ReadTimeoutMS)*time.Millisecond)
	defer cancel()
	select {
	case r.factory.reads <- struct{}{}:
		defer func() { <-r.factory.reads }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	l := r.factory.limits
	l.bytes = min(l.bytes, fallback(settings.MaxTileBytes, l.bytes))
	l.features = min(l.features, fallback(settings.MaxFeatures, l.features))
	l.vertices = min(l.vertices, fallback(settings.MaxVertices, l.vertices))
	data, err := r.source.tile(ctx, z, x, y, l.bytes)
	if err != nil {
		return nil, err
	}
	return r.validate(data, l)
}

func (r *Reader) validate(b []byte, l limits) ([]byte, error) {
	if len(b) > l.bytes {
		return nil, ErrLimit
	}
	if r.kind == store.ServiceTypeMBTiles && r.meta.Format == MVT && bytes.HasPrefix(b, []byte{31, 139}) {
		var err error
		if b, err = inflate(b, l.bytes); err != nil {
			return nil, err
		}
	}
	if r.meta.Format == MVT {
		return b, validateVector(b, l, r.layerIDs)
	}
	cfg, name, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || "image/"+name != r.meta.Format || cfg.Width != 256 || cfg.Height != 256 {
		return nil, errors.New("expected 256x256 raster matching the declared format")
	}
	return b, nil
}

// An archive block is an independent gzip stream. Reuse the decompressor's
// window, never its input, output or validation state.
type inflater struct {
	input  bytes.Reader
	reader gzip.Reader
}

var inflaters = sync.Pool{New: func() any { return new(inflater) }}

func inflate(b []byte, limit int) ([]byte, error) {
	z := inflaters.Get().(*inflater)
	z.input.Reset(b)
	if err := z.reader.Reset(&z.input); err != nil {
		return nil, ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(&z.reader, int64(limit)+1))
	closeErr := z.reader.Close()
	if err != nil {
		return nil, ErrInvalid
	}
	if len(data) > limit {
		return nil, ErrLimit
	}
	if closeErr != nil {
		return nil, ErrInvalid
	}
	z.input.Reset(nil)
	inflaters.Put(z)
	return data, nil
}
