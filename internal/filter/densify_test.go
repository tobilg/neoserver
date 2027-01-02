package filter

import (
	"strings"
	"testing"
)

func TestDensifyBounded(t *testing.T) {
	const line = "LINESTRING(6 50,12 50)"
	if got, err := DensifyWKT(line, 4326, 4326); err != nil || got != line {
		t.Fatalf("native: %s %v", got, err)
	}
	got, err := DensifyWKT(line, 4326, 25832)
	if err != nil || !strings.Contains(got, ",9 50,") {
		t.Fatalf("missing central meridian: %v", err)
	}
	if _, err = DensifyWKT("LINESTRING("+strings.Repeat("6 50,", 16384)+"12 50)", 4326, 25832); err == nil {
		t.Fatal("excessive vertices accepted")
	}
}
