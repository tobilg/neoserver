package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
)

const (
	ServiceTypeMBTiles ServiceType = "mbtiles"
	ServiceTypePMTiles ServiceType = "pmtiles"
)

func (t ServiceType) IsTileArchive() bool { return t == ServiceTypeMBTiles || t == ServiceTypePMTiles }

type ArchiveLayer struct {
	ID          string            `json:"id"`
	Description string            `json:"description,omitempty"`
	Fields      map[string]string `json:"fields"`
	MinZoom     *int              `json:"minzoom,omitempty"`
	MaxZoom     *int              `json:"maxzoom,omitempty"`
}

type ArchiveMetadata struct {
	Format      string         `json:"format"`
	Matrix      string         `json:"tile_matrix_set"`
	MinZoom     int            `json:"minzoom"`
	MaxZoom     int            `json:"maxzoom"`
	Bounds      []float64      `json:"bounds"`
	Center      []float64      `json:"center,omitempty"`
	Attribution string         `json:"attribution,omitempty"`
	Layers      []ArchiveLayer `json:"vector_layers,omitempty"`
	Warnings    []string       `json:"warnings,omitempty"`
}

type TileArchive struct {
	ID           string          `json:"id"`
	WorkspaceID  string          `json:"workspace_id"`
	ServiceID    string          `json:"service_id"`
	PublicID     string          `json:"public_id"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	Enabled      bool            `json:"enabled"`
	Public       bool            `json:"public"`
	AllowedRoles []string        `json:"allowed_roles"`
	Metadata     ArchiveMetadata `json:"metadata"`
	Generation   int64           `json:"generation"`
}

const archiveSchema = `
CREATE TABLE IF NOT EXISTS tile_archives (
 id VARCHAR PRIMARY KEY, workspace_id VARCHAR NOT NULL, service_id VARCHAR NOT NULL UNIQUE,
 public_id VARCHAR NOT NULL, title VARCHAR NOT NULL, description VARCHAR NOT NULL,
 enabled BOOLEAN NOT NULL, public BOOLEAN NOT NULL, allowed_roles JSON NOT NULL,
 metadata JSON NOT NULL, generation BIGINT NOT NULL,
 created_at TIMESTAMP DEFAULT current_timestamp, updated_at TIMESTAMP DEFAULT current_timestamp,
 UNIQUE(workspace_id, public_id)
);
`

type ArchiveStore interface {
	GetTileArchive(context.Context, string, string) (*TileArchive, error)
	SaveTileArchive(context.Context, *TileArchive, bool) error
	DeleteTileArchive(context.Context, string, string) error
}

func (s *DuckDBStore) GetTileArchive(ctx context.Context, ws, id string) (*TileArchive, error) {
	a := &TileArchive{WorkspaceID: ws, ServiceID: id}
	var roles, meta string
	err := s.read.QueryRowContext(ctx, `SELECT id,public_id,title,description,enabled,public,allowed_roles::VARCHAR,metadata::VARCHAR,generation FROM tile_archives WHERE workspace_id=? AND service_id=?`, ws, id).Scan(&a.ID, &a.PublicID, &a.Title, &a.Description, &a.Enabled, &a.Public, &roles, &meta, &a.Generation)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(roles), &a.AllowedRoles); err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(meta), &a.Metadata); err != nil {
		return nil, err
	}
	return a, nil
}

func (s *DuckDBStore) SaveTileArchive(ctx context.Context, a *TileArchive, create bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var valid bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM services WHERE id=? AND workspace_id=? AND type IN ('mbtiles','pmtiles') AND NOT EXISTS (SELECT 1 FROM catalog_deletions WHERE target_id IN (?,?) AND status IN ('pending','running','failed')))`, a.ServiceID, a.WorkspaceID, a.ServiceID, a.WorkspaceID).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrNotFound
	}
	if create {
		a.ID = uuid.NewString()
		a.Generation = 1
	}
	if err = checkPublication(ctx, tx, a.WorkspaceID, publicationName{"tile_archive", a.ID, a.PublicID}); err != nil {
		return err
	}
	q := `UPDATE tile_archives SET public_id=?,title=?,description=?,enabled=?,public=?,allowed_roles=?,metadata=?,generation=?,updated_at=current_timestamp WHERE id=? AND workspace_id=? AND service_id=?`
	if create {
		q = `INSERT INTO tile_archives (public_id,title,description,enabled,public,allowed_roles,metadata,generation,id,workspace_id,service_id) VALUES (?,?,?,?,?,?,?,?,?,?,?)`
	}
	result, err := tx.ExecContext(ctx, q, a.PublicID, a.Title, a.Description, a.Enabled, a.Public, nullableJSON(a.AllowedRoles), nullableJSON(a.Metadata), a.Generation, a.ID, a.WorkspaceID, a.ServiceID)
	if err != nil {
		if strings.Contains(err.Error(), "Duplicate key") {
			return ErrDuplicateKey
		}
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	if _, err = tx.ExecContext(ctx, "UPDATE workspaces SET capabilities_revision=capabilities_revision+1 WHERE id=?", a.WorkspaceID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *DuckDBStore) DeleteTileArchive(ctx context.Context, ws, id string) error {
	result, err := s.execCapabilitiesMutation(ctx, "SELECT id FROM workspaces WHERE id=?", ws, "DELETE FROM tile_archives WHERE workspace_id=? AND service_id=?", ws, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
