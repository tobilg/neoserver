package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tobilg/neoserver/internal/projection"
)

const projectionMigration = `
ALTER TABLE workspaces ADD COLUMN projection_settings JSON;
ALTER TABLE layers ADD COLUMN target_crs VARCHAR;
ALTER TABLE layers ADD COLUMN projection_override JSON;
ALTER TABLE coverages ADD COLUMN target_crs VARCHAR;
ALTER TABLE coverages ADD COLUMN projection_override JSON;
ALTER TABLE layer_groups ADD COLUMN projection_override JSON;`

var ErrProjectionConflict = errors.New("publication changed during projection validation")

type ProjectionStore interface {
	GetProjectionSettings(context.Context, string) (projection.Settings, error)
	UpdateProjectionSettings(context.Context, string, projection.Settings) error
}

// Attach restrictions to their owning rows. Deleting a resource or rolling
// back an import then removes its restrictions in the same transaction.
type workspaceProjections struct {
	PreferredReadCRS  string   `json:"preferred_read_crs,omitempty"`
	AdditionalReadCRS []string `json:"additional_read_crs,omitempty"`
	HasOverrides      bool     `json:"has_overrides,omitempty"`
}

func (s *DuckDBStore) GetProjectionSettings(ctx context.Context, id string) (projection.Settings, error) {
	var result projection.Settings
	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var raw sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT capabilities_revision, projection_settings::VARCHAR FROM workspaces WHERE id=?", id).Scan(&result.Revision, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrNotFound
	}
	if err != nil || !raw.Valid {
		return result, err
	}
	var spec workspaceProjections
	if err = json.Unmarshal([]byte(raw.String), &spec); err != nil {
		return result, err
	}
	result.PreferredReadCRS = spec.PreferredReadCRS
	result.AdditionalReadCRS = spec.AdditionalReadCRS
	if !spec.HasOverrides {
		return result, nil
	}
	rows, err := tx.QueryContext(ctx, `
 SELECT projection_override::VARCHAR FROM layers WHERE projection_override IS NOT NULL AND service_id IN (SELECT id FROM services WHERE workspace_id=?)
 UNION ALL SELECT projection_override::VARCHAR FROM coverages WHERE projection_override IS NOT NULL AND workspace_id=?
 UNION ALL SELECT projection_override::VARCHAR FROM layer_groups WHERE projection_override IS NOT NULL AND workspace_id=? ORDER BY 1`, id, id, id)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var item projection.Override
		var data string
		if err = rows.Scan(&data); err != nil {
			return result, err
		}
		if err = json.Unmarshal([]byte(data), &item); err != nil {
			return result, err
		}
		result.ResourceOverrides = append(result.ResourceOverrides, item)
	}
	return result, rows.Err()
}

var projectionOwners = map[string]struct{ table, condition string }{
	"layer":    {"layers", "service_id IN (SELECT id FROM services WHERE workspace_id=?)"},
	"coverage": {"coverages", "workspace_id=?"},
	"group":    {"layer_groups", "workspace_id=?"},
}

// Revision is the publication sequence, so a concurrent source, grid or layer
// change also invalidates a reviewed candidate. Use the single catalog writer.
func (s *DuckDBStore) UpdateProjectionSettings(ctx context.Context, id string, in projection.Settings) error {
	data, err := json.Marshal(workspaceProjections{in.PreferredReadCRS, in.AdditionalReadCRS, len(in.ResourceOverrides) > 0})
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE workspaces SET projection_settings=?, capabilities_revision=capabilities_revision+1, updated_at=current_timestamp WHERE id=? AND capabilities_revision=?`, string(data), id, in.Revision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrProjectionConflict
	}
	for _, owner := range projectionOwners {
		if _, err = tx.ExecContext(ctx, "UPDATE "+owner.table+" SET projection_override=NULL WHERE projection_override IS NOT NULL AND "+owner.condition, id); err != nil {
			return err
		}
	}
	// Bind one JSON array per owner, independent of catalog size. Count
	// matches so stale, duplicate and foreign IDs roll back the entire edit.
	batches := make(map[string][]projection.Override)
	seen := make(map[[2]string]bool)
	for _, item := range in.ResourceOverrides {
		if _, ok := projectionOwners[item.Kind]; !ok {
			return fmt.Errorf("unknown resource kind %q", item.Kind)
		}
		key := [2]string{item.Kind, item.ID}
		if seen[key] {
			return ErrProjectionConflict
		}
		seen[key] = true
		batches[item.Kind] = append(batches[item.Kind], item)
	}
	for kind, items := range batches {
		owner := projectionOwners[kind]
		b, err := json.Marshal(items)
		if err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, "UPDATE "+owner.table+` SET projection_override=patch.payload
    FROM (SELECT value AS payload, json_extract_string(value,'$.id') AS resource_id FROM json_each(?::JSON)) patch
    WHERE id=patch.resource_id AND `+owner.condition, string(b), id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != int64(len(items)) {
			return ErrProjectionConflict
		}
	}
	return tx.Commit()
}
