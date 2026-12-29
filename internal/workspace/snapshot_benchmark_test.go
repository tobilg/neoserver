package workspace

import (
	"fmt"
	"testing"

	"github.com/tobilg/neoserver/internal/store"
)

func BenchmarkAcquire(b *testing.B) {
	for _, n := range []int{1, 100, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			r := NewRegistry(nil, nil)
			s := &Service{ID: "svc", Enabled: true, Layers: make(map[string]*Layer)}
			for i := 0; i < n; i++ {
				id := fmt.Sprint(i)
				s.Layers[id] = &Layer{ID: id, PublicID: id, Enabled: true, CRSDefault: 4326}
			}
			r.workspaces["demo"] = &Workspace{ID: "id", Name: "demo", Settings: &store.WorkspaceSettings{}, Services: map[string]*Service{"svc": s}}
			b.ReportAllocs()
			for b.Loop() {
				_, release, _ := r.Acquire("demo")
				release()
			}
		})
	}
}
