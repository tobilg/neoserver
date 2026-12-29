package cache

import (
	"context"
	"fmt"
	"sync/atomic"

	"golang.org/x/sync/singleflight"
)

type cacheEpoch struct {
	id          uint64
	invalidated atomic.Bool
}

// FillToken captures a scope's generation before reading source data. Pass it
// to a Set method after a direct read, or use LoadBytes/LoadCount which do so
// automatically. Resetting a cache invalidates existing tokens.
type FillToken struct {
	manager *Manager
	kind    CacheType
	scope   string
	epoch   *cacheEpoch
}

func (m *Manager) BeginFill(kind CacheType, key string) FillToken {
	if m == nil {
		return FillToken{}
	}
	scope := cacheScope(key)
	m.epochMu.Lock()
	defer m.epochMu.Unlock()
	if m.epochs == nil {
		m.epochs = make(map[CacheType]map[string]*cacheEpoch)
	}
	if m.epochs[kind] == nil {
		m.epochs[kind] = make(map[string]*cacheEpoch)
	}
	epoch := m.epochs[kind][scope]
	if epoch == nil {
		epoch = &cacheEpoch{id: m.generation.Add(1)}
		m.epochs[kind][scope] = epoch
	}
	return FillToken{manager: m, kind: kind, scope: scope, epoch: epoch}
}

func (t FillToken) CoalescingKey(key string) string {
	if t.epoch == nil {
		return key
	}
	return fmt.Sprintf("%s:epoch=%d", key, t.epoch.id)
}

func currentEntry(entry *CacheEntry) bool {
	return entry != nil && (entry.epoch == nil || !entry.epoch.invalidated.Load())
}

// Caller holds epochMu exclusively; no new fill can capture an old epoch.
func (m *Manager) invalidateEpoch(kind CacheType, scope string) {
	if epoch := m.epochs[kind][scope]; epoch != nil {
		epoch.invalidated.Store(true)
		delete(m.epochs[kind], scope)
	}
}

type fillLease struct {
	refs    atomic.Int64
	release func()
}
type leaseKey struct{}

// WithFillLease ties the request's resource release to all shared loaders
// started before it finishes, including nested count loads. The request
// itself need not block if it is canceled before the result is available.
func WithFillLease(ctx context.Context, release func()) (context.Context, func()) {
	lease := &fillLease{release: release}
	lease.refs.Store(1)
	return context.WithValue(ctx, leaseKey{}, lease), lease.done
}
func (l *fillLease) done() {
	if l.refs.Add(-1) == 0 {
		l.release()
	}
}

func (m *Manager) sharedLoad(ctx context.Context, key string, load func() (any, error)) (singleflight.Result, error) {
	m.fillMu.Lock()
	if m.draining {
		m.fillMu.Unlock()
		return singleflight.Result{}, context.Canceled
	}
	m.fills.Add(1)
	m.fillMu.Unlock()
	lease, _ := ctx.Value(leaseKey{}).(*fillLease)
	if lease != nil {
		lease.refs.Add(1)
	}
	ch := m.loadGroup.DoChan(key, load)
	select {
	case result := <-ch:
		defer m.fills.Done()
		if lease != nil {
			lease.done()
		}
		return result, nil
	case <-ctx.Done():
		go func() {
			defer m.fills.Done()
			<-ch
			if lease != nil {
				lease.done()
			}
		}()
		return singleflight.Result{}, ctx.Err()
	}
}

// Drain prevents new detached work and waits for existing fills, including
// canceled requests, before the server closes their dependencies.
func (m *Manager) Drain(ctx context.Context) error {
	m.fillMu.Lock()
	m.draining = true
	m.fillMu.Unlock()
	done := make(chan struct{})
	go func() { m.fills.Wait(); close(done) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}
