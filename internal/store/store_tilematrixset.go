package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

type TileMatrixSetRecord struct {
	ID         string          `json:"id"`
	Definition json.RawMessage `json:"definition"`
	Revision   int64           `json:"revision"`
	Digest     string          `json:"digest"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

type TileMatrixSetStore interface {
	ListTileMatrixSets(context.Context) ([]*TileMatrixSetRecord, error)
	GetTileMatrixSet(context.Context, string) (*TileMatrixSetRecord, error)
	UpsertTileMatrixSet(context.Context, string, json.RawMessage, string) (*TileMatrixSetRecord, error)
	DeleteTileMatrixSet(context.Context, string) error
}

func scanTileMatrixSet(row interface{ Scan(...any) error }) (*TileMatrixSetRecord, error) {
	var item TileMatrixSetRecord
	var definition any
	if err := row.Scan(&item.ID, &definition, &item.Revision, &item.Digest, &item.CreatedAt, &item.UpdatedAt); err != nil {
		return nil, err
	}
	if err := decodeJSONValue(definition, &item.Definition); err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *DuckDBStore) ListTileMatrixSets(ctx context.Context) ([]*TileMatrixSetRecord, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id,definition_json,revision,digest,created_at,updated_at FROM tile_matrix_sets ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list tile matrix sets: %w", err)
	}
	defer rows.Close()
	var result []*TileMatrixSetRecord
	for rows.Next() {
		item, scanErr := scanTileMatrixSet(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *DuckDBStore) GetTileMatrixSet(ctx context.Context, id string) (*TileMatrixSetRecord, error) {
	item, err := scanTileMatrixSet(s.read.QueryRowContext(ctx, `SELECT id,definition_json,revision,digest,created_at,updated_at FROM tile_matrix_sets WHERE id=?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return item, err
}

// GridChange guards the interval between previewing a global grid and
// replacing it. Revision zero means create only. An in-use grid always
// requires confirmation of the reviewed revision before changing it.
type GridChange struct {
	Revision     int64
	ConfirmInUse bool
	Dependencies map[string]int64 // nil for legacy direct callers
}

type CheckedGridStore interface {
	UpsertCheckedGrid(context.Context, string, json.RawMessage, string, GridChange) (*TileMatrixSetRecord, error)
}

func (s *DuckDBStore) UpsertTileMatrixSet(ctx context.Context, id string, definition json.RawMessage, digest string) (*TileMatrixSetRecord, error) {
	return s.saveGrid(ctx, id, definition, digest, nil)
}
func (s *DuckDBStore) UpsertCheckedGrid(ctx context.Context, id string, definition json.RawMessage, digest string, guard GridChange) (*TileMatrixSetRecord, error) {
	return s.saveGrid(ctx, id, definition, digest, &guard)
}

const gridInUse = `EXISTS (SELECT 1 FROM workspaces WHERE json_contains(ogc_tiles_api_settings->'$.settings.tile_matrix_sets',to_json(?::VARCHAR)))`

func (s *DuckDBStore) saveGrid(ctx context.Context, id string, definition json.RawMessage, digest string, guard *GridChange) (*TileMatrixSetRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if guard != nil {
		var revision int64
		var used bool
		var previous string
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(max(revision),0),COALESCE(max(digest),''),`+gridInUse+` FROM tile_matrix_sets WHERE id=?`, id, id).Scan(&revision, &previous, &used)
		if err != nil {
			return nil, err
		}
		if guard.Dependencies != nil {
			rows, err := tx.QueryContext(ctx, `SELECT id, capabilities_revision FROM workspaces WHERE json_contains(ogc_tiles_api_settings->'$.settings.tile_matrix_sets',to_json(?::VARCHAR))`, id)
			if err != nil {
				return nil, err
			}
			count := 0
			for rows.Next() {
				var ws string
				var rev int64
				if err := rows.Scan(&ws, &rev); err != nil {
					rows.Close()
					return nil, err
				}
				if want, ok := guard.Dependencies[ws]; !ok || want != rev {
					rows.Close()
					return nil, ErrProjectionConflict
				}
				count++
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return nil, err
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
			if count != len(guard.Dependencies) {
				return nil, ErrProjectionConflict
			}
		}
		if revision != guard.Revision || (revision > 0 && used && previous != digest && !guard.ConfirmInUse) {
			return nil, ErrProjectionConflict
		}
	}
	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `INSERT INTO tile_matrix_sets(id,definition_json,revision,digest,created_at,updated_at)
 VALUES(?,?,1,?,?,?) ON CONFLICT(id) DO UPDATE SET definition_json=excluded.definition_json,
 revision=tile_matrix_sets.revision+1,digest=excluded.digest,updated_at=excluded.updated_at`, id, string(definition), digest, now, now)
	if err != nil {
		return nil, fmt.Errorf("upsert tile matrix set: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE workspaces SET capabilities_revision=capabilities_revision+1 WHERE json_contains(ogc_tiles_api_settings->'$.settings.tile_matrix_sets',to_json(?::VARCHAR))`, id); err != nil {
		return nil, err
	}
	result, err := scanTileMatrixSet(tx.QueryRowContext(ctx, `SELECT id,definition_json,revision,digest,created_at,updated_at FROM tile_matrix_sets WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

func (s *DuckDBStore) DeleteTileMatrixSet(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var used bool
	if err = tx.QueryRowContext(ctx, "SELECT "+gridInUse, id).Scan(&used); err != nil {
		return err
	}
	if used {
		return ErrProjectionConflict
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM tile_matrix_sets WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("delete tile matrix set: %w", err)
	}
	if count, err := result.RowsAffected(); err != nil {
		return err
	} else if count == 0 {
		return ErrNotFound
	}
	if _, err = tx.ExecContext(ctx, "UPDATE workspaces SET capabilities_revision=capabilities_revision+1"); err != nil {
		return err
	}
	return tx.Commit()
}
