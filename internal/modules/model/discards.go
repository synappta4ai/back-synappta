package model

import (
	"database/sql"
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"synapta/internal/utils"
)

// Worker model discards.
//
// Un admin descarta un modelo del worker para que deje de listarse: no
// aparece en /worker/models (panel /admin/gpu) ni en los listados públicos
// (/models, /models/:modality, /models/prefs). Los pesos en disco no se
// tocan — descartar es sólo de listado. La lista vive en el schema de
// sistema (decisión de plataforma sobre el catálogo del worker compartido):
// el superadmin o el admin del tenant la maneja igual desde /admin/gpu, y
// volver a activar el modelo lo muestra de nuevo tal como estaba.

// WorkerDiscardsAccess es la fuente de descartes. El store SQL y los tests
// la implementan, así los handlers se prueban sin base de datos.
type WorkerDiscardsAccess interface {
	All() ([]string, error)
	Add(name string) error
	Remove(name string) error
}

// WorkerDiscardsStore persiste los descartes en el schema de sistema.
type WorkerDiscardsStore struct {
	db *sql.DB
}

// NewWorkerDiscardsStore builds the discard store over the system DB.
func NewWorkerDiscardsStore(db *sql.DB) *WorkerDiscardsStore {
	return &WorkerDiscardsStore{db: db}
}

// All returns every discarded model name, sorted.
func (s *WorkerDiscardsStore) All() ([]string, error) {
	rows, err := s.db.Query(`SELECT model_name FROM model_worker_discards ORDER BY model_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// Add marks a model as discarded (idempotent).
func (s *WorkerDiscardsStore) Add(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	_, err := s.db.Exec(`
		INSERT INTO model_worker_discards (model_name, updated_at)
		VALUES ($1, NOW())
		ON CONFLICT (model_name) DO UPDATE SET updated_at = NOW()`, name)
	return err
}

// Remove brings a model back to the listings (idempotent).
func (s *WorkerDiscardsStore) Remove(name string) error {
	_, err := s.db.Exec(`DELETE FROM model_worker_discards WHERE model_name = $1`, strings.TrimSpace(name))
	return err
}

// WorkerDiscardedView is GET /worker/discarded: the discarded names plus the
// live catalog entries for those the worker still reports (display name,
// size, repo). Names missing from the live catalog come back as bare entries
// so the panel can still restore them.
type WorkerDiscardedView struct {
	Names  []string `json:"names"`
	Models []Model  `json:"models"`
}

// workerDiscards returns the discarded names as a lowercase set. Fails open:
// a store outage serves the unfiltered catalog with a loud log.
func (m *Module) workerDiscards() map[string]bool {
	if m.discards == nil {
		return nil
	}
	names, err := m.discards.All()
	if err != nil {
		log.Printf("[model] worker discards unavailable, serving unfiltered: %v", err)
		return nil
	}
	if len(names) == 0 {
		return nil
	}
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[strings.ToLower(strings.TrimSpace(name))] = true
	}
	return set
}

// dropDiscarded removes discarded models from a listing.
func dropDiscarded(models []Model, set map[string]bool) []Model {
	if len(set) == 0 {
		return models
	}
	out := make([]Model, 0, len(models))
	for _, model := range models {
		if set[strings.ToLower(strings.TrimSpace(model.Name))] {
			continue
		}
		out = append(out, model)
	}
	return out
}

// filterDiscarded splits a listing for the management view: with only=false
// it keeps the visible models, with only=true it keeps the discarded ones.
func filterDiscarded(models []Model, set map[string]bool, only bool) []Model {
	out := make([]Model, 0, len(models))
	for _, model := range models {
		discarded := set[strings.ToLower(strings.TrimSpace(model.Name))]
		if discarded == only {
			out = append(out, model)
		}
	}
	return out
}

// WorkerDiscardedModels handles GET /api/v1/worker/discarded (admin).
func (m *Module) WorkerDiscardedModels(c *gin.Context) {
	if m.discards == nil {
		utils.Error(c, http.StatusNotImplemented, "worker discards not configured")
		return
	}
	names, err := m.discards.All()
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	if names == nil {
		names = []string{}
	}
	sort.Strings(names)
	live, lerr := ListLive(c.Request.Context(), workerAddr())
	if lerr != nil {
		log.Printf("[model] discarded models: worker unreachable: %v", lerr)
	}
	byKey := make(map[string]Model, len(live))
	for _, model := range live {
		byKey[strings.ToLower(strings.TrimSpace(model.Name))] = model
	}
	models := make([]Model, 0, len(names))
	for _, name := range names {
		if model, ok := byKey[strings.ToLower(strings.TrimSpace(name))]; ok {
			models = append(models, model)
			continue
		}
		models = append(models, Model{Name: name, Type: TypeDownloaded})
	}
	utils.Success(c, WorkerDiscardedView{Names: names, Models: models})
}

// DiscardWorkerModel handles PUT /api/v1/worker/discarded/:key (admin): the
// model stops appearing in the GPU panel and in every catalog listing.
func (m *Module) DiscardWorkerModel(c *gin.Context) {
	m.setDiscard(c, true)
}

// RestoreWorkerModel handles DELETE /api/v1/worker/discarded/:key (admin):
// the model comes back to the listings.
func (m *Module) RestoreWorkerModel(c *gin.Context) {
	m.setDiscard(c, false)
}

func (m *Module) setDiscard(c *gin.Context, discard bool) {
	if m.discards == nil {
		utils.Error(c, http.StatusNotImplemented, "worker discards not configured")
		return
	}
	name := strings.TrimSpace(c.Param("key"))
	if name == "" {
		utils.BadRequest(c, "missing model name")
		return
	}
	var err error
	if discard {
		err = m.discards.Add(name)
	} else {
		err = m.discards.Remove(name)
	}
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, gin.H{"model_name": name, "discarded": discard})
}
