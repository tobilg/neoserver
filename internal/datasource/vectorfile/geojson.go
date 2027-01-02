package vectorfile

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/tobilg/neoserver/internal/crs"
)

// Use only the already resolved, local service path. GDAL's GeoJSON open
// can materialize every feature just to ask for the layer's spatial reference.
func localGeoJSONSRID(ctx context.Context, path string) (int, string) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "unknown"
	}
	defer f.Close()
	return geoJSONSRID(ctx, f)
}

// ST_Read has already validated the file. Find root members without decoding
// features or buffering the array (even Decoder.Decode into a discarded
// RawMessage would buffer it). A legacy crs can follow the features member.
// Keep only a bounded prefix of each member, including across read boundaries.
func geoJSONSRID(ctx context.Context, r io.Reader) (int, string) {
	var buf [32 << 10]byte
	var member [8 << 10]byte
	depth, n := 0, 0
	quoted, escaped := false, false
	for ctx.Err() == nil {
		size, err := r.Read(buf[:])
		for _, c := range buf[:size] {
			if depth == 0 {
				if c == '{' {
					depth++
				}
				continue
			}
			if !quoted && depth == 1 && (c == ',' || c == '}') {
				key, err := json.NewDecoder(bytes.NewReader(member[:n])).Token()
				if err != nil {
					return 0, "unknown"
				}
				if key == "crs" {
					if n == len(member) {
						return 0, "unknown"
					}
					return legacyGeoJSONCRS(member[:n])
				}
				if c == '}' {
					return 4326, "format_default"
				}
				n = 0
				continue
			}
			if n < len(member) {
				member[n] = c
				n++
			}
			if quoted {
				if escaped {
					escaped = false
				} else if c == '\\' {
					escaped = true
				} else if c == '"' {
					quoted = false
				}
				continue
			}
			switch c {
			case '"':
				quoted = true
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
		if err != nil {
			break
		}
	}
	return 0, "unknown"
}

// A null or unrecognized declaration cannot safely inherit the format
// default. Never dereference a legacy linked CRS.
func legacyGeoJSONCRS(member []byte) (int, string) {
	var value struct {
		CRS struct {
			Type       string
			Properties struct {
				Name string
				Code json.Number
			}
		}
	}
	if json.Unmarshal(append(append([]byte{'{'}, member...), '}'), &value) != nil {
		return 0, "unknown"
	}
	props := value.CRS.Properties
	var code string
	switch strings.ToLower(value.CRS.Type) {
	case "name":
		code = props.Name
	case "epsg":
		code = "EPSG:" + props.Code.String()
	}
	if id, err := crs.Parse(code); err == nil {
		return id, "metadata"
	}
	return 0, "unknown"
}
