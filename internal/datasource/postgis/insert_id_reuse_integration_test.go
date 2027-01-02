package postgis

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/store"
)

// A client that deletes a feature and re-inserts it (as the OGC WFS 2.0 test
// suite does to restore its fixture) must get the same identifier back, while
// identifiers the sequence has not issued yet must never be accepted.
func TestLiveInsertReusesPreviouslyIssuedID(t *testing.T) {
	cfg := liveInsertConfig(t)
	ds, err := New("insert-id-reuse", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, ddl := range []string{
		`DROP TABLE IF EXISTS public.insert_id_reuse, public.insert_id_reuse_always`,
		`CREATE TABLE public.insert_id_reuse (id SERIAL PRIMARY KEY, name TEXT, geom geometry(Point, 4326) NOT NULL)`,
		`CREATE TABLE public.insert_id_reuse_always (id INTEGER GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name TEXT, geom geometry(Point, 4326) NOT NULL)`,
	} {
		if _, err := ds.pool.Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = ds.pool.Exec(context.Background(), `DROP TABLE IF EXISTS public.insert_id_reuse, public.insert_id_reuse_always`)
	})

	const point = `<gml:Point xmlns:gml="http://www.opengis.net/gml/3.2" srsName="urn:ogc:def:crs:EPSG::4326"><gml:pos>1 2</gml:pos></gml:Point>`
	feature := func(name, preferred string) []datasource.FeatureData {
		return []datasource.FeatureData{{PreferredID: preferred, Properties: map[string]interface{}{"name": name}, Geometry: point, GeometrySRID: 4326}}
	}
	insert := func(w datasource.FeatureWriter, layer, name, preferred string) string {
		t.Helper()
		ids, err := w.Insert(ctx, layer, feature(name, preferred))
		if err != nil {
			t.Fatalf("insert %s (preferred %q): %v", name, preferred, err)
		}
		if len(ids) != 1 {
			t.Fatalf("insert %s returned %v", name, ids)
		}
		return ids[0]
	}

	const layer = "public.insert_id_reuse"
	for _, want := range []string{"1", "2", "3"} {
		if got := insert(ds, layer, "seed", ""); got != want {
			t.Fatalf("seed id = %s, want %s", got, want)
		}
	}
	if got := insert(ds, layer, "taken", "2"); got != "4" {
		t.Fatalf("identifier held by another row: got %s, want generated 4", got)
	}
	if _, err := ds.pool.Exec(ctx, `DELETE FROM public.insert_id_reuse WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if got := insert(ds, layer, "restored", "2"); got != "2" {
		t.Fatalf("restored feature id = %s, want 2", got)
	}
	if got := insert(ds, layer, "future", "999"); got != "5" {
		t.Fatalf("identifier not yet issued: got %s, want generated 5", got)
	}
	for _, preferred := range []string{"abc", "-1", "0", "2; DROP TABLE public.insert_id_reuse"} {
		if got := insert(ds, layer, "invalid", preferred); got == preferred {
			t.Fatalf("invalid preferred identifier %q was accepted", preferred)
		}
	}

	// Inside a WFS transaction the probe must not disturb the outer transaction.
	if _, err := ds.pool.Exec(ctx, `DELETE FROM public.insert_id_reuse WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	err = ds.AtomicWrite(ctx, func(w datasource.FeatureWriter) error {
		if got := insert(w, layer, "restored-in-tx", "3"); got != "3" {
			t.Errorf("restored feature id in transaction = %s, want 3", got)
		}
		if got := insert(w, layer, "taken-in-tx", "3"); got == "3" {
			t.Errorf("identifier reused twice in one transaction")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("atomic write: %v", err)
	}
	var count int
	if err := ds.pool.QueryRow(ctx, `SELECT count(*) FROM public.insert_id_reuse WHERE id IN (2, 3)`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("restored rows = %d: %v", count, err)
	}

	if _, err := ds.pool.Exec(ctx, "DELETE FROM public.insert_id_reuse WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan string, 2)
	for range 2 {
		go func() {
			<-start
			ids, err := ds.Insert(ctx, layer, feature("contended", "1"))
			if err != nil || len(ids) != 1 {
				t.Errorf("concurrent insert: %v %v", ids, err)
				results <- ""
				return
			}
			results <- ids[0]
		}()
	}
	close(start)
	if a, b := <-results, <-results; (a == "1") == (b == "1") {
		t.Fatalf("expected one restoration, got %q and %q", a, b)
	}
	if _, err := ds.pool.Exec(ctx, "ALTER SEQUENCE public.insert_id_reuse_id_seq CACHE 10"); err != nil {
		t.Fatal(err)
	}
	session, err := ds.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Release()
	var issued int
	if err := session.QueryRow(ctx, "SELECT nextval('public.insert_id_reuse_id_seq')").Scan(&issued); err != nil {
		t.Fatal(err)
	}
	reserved := strconv.Itoa(issued + 1)
	if got := insert(ds, layer, "cached", reserved); got == reserved {
		t.Fatal("restored a reserved ID")
	}
	if err := session.QueryRow(ctx, "INSERT INTO public.insert_id_reuse(geom) VALUES (ST_SetSRID(ST_Point(1,2),4326)) RETURNING id").Scan(&issued); err != nil || strconv.Itoa(issued) != reserved {
		t.Fatalf("reserved insert: %d %v", issued, err)
	}

	// GENERATED ALWAYS rejects explicit values, so the preference is ignored.
	const always = "public.insert_id_reuse_always"
	insert(ds, always, "seed", "")
	insert(ds, always, "seed", "")
	if _, err := ds.pool.Exec(ctx, `DELETE FROM public.insert_id_reuse_always WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if got := insert(ds, always, "always", "1"); got != "3" {
		t.Fatalf("GENERATED ALWAYS id = %s, want generated 3", got)
	}
}

func liveInsertConfig(t *testing.T) Config {
	t.Helper()
	dsn := os.Getenv("NEOSRV_POSTGIS_SQL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostGIS fixture")
	}
	parsed, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test connection configuration")
	}
	cfg := DefaultConfig()
	cfg.Host = parsed.ConnConfig.Host
	cfg.Port = int(parsed.ConnConfig.Port)
	cfg.User = parsed.ConnConfig.User
	cfg.Password = parsed.ConnConfig.Password
	cfg.Database = parsed.ConnConfig.Database
	cfg.SSLMode = "disable"
	return cfg
}
func TestLiveSharedPoolLimits(t *testing.T) {
	defaults := liveInsertConfig(t)
	defaults.MaxOpenConns = 3
	defaults.MaxIdleConns = 1
	factory := ServiceFactory(defaults, 2)
	svc := &store.Service{ID: "first", Type: store.ServiceTypePostGIS, ConnectionInfo: json.RawMessage(`{"schemas":["custom"]}`)}
	source, err := factory(svc)
	if err != nil {
		t.Fatal(err)
	}
	ds := source.(*DataSource)
	defer ds.Close()
	for _, pool := range []*pgxpool.Pool{ds.pool, ds.sqlViewPool} {
		if cfg := pool.Config(); cfg.MinConns != 0 || cfg.MaxConns != 3 {
			t.Fatalf("unexpected pool limits: %d/%d", cfg.MinConns, cfg.MaxConns)
		}
	}
	if ds.sqlViewPool.Stat().TotalConns() != 0 {
		t.Fatal("read-only pool connected before first use")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var readOnly string
	if err := ds.sqlViewPool.QueryRow(ctx, "SHOW transaction_read_only").Scan(&readOnly); err != nil || readOnly != "on" {
		t.Fatalf("restricted pool: %q %v", readOnly, err)
	}
	svc.ID = "second"
	svc.ConnectionInfo = json.RawMessage(`{"max_idle_conns":0}`)
	if other, err := factory(svc); err == nil {
		other.Close()
		t.Fatal("aggregate limit ignored")
	}
	ds.Close()
	other, err := factory(svc)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if other.(*DataSource).schemas[0] != "public" || ds.schemas[0] != "custom" {
		t.Fatal("schema defaults leaked between services")
	}
	for other.(*DataSource).pool.Stat().TotalConns() != 0 {
		select {
		case <-ctx.Done():
			t.Fatal("explicit zero idle limit ignored")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestLiveProjectedWritesAndRollback(t *testing.T) {
	ds, err := New("projection-writes", liveInsertConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	layer := "public.test_projected_writes_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if _, err := ds.pool.Exec(ctx, "CREATE TABLE "+layer+" (id SERIAL PRIMARY KEY, geom geometry(Point,4326) NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	defer ds.pool.Exec(context.Background(), "DROP TABLE "+layer)
	feature := func(x string) datasource.FeatureData {
		return datasource.FeatureData{GeometrySRID: 32632, Geometry: `<gml:Point xmlns:gml="http://www.opengis.net/gml/3.2" srsName="EPSG:32632"><gml:pos>` + x + ` 0</gml:pos></gml:Point>`}
	}
	read := func() {
		t.Helper()
		var ok bool
		if err := ds.pool.QueryRow(ctx, "SELECT count(*)=1 AND bool_and(ST_DWithin(geom,ST_SetSRID(ST_Point(9,0),4326),1e-8)) FROM "+layer).Scan(&ok); err != nil || !ok {
			t.Fatalf("expected one point at (9,0): %v", err)
		}
	}
	if err := ds.AtomicWrite(ctx, func(w datasource.FeatureWriter) error {
		_, err := w.Insert(ctx, layer, []datasource.FeatureData{feature("500000")})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	read()
	if err := ds.AtomicWrite(ctx, func(w datasource.FeatureWriter) error {
		f := feature("600000")
		if _, err := w.Update(ctx, layer, map[string]any{"geom": datasource.GeometryValue{GML: f.Geometry, SRID: f.GeometrySRID}}, "id=$1", []any{1}); err != nil {
			return err
		}
		_, err := w.Replace(ctx, layer, feature("500000"), "id=$1", []any{1})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	read()
	deleted := 0
	if err := ds.AtomicWrite(ctx, func(w datasource.FeatureWriter) error {
		var err error
		deleted, err = w.Delete(ctx, layer, "ST_Intersects(geom,ST_Transform(ST_MakeEnvelope(499999,-1,500001,1,32632),4326))", nil)
		if err != nil {
			return err
		}
		_, err = w.Insert(ctx, layer, []datasource.FeatureData{feature("NaN")})
		return err
	}); err == nil || deleted != 1 {
		t.Fatalf("invalid geometry must roll back prior delete: deleted=%d err=%v", deleted, err)
	}
	read()
}
