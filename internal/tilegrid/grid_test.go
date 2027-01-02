package tilegrid

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func matrix(z, n int, cell float64) Matrix {
	return Matrix{ID: strconv.Itoa(z), ScaleDenominator: cell / 0.00028, CellSize: cell, PointOfOrigin: []float64{-512, 512}, TileWidth: 256, TileHeight: 256, MatrixWidth: n, MatrixHeight: n}
}

func TestSparseImmutable(t *testing.T) {
	input := []Matrix{matrix(24, 4, 1), matrix(0, 1, 4), matrix(7, 2, 2)}
	g, err := Compile("Region-1.0", input, nil, 24)
	if err != nil {
		t.Fatal(err)
	}
	input[0].PointOfOrigin[0] = 42
	g.Levels()[0] = 99
	if !slices.Equal(g.Levels(), []int{0, 7, 24}) || g.Bounds() != [4]float64{-512, -512, 512, 512} {
		t.Fatal(g)
	}
	if _, ok := g.Lookup(1); ok {
		t.Fatal("found absent zoom")
	}
	l, ok := g.Lookup(24)
	if !ok || l.Bounds != g.Bounds() {
		t.Fatal(l)
	}
	w, n, err := g.Plan(0, 24, g.Bounds(), 21)
	if err != nil || n != 21 || len(w) != 3 || w[1].Zoom != 7 || w[2].Count() != 16 {
		t.Fatal(w, n, err)
	}
	for _, pair := range [][2]int{{1, 7}, {7, 23}, {24, 0}} {
		if _, _, err := g.Plan(pair[0], pair[1], g.Bounds(), 0); err == nil {
			t.Fatal(pair)
		}
	}
	if w, n, err := g.Plan(0, 24, g.Bounds(), 20); err == nil || w != nil || n != 0 {
		t.Fatal(w, n, err)
	}
	if w, n, err := g.Plan(0, 24, [4]float64{512, 0, 513, 10}, 0); err != nil || w != nil || n != 0 {
		t.Fatal(w, n, err)
	}
}

func TestHalfOpen(t *testing.T) {
	for _, cell := range []float64{1, 0.00123, 156543.033928041} {
		m := matrix(2, 11, cell)
		m.MatrixHeight = 8
		g, err := Compile("Grid", []Matrix{m}, nil, 24)
		if err != nil {
			t.Fatal(err)
		}
		l, _ := g.Lookup(2)
		for row := range l.Rows {
			for col := range l.Columns {
				b, err := l.TileBounds(col, row)
				if err != nil {
					t.Fatal(err)
				}
				if w, ok := l.Intersect(b); !ok || w != (Window{2, col, row, col, row}) {
					t.Fatal(w, b)
				}
				if col+1 < l.Columns {
					b[2] = math.Nextafter(b[2], math.Inf(1))
					if w, ok := l.Intersect(b); !ok || w.Count() != 2 {
						t.Fatal(w, b)
					}
				}
			}
		}
		for _, p := range [][2]int{{-1, 0}, {0, -1}, {11, 0}, {0, 8}} {
			if _, err := l.TileBounds(p[0], p[1]); err == nil {
				t.Fatal(p)
			}
		}
	}
}

func TestInvalid(t *testing.T) {
	tests := []struct {
		field  string
		change func(*Matrix)
	}{
		{"id", func(m *Matrix) { m.ID = "01" }},
		{"id", func(m *Matrix) { m.ID = "25" }},
		{"id", func(m *Matrix) { m.ID = "4" }},
		{"id", func(m *Matrix) { m.ID = "-1" }},
		{"cornerOfOrigin", func(m *Matrix) { m.CornerOfOrigin = "bottomLeft" }},
		{"pointOfOrigin", func(m *Matrix) { m.PointOfOrigin = nil }},
		{"pointOfOrigin", func(m *Matrix) { m.PointOfOrigin[1] = math.Inf(1) }},
		{"pointOfOrigin", func(m *Matrix) { m.PointOfOrigin[0] = math.MaxFloat64 }},
		{"cellSize", func(m *Matrix) { m.CellSize = math.NaN() }},
		{"cellSize", func(m *Matrix) { m.CellSize = 0 }},
		{"scaleDenominator", func(m *Matrix) { m.ScaleDenominator *= 1.00001 }},
		{"scaleDenominator", func(m *Matrix) { m.ScaleDenominator = math.Inf(1) }},
		{"tileWidth", func(m *Matrix) { m.TileWidth = 512 }},
		{"tileHeight", func(m *Matrix) { m.TileHeight = 0 }},
		{"matrixHeight", func(m *Matrix) { m.MatrixHeight = -1 }},
		{"matrixWidth", func(m *Matrix) { m.MatrixWidth = math.MaxInt }},
		{"matrixWidth", func(m *Matrix) { m.MatrixWidth = 1 << 32; m.MatrixHeight = 1 << 32 }},
	}
	for _, tt := range tests {
		m := matrix(0, 1, 1)
		tt.change(&m)
		if _, err := Compile("Grid", []Matrix{m}, nil, 3); err == nil || !strings.Contains(err.Error(), tt.field) {
			t.Fatalf("%+v: %v", m, err)
		}
	}
	m := matrix(0, 1, 1)
	for _, id := range []string{"", "..", "a/b", "a b", "a?", "a%2fb"} {
		if _, err := Compile(id, []Matrix{m}, nil, 24); err == nil {
			t.Fatal(id)
		}
	}
	if _, err := Compile("Grid", []Matrix{m, m}, nil, 24); err == nil {
		t.Fatal("duplicate id")
	}
}

func TestPaddedExtent(t *testing.T) {
	ms := []Matrix{matrix(0, 1, 4), matrix(1, 3, 2)}
	ms[0].ScaleDenominator *= 1.0000005
	for _, b := range []*[4]float64{nil, {}, {-513, 0, 1, 1}, {0, 0, 513, 1}, {0, 0, math.NaN(), 1}} {
		if _, err := Compile("Grid", ms, b, 24); err == nil || !strings.Contains(err.Error(), "boundingBox") {
			t.Fatal(b, err)
		}
	}
	b := [4]float64{-512, -512, 512, 512}
	g, err := Compile("Grid", ms, &b, 24)
	if err != nil {
		t.Fatal(err)
	}
	b[2] = 0
	if _, n, err := g.Plan(0, 1, [4]float64{-512, -1024, 1024, 512}, 0); err != nil || n != 5 {
		t.Fatal(n, err)
	}
}

func TestCheckedTotal(t *testing.T) {
	g, err := Compile("Huge", []Matrix{matrix(0, 1<<31, 1), matrix(1, 1<<31, 1)}, nil, 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, n, err := g.Plan(0, 0, g.Bounds(), 0); err != nil || n != 1<<62 {
		t.Fatal(n, err)
	}
	if _, _, err := g.Plan(0, 1, g.Bounds(), 0); err == nil {
		t.Fatal("overflow accepted")
	}
}
