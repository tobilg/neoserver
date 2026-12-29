package postgis

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/store"
)

// ServiceFactory shares one socket budget across primary and restricted
// pools, including temporary probes and overlapping service generations.
func ServiceFactory(defaults Config, maximum int) func(*store.Service) (datasource.DataSource, error) {
	var budget *connectionBudget
	if maximum > 0 {
		budget = &connectionBudget{limit: int64(maximum)}
	}
	return func(svc *store.Service) (datasource.DataSource, error) {
		if svc.Type != store.ServiceTypePostGIS {
			return datasource.CreateFromService(svc)
		}
		return fromService(svc, defaults, budget)
	}
}

type connectionBudget struct {
	limit int64
	used  atomic.Int64
}
type countedConn struct {
	net.Conn
	release func()
}

func (c *countedConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}

func (b *connectionBudget) wrap(dial pgconn.DialFunc) pgconn.DialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		// Waiting for another pool to retire an idle connection could hang a request.
		if b.used.Add(1) > b.limit {
			b.used.Add(-1)
			return nil, errors.New("PostGIS connection budget exhausted")
		}
		conn, err := dial(ctx, network, addr)
		if err != nil {
			b.used.Add(-1)
			return nil, err
		}
		return &countedConn{conn, sync.OnceFunc(func() { b.used.Add(-1) })}, nil
	}
}

func openPool(ctx context.Context, cfg *pgxpool.Config, maxIdle int) (*pgxpool.Pool, error) {
	// pgx's MinConns is a floor. Track returns explicitly because simultaneous
	// AfterRelease callbacks can all see the same IdleConns statistic.
	var mu sync.Mutex
	idle := make(map[*pgx.Conn]struct{})
	forget := func(conn *pgx.Conn) { mu.Lock(); delete(idle, conn); mu.Unlock() }
	cfg.BeforeAcquire = func(_ context.Context, conn *pgx.Conn) bool { forget(conn); return true }
	cfg.BeforeClose = forget
	cfg.AfterRelease = func(conn *pgx.Conn) bool {
		mu.Lock()
		defer mu.Unlock()
		if len(idle) >= maxIdle {
			return false
		}
		idle[conn] = struct{}{}
		return true
	}
	return pgxpool.NewWithConfig(ctx, cfg)
}
