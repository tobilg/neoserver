package mgmt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/identity"
	"github.com/tobilg/neoserver/internal/projection"
	"github.com/tobilg/neoserver/internal/store"
	"github.com/tobilg/neoserver/internal/workspace"
)

// A missing member leaves an update untouched. An explicit JSON null
// switches back to inheritance. An empty string is invalid.
type targetPatch struct{ value *string }

func (p *targetPatch) UnmarshalJSON(data []byte) error {
	var s *string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if s == nil {
		s = new(string)
	} else if strings.TrimSpace(*s) == "" {
		return errors.New("target_crs must be a projection or null")
	}
	p.value = s
	return nil
}

type createTarget string

func (c *createTarget) UnmarshalJSON(data []byte) error {
	var patch targetPatch
	if err := patch.UnmarshalJSON(data); err != nil {
		return err
	}
	*c = createTarget(*patch.value)
	return nil
}

func projectionError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, store.ErrProjectionConflict):
		writeError(w, 409, "Conflict", "The catalog changed. Reload the current settings and review your changes again.")
	case errors.Is(err, workspace.ErrInvalidProjection):
		writeError(w, 422, "Invalid projection", err.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		writeError(w, 503, "Unavailable", "Projection validation was interrupted. Retry with fewer projections.")
	case errors.Is(err, workspace.ErrWorkspaceNotFound):
		writeError(w, 404, "Not found", "Workspace not found.")
	default:
		return false
	}
	return true
}

func pageParam(r *http.Request, key string, def int) int {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return -1
	}
	return n
}

func (h *handler) searchProjections(w http.ResponseWriter, r *http.Request) {
	items, err := crs.Search(r.URL.Query().Get("q"), pageParam(r, "offset", 0), pageParam(r, "limit", 20))
	if err != nil {
		writeError(w, 422, "Invalid search", "Check the search text, offset and limit.")
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (h *handler) getProjections(w http.ResponseWriter, r *http.Request) {
	result, err := h.registry.Projections(workspace.MustFromContext(r.Context()).ID)
	writeReview(w, r, result, err)
}

func reviewPage(w http.ResponseWriter, r *http.Request) (offset, limit int, ok bool) {
	offset, limit = pageParam(r, "offset", 0), min(1000, pageParam(r, "limit", 200))
	if offset < 0 || limit < 1 {
		writeError(w, 400, "Invalid page", "Specify a nonnegative offset and a positive limit.")
		return 0, 0, false
	}
	return offset, limit, true
}

func writeReview(w http.ResponseWriter, r *http.Request, result workspace.ProjectionReview, err error) {
	if err != nil {
		if !projectionError(w, err) {
			writeError(w, 500, "Error", "Could not access projection settings.")
		}
		return
	}
	total := len(result.Resources)
	offset, limit, ok := reviewPage(w, r)
	if !ok {
		return
	}
	offset = min(total, offset)
	result.Resources = result.Resources[offset:min(total, offset+limit)]
	writeJSON(w, 200, struct {
		workspace.ProjectionReview
		Total int `json:"total"`
	}{result, total})
}

func (h *handler) changeProjections(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := reviewPage(w, r); !ok {
		return
	}
	var in projection.Settings
	if readJSON(r, &in) != nil {
		writeError(w, 400, "Bad request", "Expected projection settings.")
		return
	}
	id := workspace.MustFromContext(r.Context()).ID
	if r.Method == http.MethodPost {
		current, err := h.registry.Projections(id)
		if err != nil {
			writeReview(w, r, current, err)
			return
		}
		if in.Revision != current.Revision {
			projectionError(w, store.ErrProjectionConflict)
			return
		}
		if len(current.Resources) > 100 || r.Header.Get("Prefer") == "respond-async" {
			h.startValidation(w, r, id, in, len(current.Resources))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	result, err := h.registry.EvaluateProjections(ctx, id, in, r.Method == http.MethodPut)
	writeReview(w, r, result, err)
}

type validationQueue struct {
	mu    sync.Mutex
	tasks map[string]*validationTask
}

type validationTask struct {
	total              int
	completed          atomic.Int64
	workspace, subject string
	cancel             context.CancelFunc
	done               chan struct{}
	result             workspace.ProjectionReview
	err                error
}

func validationSubject(r *http.Request) string {
	if p, ok := identity.FromContext(r.Context()); ok && p != nil {
		return string(p.AuthMethod) + "\x00" + p.Subject + "\x00" + p.APIKeyID + "\x00" + p.SessionID
	}
	return ""
}

func (h *handler) startValidation(w http.ResponseWriter, r *http.Request, id string, in projection.Settings, total int) {
	q := &h.validations
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.tasks == nil {
		q.tasks = make(map[string]*validationTask)
	}
	running := 0
	for _, task := range q.tasks {
		select {
		case <-task.done:
		default:
			running++
		}
	}
	if running >= 4 || len(q.tasks) >= 32 {
		w.Header().Set("Retry-After", "5")
		writeError(w, 503, "Busy", "Please retry after a projection validation finishes.")
		return
	}
	token := uuid.NewString()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	task := &validationTask{total: total, workspace: id, subject: validationSubject(r), cancel: cancel, done: make(chan struct{})}
	q.tasks[token] = task
	go func() {
		defer cancel()
		task.result, task.err = h.registry.EvaluateProjections(ctx, id, in, false, func() { task.completed.Add(1) })
		close(task.done)
		time.AfterFunc(5*time.Minute, func() { q.mu.Lock(); delete(q.tasks, token); q.mu.Unlock() })
	}()
	writeJSON(w, 202, map[string]any{"id": token, "status": "running", "completed": task.completed.Load(), "total": task.total})
}

func (h *handler) validationStatus(w http.ResponseWriter, r *http.Request) {
	id := workspace.MustFromContext(r.Context()).ID
	token := chi.URLParam(r, "validation")
	q := &h.validations
	q.mu.Lock()
	task := q.tasks[token]
	if task == nil || task.workspace != id || task.subject != validationSubject(r) {
		q.mu.Unlock()
		writeError(w, 404, "Not found", "Validation not found or expired.")
		return
	}
	if r.Method == http.MethodDelete {
		delete(q.tasks, token)
		task.cancel()
		q.mu.Unlock()
		w.WriteHeader(204)
		return
	}
	q.mu.Unlock()
	select {
	case <-task.done:
		if task.err == nil {
			ws, release, ok := h.registry.AcquireByID(id)
			defer release()
			if !ok || ws.CapabilitiesRevision() != task.result.Revision {
				projectionError(w, store.ErrProjectionConflict)
				return
			}
		}
		writeReview(w, r, task.result, task.err)
	default:
		writeJSON(w, 202, map[string]any{"id": token, "status": "running", "completed": task.completed.Load(), "total": task.total})
	}
}

func (h *handler) resourcePlan(workspaceID, serviceID, publicID, id string) *projection.Plan {
	if h.registry == nil {
		return nil
	}
	return h.registry.ResourcePlan(workspaceID, serviceID, publicID, id)
}
