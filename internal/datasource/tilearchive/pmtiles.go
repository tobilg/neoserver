package tilearchive

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"sort"
	"sync"

	"github.com/tobilg/neoserver/internal/store"
)

// PMTiles v3 has independent compression for indexes and payloads.
// https://github.com/protomaps/PMTiles/blob/main/spec/v3/spec.md
type section struct{ offset, size uint64 }
type entry struct{ id, run, length, offset uint64 }
type pmtiles struct {
	file                   *object
	factory                *Factory
	root, leaves, tiles    section
	internalGzip, tileGzip bool
}

type directoryKey struct {
	file *object
	section
}
type directoryCache struct {
	sync.Mutex
	budget, used int
	entries      map[directoryKey][]entry
}

func (p *pmtiles) close() error {
	c := &p.factory.directories
	c.Lock()
	for k, v := range c.entries {
		if k.file == p.file {
			delete(c.entries, k)
			c.used -= len(v) * 32
		}
	}
	c.Unlock()
	return p.file.close()
}

func (r *Reader) openPM(ctx context.Context, u *url.URL) ([]byte, error) {
	obj, err := r.factory.object(ctx, u, r.lease)
	if err != nil {
		return nil, err
	}
	p := &pmtiles{factory: r.factory, file: obj}
	r.source = p
	b, err := obj.read(ctx, section{0, 127}, 127, false)
	if err != nil {
		return nil, err
	}
	if string(b[:7]) != "PMTiles" || b[7] != 3 {
		return nil, errors.New("expected PMTiles version 3")
	}
	read := func(i int) section {
		return section{binary.LittleEndian.Uint64(b[i:]), binary.LittleEndian.Uint64(b[i+8:])}
	}
	p.root, p.leaves, p.tiles = read(8), read(40), read(56)
	meta := read(24)
	for _, s := range []section{p.root, p.leaves, p.tiles, meta} {
		if s.size > 0 && (s.offset < 127 || !s.within(obj.size)) {
			return nil, ErrInvalid
		}
	}
	if !p.root.within(16384) {
		return nil, ErrInvalid
	}
	if (b[97] != 1 && b[97] != 2) || (b[98] != 1 && b[98] != 2) {
		return nil, errors.New("only gzip and uncompressed PMTiles are supported")
	}
	p.internalGzip, p.tileGzip = b[97] == 2, b[98] == 2
	if b[99] < 1 || b[99] > 4 {
		return nil, errors.New("unsupported PMTiles format")
	}
	coord := func(i int) float64 { return float64(int32(binary.LittleEndian.Uint32(b[i:]))) / 1e7 }
	r.meta = store.ArchiveMetadata{Format: []string{"", MVT, "image/png", "image/jpeg", "image/webp"}[b[99]], MinZoom: int(b[100]), MaxZoom: int(b[101]), Bounds: []float64{coord(102), coord(106), coord(110), coord(114)}, Center: []float64{coord(119), coord(123), float64(b[118])}}
	if meta.size > 0 {
		data, err := obj.read(ctx, meta, p.factory.config.MaxMetadataBytes, p.internalGzip)
		if err != nil {
			return nil, err
		}
		var doc struct {
			Layers      []store.ArchiveLayer `json:"vector_layers"`
			Attribution string               `json:"attribution"`
			MinZoom     json.Number          `json:"minzoom"`
			MaxZoom     json.Number          `json:"maxzoom"`
		}
		if json.Unmarshal(data, &doc) != nil {
			return nil, errors.New("invalid PMTiles metadata")
		}
		// Converters may retain MBTiles metadata as decimal strings.
		minZoom, minErr := doc.MinZoom.Int64()
		maxZoom, maxErr := doc.MaxZoom.Int64()
		if (doc.MinZoom != "" && (minErr != nil || minZoom != int64(r.meta.MinZoom))) || (doc.MaxZoom != "" && (maxErr != nil || maxZoom != int64(r.meta.MaxZoom))) {
			return nil, errors.New("PMTiles zoom metadata disagrees with header")
		}
		r.meta.Layers, r.meta.Attribution = doc.Layers, doc.Attribution
	}
	return p.lookup(ctx, 0, r.factory.limits.bytes, true)
}

func (s section) within(size uint64) bool { return s.offset <= size && s.size <= size-s.offset }

func (p *pmtiles) tile(ctx context.Context, z, x, y, limit int) ([]byte, error) {
	return p.lookup(ctx, tileID(z, x, y), limit, false)
}

// Hilbert distance plus the size of all preceding zoom levels.
func tileID(z, x, y int) uint64 {
	d := (uint64(1)<<(2*z) - 1) / 3
	for s := (1 << z) >> 1; s > 0; s >>= 1 {
		rx, ry := 0, 0
		if x&s != 0 {
			rx = 1
		}
		if y&s != 0 {
			ry = 1
		}
		d += uint64(s * s * ((3 * rx) ^ ry))
		if ry == 0 {
			if rx != 0 {
				x = s - 1 - x
				y = s - 1 - y
			}
			x, y = y, x
		}
	}
	return d
}

func (p *pmtiles) lookup(ctx context.Context, id uint64, limit int, sample bool) ([]byte, error) {
	if p.file.stale.Load() {
		return nil, ErrUnavailable
	}
	dir := p.root
	for range 4 {
		entries, err := p.directory(ctx, dir)
		if err != nil {
			return nil, err
		}
		i := 0
		if !sample {
			i = sort.Search(len(entries), func(i int) bool { return entries[i].id > id }) - 1
			if i < 0 {
				return nil, ErrEmpty
			}
		}
		e := entries[i]
		part := section{e.offset, e.length}
		if e.run == 0 {
			if !part.within(p.leaves.size) {
				return nil, ErrInvalid
			}
			dir = section{p.leaves.offset + e.offset, e.length}
			continue
		}
		if !sample && id-e.id >= e.run {
			return nil, ErrEmpty
		}
		if !part.within(p.tiles.size) {
			return nil, ErrInvalid
		}
		return p.file.read(ctx, section{p.tiles.offset + e.offset, e.length}, limit, p.tileGzip)
	}
	return nil, ErrInvalid
}

func (p *pmtiles) directory(ctx context.Context, s section) ([]entry, error) {
	c := &p.factory.directories
	k := directoryKey{p.file, s}
	c.Lock()
	found := c.entries[k]
	c.Unlock()
	if found != nil {
		return found, nil
	}
	limit := p.factory.config.MaxDirectoryBytes
	b, err := p.file.read(ctx, s, limit, p.internalGzip)
	if err != nil {
		return nil, err
	}
	entries, err := decodeDirectory(b, limit)
	if err != nil {
		return nil, err
	}
	// A shared budget covers all generations, including retiring readers.
	cost := len(entries) * 32
	if cost <= c.budget {
		c.Lock()
		if c.entries == nil {
			c.entries = make(map[directoryKey][]entry)
		}
		if _, ok := c.entries[k]; !ok {
			for old, v := range c.entries {
				if c.used+cost <= c.budget {
					break
				}
				delete(c.entries, old)
				c.used -= len(v) * 32
			}
			c.entries[k] = entries
			c.used += cost
		}
		c.Unlock()
	}
	return entries, nil
}

func decodeDirectory(b []byte, limit int) ([]entry, error) {
	read := func() (uint64, bool) {
		v, n := binary.Uvarint(b)
		if n <= 0 {
			return 0, false
		}
		b = b[n:]
		return v, true
	}
	count, ok := read()
	if !ok || count == 0 || count > uint64(len(b)/4) || count > uint64(limit/32) {
		return nil, ErrInvalid
	}
	result := make([]entry, int(count))
	var id, end uint64
	for column := range 4 {
		for i := range result {
			e := &result[i]
			v, ok := read()
			if !ok {
				return nil, ErrInvalid
			}
			switch column {
			case 0:
				if v > math.MaxUint64-id || (i > 0 && v == 0) {
					return nil, ErrInvalid
				}
				id += v
				e.id = id
			case 1:
				if v > math.MaxUint64-e.id || (v > 0 && i+1 < len(result) && e.id+v > result[i+1].id) {
					return nil, ErrInvalid
				}
				e.run = v
			case 2:
				e.length = v
			case 3:
				if v == 0 {
					if i == 0 {
						return nil, ErrInvalid
					}
					e.offset = end
				} else {
					e.offset = v - 1
				}
				if e.length > math.MaxUint64-e.offset {
					return nil, ErrInvalid
				}
				end = e.offset + e.length
			}
		}
	}
	if len(b) > 0 {
		return nil, ErrInvalid
	}
	return result, nil
}
