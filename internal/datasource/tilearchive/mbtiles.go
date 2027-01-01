package tilearchive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/mattn/go-sqlite3"
)

// Pin a single read-only connection for the entire generation. Lazy pool
// expansion could otherwise reopen the same filename after an atomic rename.
type mbtiles struct {
	db   *sql.DB
	conn *sql.Conn
}

func (m *mbtiles) close() error {
	if m.conn != nil {
		m.conn.Close()
	}
	return m.db.Close()
}

func (r *Reader) openMB(ctx context.Context) ([]byte, error) {
	u := url.URL{Scheme: "file", Path: r.lease.Path, RawQuery: "mode=ro&immutable=1&_query_only=1"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return nil, ErrUnavailable
	}
	db.SetMaxOpenConns(1)
	m := &mbtiles{db: db}
	r.source = m
	if m.conn, err = db.Conn(ctx); err != nil {
		return nil, ErrUnavailable
	}
	size := r.factory.config.MaxMetadataBytes
	if err = m.conn.Raw(func(c any) error {
		sc := c.(*sqlite3.SQLiteConn)
		sc.SetLimit(sqlite3.SQLITE_LIMIT_LENGTH, max(size, r.factory.limits.bytes)+4096)
		sc.SetLimit(sqlite3.SQLITE_LIMIT_ATTACHED, 0)
		return nil
	}); err != nil {
		return nil, ErrUnavailable
	}
	if _, err = m.conn.ExecContext(ctx, "PRAGMA trusted_schema=OFF; PRAGMA temp_store=MEMORY"); err != nil {
		return nil, ErrInvalid
	}
	rows, err := m.conn.QueryContext(ctx, "SELECT name,value FROM metadata LIMIT 1025")
	if err != nil {
		return nil, errors.New("MBTiles metadata unavailable")
	}
	defer rows.Close()
	values := map[string]string{}
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) != nil {
			return nil, ErrInvalid
		}
		size -= len(k) + len(v)
		if size < 0 || len(values) >= 1024 {
			return nil, ErrLimit
		}
		if _, ok := values[k]; ok {
			return nil, ErrInvalid
		}
		values[k] = v
	}
	if rows.Err() != nil {
		return nil, ErrInvalid
	}
	meta := &r.meta
	switch values["format"] {
	case "pbf", "mvt":
		meta.Format = MVT
	case "jpg", "jpeg":
		meta.Format = "image/jpeg"
	case "png", "webp":
		meta.Format = "image/" + values["format"]
	default:
		return nil, errors.New("unsupported MBTiles format")
	}
	if scheme := values["scheme"]; scheme != "" && scheme != "tms" {
		return nil, errors.New("MBTiles must use TMS rows")
	}
	meta.Attribution = values["attribution"]
	if meta.Format == MVT {
		var doc struct {
			Layers json.RawMessage `json:"vector_layers"`
		}
		if json.Unmarshal([]byte(values["json"]), &doc) != nil || json.Unmarshal(doc.Layers, &meta.Layers) != nil {
			return nil, errors.New("invalid MBTiles vector_layers metadata")
		}
	}
	if meta.Bounds, err = numbers(values["bounds"]); err != nil {
		return nil, ErrInvalid
	}
	meta.Center, _ = numbers(values["center"])
	for _, z := range []struct {
		name, query string
		dest        *int
	}{
		{"minzoom", "SELECT min(zoom_level) FROM tiles", &meta.MinZoom},
		{"maxzoom", "SELECT max(zoom_level) FROM tiles", &meta.MaxZoom},
	} {
		if value := values[z.name]; value != "" {
			*z.dest, err = strconv.Atoi(value)
		} else {
			err = m.conn.QueryRowContext(ctx, z.query).Scan(z.dest)
		}
		if err != nil {
			return nil, ErrInvalid
		}
	}
	var plan string
	var id, parent, unused int
	err = m.conn.QueryRowContext(ctx, "EXPLAIN QUERY PLAN "+lookup, 0, 0, 0, 0).Scan(&id, &parent, &unused, &plan)
	if err != nil {
		return nil, errors.New("invalid MBTiles tile relation")
	}
	if strings.Contains(plan, "SCAN ") {
		meta.Warnings = append(meta.Warnings, "Check the tile coordinate index. SQLite reported a scan.")
	}
	return m.query(ctx, r.factory.limits.bytes, "SELECT substr(tile_data,1,?) FROM tiles LIMIT 1", r.factory.limits.bytes+1)
}

func numbers(raw string) ([]float64, error) {
	if raw == "" {
		return nil, nil
	}
	parts := strings.SplitN(raw, ",", 5)
	out := make([]float64, len(parts))
	for i, s := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

const lookup = "SELECT substr(tile_data,1,?) FROM tiles WHERE zoom_level=? AND tile_column=? AND tile_row=? LIMIT 1"

func (m *mbtiles) tile(ctx context.Context, z, x, y, limit int) ([]byte, error) {
	return m.query(ctx, limit, lookup, limit+1, z, x, (1<<z)-1-y)
}
func (m *mbtiles) query(ctx context.Context, limit int, q string, args ...any) ([]byte, error) {
	var b []byte
	err := m.conn.QueryRowContext(ctx, q, args...).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrEmpty
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	if len(b) > limit {
		return nil, ErrLimit
	}
	return b, nil
}
