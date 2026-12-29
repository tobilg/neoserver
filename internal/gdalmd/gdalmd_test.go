package gdalmd_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tobilg/neoserver/internal/gdalmd"
)

// Keep this test independent of other datasource packages so it verifies that
// gdalmd brings its own GDAL link dependency.
func TestStandaloneMultidimensionalRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grid.vrt")
	const vrt = `<VRTDataset>
  <Group name="/">
    <Dimension name="sample" size="3"/>
    <Array name="values">
      <DataType>Float64</DataType>
      <DimensionRef ref="sample"/>
      <RegularlySpacedValues start="2" increment="3"/>
    </Array>
  </Group>
</VRTDataset>`
	if err := os.WriteFile(path, []byte(vrt), 0o600); err != nil {
		t.Fatal(err)
	}
	dataset, err := gdalmd.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dataset.Close(); err != nil {
			t.Error(err)
		}
	})
	names, err := dataset.ArrayNames()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"/values"}) {
		t.Fatalf("array names = %v, want [/values]", names)
	}
	values, err := dataset.ReadFloat64("/values", []uint64{0}, []uint64{3})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(values, []float64{2, 5, 8}) {
		t.Fatalf("values = %v, want [2 5 8]", values)
	}
}
