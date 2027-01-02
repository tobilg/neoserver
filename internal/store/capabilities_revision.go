package store

import (
	"context"
	"database/sql"
)

// CapabilitiesRevisionStore exposes the durable workspace metadata sequence.
type CapabilitiesRevisionStore interface {
	GetCapabilitiesRevision(context.Context, string) (int64, error)
}

func (s *DuckDBStore) GetCapabilitiesRevision(ctx context.Context, workspaceID string) (int64, error) {
	var revision int64
	err := s.read.QueryRowContext(ctx, "SELECT capabilities_revision FROM workspaces WHERE id = ?", workspaceID).Scan(&revision)
	if err == sql.ErrNoRows {
		return 0, ErrNotFound
	}
	return revision, err
}

// execCapabilitiesMutation changes catalog metadata and its sequence in the
// same transaction. Resolve ownership before deletion as well as insertion.
// The selector is an internal SQL statement, never client input.
func (s *DuckDBStore) execCapabilitiesMutation(ctx context.Context, selector string, owner any, query string, args ...any) (sql.Result, error) {
	return s.execPublicationMutation(ctx, nil, selector, owner, query, args...)
}

// The catalog has a single writer connection. Checking inside the same
// transaction as the write also serializes competing imports and renames.
type publicationName struct{ kind, id, publicID string }

func checkPublication(ctx context.Context, tx *sql.Tx, ws string, name publicationName) error {
	var conflict bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM layers l JOIN services s ON l.service_id=s.id
 WHERE s.workspace_id=? AND l.public_id=? AND NOT (?='layer' AND l.id=?)
 UNION ALL SELECT 1 FROM coverages WHERE workspace_id=? AND public_id=? AND NOT (?='coverage' AND id=?)
 UNION ALL SELECT 1 FROM tile_archives WHERE workspace_id=? AND public_id=? AND NOT (?='tile_archive' AND id=?)
 UNION ALL SELECT 1 FROM layer_groups WHERE workspace_id=? AND public_id=? AND NOT (?='group' AND id=?))`,
		ws, name.publicID, name.kind, name.id, ws, name.publicID, name.kind, name.id, ws, name.publicID, name.kind, name.id, ws, name.publicID, name.kind, name.id).Scan(&conflict)
	if err != nil {
		return err
	}
	if conflict {
		return ErrDuplicateKey
	}
	return nil
}

func (s *DuckDBStore) execPublicationMutation(ctx context.Context, name *publicationName, selector string, owner any, query string, args ...any) (sql.Result, error) {
	return s.execCheckedPublicationMutation(ctx, 0, name, selector, owner, query, args...)
}

func (s *DuckDBStore) execCheckedPublicationMutation(ctx context.Context, expected int64, name *publicationName, selector string, owner any, query string, args ...any) (sql.Result, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var workspaceID string
	if selector != "" {
		err = tx.QueryRowContext(ctx, selector, owner).Scan(&workspaceID)
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
	}
	if expected != 0 {
		var revision int64
		if err = tx.QueryRowContext(ctx, "SELECT capabilities_revision FROM workspaces WHERE id=?", workspaceID).Scan(&revision); err != nil {
			return nil, err
		}
		if revision != expected {
			return nil, ErrProjectionConflict
		}
	}
	if name != nil {
		if err := checkPublication(ctx, tx, workspaceID, *name); err != nil {
			return nil, err
		}
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if selector == "" {
		_, err = tx.ExecContext(ctx, "UPDATE workspaces SET capabilities_revision = capabilities_revision + 1")
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE workspaces SET capabilities_revision = capabilities_revision + 1 WHERE id = ?", workspaceID)
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}
