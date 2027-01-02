// Package gridcatalog shares the catalog reload path between startup and
// administrative changes. The registry swap is atomic for all usable grids.
package gridcatalog

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/tiles"
)

func Reload(ctx context.Context, catalog store.TileMatrixSetStore, logger *slog.Logger) error {
	publish, err := Prepare(ctx, catalog, logger, nil)
	if err != nil {
		return err
	}
	publish()
	return nil
}

// Prepare validates all runtime definitions before changing durable state.
// An unavailable or malformed record cannot leave a half-published catalog.
func Prepare(ctx context.Context, catalog store.TileMatrixSetStore, logger *slog.Logger, replacement *tiles.TileMatrixSetDefinition) (func(), error) {
	records, err := catalog.ListTileMatrixSets(ctx)
	if err != nil {
		return nil, fmt.Errorf("load custom tile matrix sets: %w", err)
	}
	defs := make([]*tiles.TileMatrixSetDefinition, 0, len(records))
	if replacement != nil {
		defs = append(defs, replacement)
	}
	for _, record := range records {
		if replacement != nil && record.ID == replacement.ID {
			continue
		}
		var d tiles.TileMatrixSetDefinition
		if err := json.Unmarshal(record.Definition, &d); err != nil {
			return nil, fmt.Errorf("decode custom tile matrix set %q: %w", record.ID, err)
		}
		if d.ID != record.ID {
			return nil, fmt.Errorf("mismatched tile matrix set identifier %q", record.ID)
		}
		srid, err := crs.Parse(d.CRS)
		if err != nil {
			return nil, fmt.Errorf("invalid stored grid CRS for %q", d.ID)
		}
		if srid != 3857 && srid != 4326 {
			if _, err = crs.Resolve(d.CRS); err != nil {
				if logger != nil {
					logger.Warn("regional tile grid unavailable, check the installed PROJ database", "grid", d.ID, "srid", srid)
				}
				continue
			}
		}
		defs = append(defs, &d)
	}
	return tiles.PrepareCustomTileMatrixSets(defs)
}
