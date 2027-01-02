package tilearchive

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/HugoSmits86/nativewebp"
	"github.com/tobilg/neoserver/internal/conf"
	"github.com/tobilg/neoserver/internal/datasource/pathpolicy"
	"github.com/tobilg/neoserver/internal/store"
)

func TestRasterProfiles(t *testing.T) {
	dir := t.TempDir()
	pathpolicy.Configure([]string{dir + "/**"})
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	f := NewFactory(conf.Config{TileArchives: conf.TileArchives{MaxOpenFiles: 1, DirectoryCacheBytes: 1024}})
	for i, format := range []string{"png", "jpeg", "webp"} {
		var buf bytes.Buffer
		var err error
		switch format {
		case "png":
			err = png.Encode(&buf, img)
		case "jpeg":
			err = jpeg.Encode(&buf, img, nil)
		case "webp":
			err = nativewebp.Encode(&buf, img, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, format+".mbtiles")
		db, err := sql.Open("sqlite3", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("CREATE TABLE metadata(name,value); CREATE TABLE tiles(zoom_level,tile_column,tile_row,tile_data, PRIMARY KEY(zoom_level,tile_column,tile_row))"); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("INSERT INTO metadata VALUES('format',?)", format); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("INSERT INTO tiles VALUES(1,0,1,?)", buf.Bytes()); err != nil {
			t.Fatal(err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}

		// A v3 root references an uncompressed leaf. A run covers Hilbert IDs 1 and 2.
		leaf := binary.AppendUvarint([]byte{1, 1, 2}, uint64(buf.Len()))
		leaf = append(leaf, 1)
		root := []byte{1, 1, 0, byte(len(leaf)), 1}
		header := make([]byte, 127)
		copy(header, "PMTiles\x03")
		for j, value := range []int{127, len(root), 127 + len(root), 2, 129 + len(root), len(leaf), 129 + len(root) + len(leaf), buf.Len(), 2, 1, 1} {
			binary.LittleEndian.PutUint64(header[8+j*8:], uint64(value))
		}
		copy(header[96:], []byte{1, 1, 1, byte(2 + i), 1, 1})
		pm := filepath.Join(dir, format+".pmtiles")
		if err = os.WriteFile(pm, bytes.Join([][]byte{header, root, []byte("{}"), leaf, buf.Bytes()}, nil), 0600); err != nil {
			t.Fatal(err)
		}
		for _, svc := range []*store.Service{service(path, store.ServiceTypeMBTiles), service(pm, store.ServiceTypePMTiles)} {
			r, err := f.Open(t.Context(), svc)
			if err != nil {
				t.Fatal(svc.Type, format, err)
			}
			for _, y := range []int{0, 1} {
				b, err := r.Read(t.Context(), 1, 0, y, store.OGCTilesAPIInnerSettings{})
				if svc.Type == store.ServiceTypeMBTiles && y == 1 && errors.Is(err, ErrEmpty) {
					continue
				}
				if err != nil || !bytes.Equal(b, buf.Bytes()) {
					t.Fatal(svc.Type, format, y, err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err = r.Read(ctx, 1, 0, 0, store.OGCTilesAPIInnerSettings{}); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if r.Close() != nil || r.Close() != nil {
				t.Fatal("close")
			}
		}
	}
}

func TestInvalidDirectoryAndCompression(t *testing.T) {
	for _, b := range [][]byte{{}, {0}, {1, 0, 1, 1, 0}, {1, 0, 1, 1, 1, 2}, {2, 0, 1, 2, 1, 1, 1, 1, 0}, {128, 128, 128, 128, 128, 128, 128, 128, 128, 128}} {
		if _, err := decodeDirectory(b, 2048); err == nil {
			t.Fatalf("accepted %x", b)
		}
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Write(make([]byte, 16384))
	gz.Close()
	if _, err := inflate(buf.Bytes(), 1024); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

func BenchmarkArchive(b *testing.B) {
	dir, err := filepath.Abs("../../../testing/fixtures/tilearchives")
	if err != nil {
		b.Fatal(err)
	}
	pathpolicy.Configure([]string{dir + "/**"})
	f := NewFactory(conf.Config{TileArchives: conf.TileArchives{DirectoryCacheBytes: 1 << 20}})
	for _, kind := range []store.ServiceType{store.ServiceTypeMBTiles, store.ServiceTypePMTiles} {
		svc := service(filepath.Join(dir, "sample."+string(kind)), kind)
		b.Run(string(kind)+"/open", func(b *testing.B) {
			for b.Loop() {
				r, err := f.Open(b.Context(), svc)
				if err != nil {
					b.Fatal(err)
				}
				r.Close()
			}
		})
		r, err := f.Open(b.Context(), svc)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(string(kind)+"/warm", func(b *testing.B) {
			for b.Loop() {
				if _, err := r.Read(b.Context(), 4, 8, 5, store.OGCTilesAPIInnerSettings{}); err != nil {
					b.Fatal(err)
				}
			}
		})
		r.Close()
	}
}

func TestInflateIndependentStreams(t *testing.T) {
	compressed := func(data string) []byte {
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		if _, err := z.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	a, b := compressed("one"), compressed("second")
	bad := bytes.Clone(b)
	bad[len(bad)-8] ^= 1
	for range 4 {
		first, err := inflate(a, 3)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := inflate(bad, 6); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		if _, err := inflate(b, 5); !errors.Is(err, ErrLimit) {
			t.Fatal(err)
		}
		second, err := inflate(b, 6)
		if err != nil || string(first) != "one" || string(second) != "second" {
			t.Fatal(first, second, err)
		}
		both, err := inflate(append(bytes.Clone(a), b...), 9)
		if err != nil || string(both) != "onesecond" {
			t.Fatal(both, err)
		}
	}
}
