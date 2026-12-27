package workerbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"synapta/internal/tenancy"
	"synapta/internal/utils"
)

// ctxKey para el worker autenticado en el request context.
type ctxKey int

const workerKey ctxKey = iota

// BridgeStore es lo que el handler necesita del store (interfaz de consumo:
// el handler no depende del SQL, y los tests usan un fake en memoria).
type BridgeStore interface {
	ListWorkers(ctx context.Context, tenantID int64) ([]Worker, error)
	CreatePairingCode(ctx context.Context, tenantID, createdBy int64) (string, time.Time, error)
	DeleteWorker(ctx context.Context, tenantID int64, workerID string) error
	UpdateWorkerSettings(ctx context.Context, tenantID int64, workerID string,
		name, label *string, paused *bool) error
	RequestDownload(ctx context.Context, tenantID int64, workerID, key string) error
	PendingDownloads(ctx context.Context, workerID string) ([]string, error)
	AckDownloads(ctx context.Context, workerID string, keys []string) error
	RequestDeletion(ctx context.Context, tenantID int64, workerID, key string) error
	PendingDeletions(ctx context.Context, workerID string) ([]string, error)
	AckDeletions(ctx context.Context, workerID string, keys []string) error
	RequestDownloadCancel(ctx context.Context, tenantID int64, workerID, key string) error
	PendingDownloadCancels(ctx context.Context, workerID string) ([]string, error)
	AckDownloadCancels(ctx context.Context, workerID string, keys []string) error
	RequestUpdate(ctx context.Context, tenantID int64, workerID, url, sha256 string) error
	PendingUpdate(ctx context.Context, workerID string) (*UpdateRequest, error)
	AckUpdate(ctx context.Context, workerID, id string) error
	StartUpdate(ctx context.Context, workerID, id string) error
	FailUpdate(ctx context.Context, workerID, id, reason string) error
	ExpireUpdates(ctx context.Context, tenantID int64, timeout time.Duration) (int64, error)
	WorkerVersion(ctx context.Context, tenantID int64, workerID string) (string, error)
	ConsumePairingCode(ctx context.Context, code string) (int64, error)
	RegisterWorker(ctx context.Context, tenantID int64, name, gpu, goos, version string,
		vramTotal, vramFree int, diskFree int64, models json.RawMessage) (*Worker, string, error)
	WorkerByToken(ctx context.Context, token string) (*Worker, error)
	Heartbeat(ctx context.Context, workerID string,
		gpu, version string, vramTotal, vramFree, jobsActive int, diskFree int64, models json.RawMessage) ([]string, error)
	Claim(ctx context.Context, workerID string, tenantID int64) (*Job, error)
	ReportProgress(ctx context.Context, workerID, taskID, status string,
		progress float64, streamStatus, errMsg string,
		currentStep, totalSteps int) error
	AttachArtifact(ctx context.Context, workerID, taskID, artifactName, artifactURL string) error
}

// Module expone el bridge de workers: emparejamiento (admin) y el canal
// saliente del worker (register/heartbeat/claim/report/artifacts).
type Module struct{ store BridgeStore }

// NewModule construye el module sobre el store del schema de sistema.
func NewModule(store BridgeStore) *Module { return &Module{store: store} }

func (m *Module) Name() string { return "workerbridge" }

// Register monta los dos grupos:
//   - /api/v1/gpu: admin del tenant (JWT + tenant + adminMw) — listar GPUs,
//     generar código de emparejamiento, revocar.
//   - /api/v1/internal/workers: el worker saliente, autenticado por su
//     propio token (X-Worker-Token), sin JWT ni tenant middleware: el
//     tenant se resuelve desde el token.
func (m *Module) Register(rg *gin.RouterGroup, authMw, tenantMw, adminMw gin.HandlerFunc) {
	admin := rg.Group("/gpu")
	admin.Use(authMw, tenantMw, adminMw)
	{
		admin.GET("/workers", m.AdminListWorkers)
		admin.POST("/pairing-code", m.AdminPairingCode)
		// Nombre/etiqueta editables y pausa (drenaje) sin desemparejar: antes,
		// sacar una máquina de servicio obligaba a revocarla y repetir el
		// emparejamiento en esa máquina.
		admin.PATCH("/workers/:id", m.AdminUpdateWorker)
		admin.DELETE("/workers/:id", m.AdminRevokeWorker)
		admin.POST("/workers/:id/models/:key/download", m.AdminRequestDownload)
		// Parar una descarga en curso (o todavía en cola) en esa GPU: sin esto,
		// elegir el modelo equivocado obligaba a esperar la descarga entera.
		admin.DELETE("/workers/:id/models/:key/download", m.AdminCancelDownload)
		// Borrar los pesos de una GPU emparejada: sin esto el disco de esa
		// máquina nunca se liberaba desde el panel.
		admin.DELETE("/workers/:id/models/:key", m.AdminRequestDeletion)
		// Actualizar el worker de esa máquina: el agente baja el payload, se
		// reinicia y vuelve solo, sin que el usuario abra su instalador.
		admin.POST("/workers/:id/update", m.AdminRequestUpdate)
	}

	w := rg.Group("/internal/workers")
	{
		// register canjea el código de emparejamiento: no lleva token aún.
		w.POST("/register", m.WorkerRegister)
		authed := w.Group("", m.WorkerAuth())
		{
			authed.POST("/heartbeat", m.WorkerHeartbeat)
			authed.POST("/claim", m.WorkerClaim)
			authed.POST("/report", m.WorkerReport)
			authed.POST("/artifacts", m.WorkerArtifact)
		}
	}
}

// ─── Admin (tenant) ────────────────────────────────────────────

// AdminListWorkers handles GET /api/v1/gpu/workers — las GPUs del tenant.
func (m *Module) AdminListWorkers(c *gin.Context) {
	t, ok := tenancy.RequireTenant(c)
	if !ok {
		return
	}
	// Watchdog del reinicio: una actualización que el agente marcó como
	// iniciada y cuyo worker no volvió no puede quedar «Actualizando…» para
	// siempre. Se evalúa al listar porque una máquina caída no late.
	if n, eerr := m.store.ExpireUpdates(c.Request.Context(), t.ID, updateRestartTimeout); eerr != nil {
		log.Printf("[workerbridge] expirar actualizaciones de tenant %d: %v", t.ID, eerr)
	} else if n > 0 {
		log.Printf("[workerbridge] %d actualización(es) sin volver del reinicio", n)
	}
	workers, err := m.store.ListWorkers(c.Request.Context(), t.ID)
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, workers)
}

// pairingCodeResponse es lo que ve el admin en la app.
type pairingCodeResponse struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AdminPairingCode handles POST /api/v1/gpu/pairing-code — emite un código
// de 6 dígitos con TTL corto. El admin lo ve en pantalla y lo pega en la
// app de la máquina con la GPU.
func (m *Module) AdminPairingCode(c *gin.Context) {
	t, ok := tenancy.RequireTenant(c)
	if !ok {
		return
	}
	code, expires, err := m.store.CreatePairingCode(c.Request.Context(), t.ID, utils.UserIDFromContext(c))
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Created(c, pairingCodeResponse{Code: code, ExpiresAt: expires})
}

// AdminRevokeWorker handles DELETE /api/v1/gpu/workers/:id — revoca el token
// de una GPU (la máquina queda fuera hasta volver a emparejar).
func (m *Module) AdminRevokeWorker(c *gin.Context) {
	t, ok := tenancy.RequireTenant(c)
	if !ok {
		return
	}
	id := c.Param("id")
	if !uuidHasFormat(id) {
		utils.BadRequest(c, "invalid worker id")
		return
	}
	if err := m.store.DeleteWorker(c.Request.Context(), t.ID, id); err != nil {
		if errors.Is(err, ErrWorkerAuth) {
			utils.NotFound(c, "worker not found")
			return
		}
		utils.InternalError(c, err.Error())
		return
	}
	utils.Message(c, "worker revoked")
}

// ─── Worker (token propio) ─────────────────────────────────────

// WorkerAuth resuelve el worker desde el header X-Worker-Token. El tenant
// del request queda implícito en el worker: nunca se confía en headers del
// caller para el scope.
func (m *Module) WorkerAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		token := c.GetHeader("X-Worker-Token")
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized,
				gin.H{"success": false, "message": "missing X-Worker-Token"})
			return
		}
		w, err := m.store.WorkerByToken(c.Request.Context(), token)
		if err != nil {
			if errors.Is(err, ErrWorkerAuth) {
				c.AbortWithStatusJSON(http.StatusUnauthorized,
					gin.H{"success": false, "message": "invalid worker token"})
				return
			}
			utils.InternalError(c, err.Error())
			return
		}
		ctx := context.WithValue(c.Request.Context(), workerKey, w)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// workerFrom recupera el worker autenticado (garantizado por WorkerAuth).
func workerFrom(c *gin.Context) *Worker {
	w, _ := c.Request.Context().Value(workerKey).(*Worker)
	return w
}

// registerRequest es lo que la app de la máquina manda al emparejar.
type registerRequest struct {
	Code        string `json:"code" binding:"required"`
	Name        string `json:"name"`
	GPUName     string `json:"gpu_name"`
	OS          string `json:"os"`
	Version     string `json:"version"`
	VRAMTotalMB int    `json:"vram_total_mb"`
	VRAMFreeMB  int    `json:"vram_free_mb"`
	DiskFreeMB  int64  `json:"disk_free_mb"`
	// RawMessage (y no []byte): el worker manda un array de objetos y
	// []byte interpretaría JSON como base64 → 400 al emparejar.
	Models json.RawMessage `json:"models"`
}

// registerResponse devuelve el token de larga duración (una sola vez).
type registerResponse struct {
	WorkerID string `json:"worker_id"`
	Token    string `json:"token"`
	Tenant   string `json:"tenant_name"`
}

// WorkerRegister handles POST /api/v1/internal/workers/register — canjea el
// código de emparejamiento por un token. Un solo ganador por código (consumo
// atómico en el store).
func (m *Module) WorkerRegister(c *gin.Context) {
	var req registerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	tenantID, err := m.store.ConsumePairingCode(c.Request.Context(), req.Code)
	if err != nil {
		switch {
		case errors.Is(err, ErrCodeNotFound), errors.Is(err, ErrCodeExpired), errors.Is(err, ErrCodeUsed):
			utils.Unauthorized(c, err.Error())
		default:
			utils.InternalError(c, err.Error())
		}
		return
	}
	name := req.Name
	if name == "" {
		name = req.GPUName
	}
	if name == "" {
		name = "GPU " + req.OS
	}
	w, token, err := m.store.RegisterWorker(c.Request.Context(), tenantID,
		name, req.GPUName, req.OS, req.Version,
		req.VRAMTotalMB, req.VRAMFreeMB, req.DiskFreeMB, req.Models)
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	log.Printf("[workerbridge] worker %s paired for tenant %d (%s, %s)",
		shortID(w.ID), tenantID, w.GPUName, w.OS)
	utils.Created(c, registerResponse{WorkerID: w.ID, Token: token})
}

// heartbeatRequest mantiene vivo el estado del worker.
type heartbeatRequest struct {
	GPUName string `json:"gpu_name"`
	Version string `json:"version"`
	// VRAMTotalMB es la VRAM de la placa. Antes sólo se mandaba al emparejar y
	// el panel quedaba en «Memoria —» / «En tu GPU —» cuando ese registro no la
	// traía (o la GPU se emparejó con una versión vieja del agente).
	VRAMTotalMB int             `json:"vram_total_mb"`
	VRAMFreeMB  int             `json:"vram_free_mb"`
	DiskFreeMB  int64           `json:"disk_free_mb"`
	JobsActive  int             `json:"jobs_active"`
	Models      json.RawMessage `json:"models"`
	// Descargas que el agente ya tomó: el back las saca de la cola.
	CompletedDownloads []string `json:"completed_downloads"`
	// Borrados que el agente ya ejecutó (liberó el disco).
	CompletedDeletions []string `json:"completed_deletions"`
	// Cancelaciones de descarga que el agente ya aplicó (abortó o no había nada).
	CompletedDownloadCancels []string `json:"completed_download_cancels"`
	// Id de la actualización que el agente aplicó: viaja recién desde el
	// proceso nuevo, así el panel no da por actualizado algo que no arrancó.
	CompletedUpdate string `json:"completed_update"`
	// Id de la actualización que este proceso empezó a aplicar (se manda justo
	// antes de reiniciarse). Desde acá el back espera al worker nuevo sin
	// confundir la espera con un fallo.
	StartedUpdate string `json:"started_update"`
	// Fallo explícito de la actualización: lo escribe el updater y el agente lo
	// manda en el primer heartbeat que puede, con el motivo real.
	FailedUpdate *failedUpdate `json:"failed_update"`
}

// failedUpdate es el fallo de una actualización reportado por el propio worker.
type failedUpdate struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// WorkerHeartbeat handles POST /api/v1/internal/workers/heartbeat — refresh
// + cancelaciones pendientes (viajan en la respuesta para que el agente
// local aborte su generación en curso) + descargas pedidas desde el panel.
func (m *Module) WorkerHeartbeat(c *gin.Context) {
	w := workerFrom(c)
	var req heartbeatRequest
	_ = c.ShouldBindJSON(&req) // body opcional
	cancelIDs, err := m.store.Heartbeat(c.Request.Context(), w.ID,
		req.GPUName, req.Version, req.VRAMTotalMB, req.VRAMFreeMB, req.JobsActive,
		req.DiskFreeMB, req.Models)
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	if cancelIDs == nil {
		cancelIDs = []string{}
	}
	if len(req.CompletedDownloads) > 0 {
		if aerr := m.store.AckDownloads(c.Request.Context(), w.ID, req.CompletedDownloads); aerr != nil {
			log.Printf("[workerbridge] ack downloads %s: %v", shortID(w.ID), aerr)
		}
	}
	if len(req.CompletedDeletions) > 0 {
		if aerr := m.store.AckDeletions(c.Request.Context(), w.ID, req.CompletedDeletions); aerr != nil {
			log.Printf("[workerbridge] ack deletions %s: %v", shortID(w.ID), aerr)
		}
	}
	if len(req.CompletedDownloadCancels) > 0 {
		if aerr := m.store.AckDownloadCancels(c.Request.Context(), w.ID, req.CompletedDownloadCancels); aerr != nil {
			log.Printf("[workerbridge] ack download cancels %s: %v", shortID(w.ID), aerr)
		}
	}
	if id := strings.TrimSpace(req.CompletedUpdate); id != "" {
		if aerr := m.store.AckUpdate(c.Request.Context(), w.ID, id); aerr != nil {
			log.Printf("[workerbridge] ack update %s: %v", shortID(w.ID), aerr)
		}
	}
	if id := strings.TrimSpace(req.StartedUpdate); id != "" {
		if serr := m.store.StartUpdate(c.Request.Context(), w.ID, id); serr != nil {
			log.Printf("[workerbridge] start update %s: %v", shortID(w.ID), serr)
		}
	}
	if req.FailedUpdate != nil && strings.TrimSpace(req.FailedUpdate.ID) != "" {
		if ferr := m.store.FailUpdate(c.Request.Context(), w.ID,
			req.FailedUpdate.ID, req.FailedUpdate.Error); ferr != nil {
			log.Printf("[workerbridge] fail update %s: %v", shortID(w.ID), ferr)
		}
	}
	pending, perr := m.store.PendingDownloads(c.Request.Context(), w.ID)
	if perr != nil {
		log.Printf("[workerbridge] pending downloads %s: %v", shortID(w.ID), perr)
		pending = []string{}
	}
	pendingDeletes, derr := m.store.PendingDeletions(c.Request.Context(), w.ID)
	if derr != nil {
		log.Printf("[workerbridge] pending deletions %s: %v", shortID(w.ID), derr)
		pendingDeletes = []string{}
	}
	pendingCancels, cerr := m.store.PendingDownloadCancels(c.Request.Context(), w.ID)
	if cerr != nil {
		log.Printf("[workerbridge] pending download cancels %s: %v", shortID(w.ID), cerr)
		pendingCancels = []string{}
	}
	pendingUpdate, uerr := m.store.PendingUpdate(c.Request.Context(), w.ID)
	if uerr != nil {
		log.Printf("[workerbridge] pending update %s: %v", shortID(w.ID), uerr)
	}
	utils.Success(c, gin.H{
		"cancel_task_ids":            cancelIDs,
		"requested_models":           pending,
		"requested_deletions":        pendingDeletes,
		"requested_download_cancels": pendingCancels,
		"requested_update":           pendingUpdate,
	})
}

// adminWorkerPatch es el PATCH parcial de una GPU: los campos ausentes no se
// tocan (el panel manda sólo lo que cambió).
type adminWorkerPatch struct {
	Name   *string `json:"name"`
	Label  *string `json:"label"`
	Paused *bool   `json:"paused"`
}

// AdminUpdateWorker handles PATCH /api/v1/gpu/workers/:id — nombre y etiqueta
// editables, y pausa/drenaje: la GPU termina el job en curso y no reclama
// nuevos hasta reanudarla, sin perder el emparejamiento.
func (m *Module) AdminUpdateWorker(c *gin.Context) {
	t, ok := tenancy.RequireTenant(c)
	if !ok {
		return
	}
	id := c.Param("id")
	if !uuidHasFormat(id) {
		utils.BadRequest(c, "invalid worker id")
		return
	}
	var req adminWorkerPatch
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "invalid body")
		return
	}
	if req.Name == nil && req.Label == nil && req.Paused == nil {
		utils.BadRequest(c, "nothing to update")
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			utils.BadRequest(c, "worker name is required")
			return
		}
		if len([]rune(name)) > 127 {
			utils.BadRequest(c, "worker name is too long")
			return
		}
		req.Name = &name
	}
	if req.Label != nil {
		label := strings.TrimSpace(*req.Label)
		if len([]rune(label)) > 63 {
			utils.BadRequest(c, "worker label is too long")
			return
		}
		req.Label = &label
	}
	if err := m.store.UpdateWorkerSettings(c.Request.Context(), t.ID, id,
		req.Name, req.Label, req.Paused); err != nil {
		if errors.Is(err, ErrWorkerAuth) {
			utils.NotFound(c, "worker not found")
			return
		}
		utils.InternalError(c, err.Error())
		return
	}
	if req.Paused != nil {
		log.Printf("[workerbridge] worker %s paused=%v", shortID(id), *req.Paused)
	}
	utils.Success(c, gin.H{"worker_id": id})
}

// AdminRequestDownload handles POST /api/v1/gpu/workers/:id/models/:key/download —
// el admin encola la descarga de un modelo en esa GPU; el agente la recoge
// en el próximo heartbeat y reporta el progreso en su snapshot.
func (m *Module) AdminRequestDownload(c *gin.Context) {
	t, ok := tenancy.RequireTenant(c)
	if !ok {
		return
	}
	id := c.Param("id")
	if !uuidHasFormat(id) {
		utils.BadRequest(c, "invalid worker id")
		return
	}
	key := strings.TrimSpace(c.Param("key"))
	if key == "" || len(key) > 128 {
		utils.BadRequest(c, "invalid model key")
		return
	}
	if err := m.store.RequestDownload(c.Request.Context(), t.ID, id, key); err != nil {
		if errors.Is(err, ErrWorkerAuth) {
			utils.NotFound(c, "worker not found")
			return
		}
		utils.InternalError(c, err.Error())
		return
	}
	utils.Created(c, gin.H{"worker_id": id, "model_key": key})
}

// AdminRequestDeletion handles DELETE /api/v1/gpu/workers/:id/models/:key —
// el admin pide liberar el disco de esa GPU borrando los pesos del modelo. El
// agente lo ejecuta en el próximo heartbeat y lo confirma con
// completed_deletions; el snapshot siguiente ya lo muestra sin pesos.
func (m *Module) AdminRequestDeletion(c *gin.Context) {
	t, ok := tenancy.RequireTenant(c)
	if !ok {
		return
	}
	id := c.Param("id")
	if !uuidHasFormat(id) {
		utils.BadRequest(c, "invalid worker id")
		return
	}
	key := strings.TrimSpace(c.Param("key"))
	if key == "" || len(key) > 128 {
		utils.BadRequest(c, "invalid model key")
		return
	}
	if err := m.store.RequestDeletion(c.Request.Context(), t.ID, id, key); err != nil {
		if errors.Is(err, ErrWorkerAuth) {
			utils.NotFound(c, "worker not found")
			return
		}
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, gin.H{"worker_id": id, "model_key": key, "status": "queued"})
}

// AdminCancelDownload handles DELETE /api/v1/gpu/workers/:id/models/:key/download —
// el admin pide parar la descarga de un modelo en esa GPU. Si el pedido todavía
// estaba en la cola de descargas se saca (nunca arranca) y, si ya estaba
// bajando, el agente aborta la transferencia en el próximo heartbeat y la
// confirma con completed_download_cancels.
func (m *Module) AdminCancelDownload(c *gin.Context) {
	t, ok := tenancy.RequireTenant(c)
	if !ok {
		return
	}
	id := c.Param("id")
	if !uuidHasFormat(id) {
		utils.BadRequest(c, "invalid worker id")
		return
	}
	key := strings.TrimSpace(c.Param("key"))
	if key == "" || len(key) > 128 {
		utils.BadRequest(c, "invalid model key")
		return
	}
	if err := m.store.RequestDownloadCancel(c.Request.Context(), t.ID, id, key); err != nil {
		if errors.Is(err, ErrWorkerAuth) {
			utils.NotFound(c, "worker not found")
			return
		}
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, gin.H{"worker_id": id, "model_key": key, "status": "queued"})
}

// AdminRequestUpdate handles POST /api/v1/gpu/workers/:id/update — el admin
// encola la actualización del worker de esa GPU. El body puede traer `url`
// (el payload .zip que sirve el front); sin URL el agente usa el publicado por
// defecto. El agente baja el payload, se reinicia y confirma con
// completed_update en su primer heartbeat desde la versión nueva.
func (m *Module) AdminRequestUpdate(c *gin.Context) {
	t, ok := tenancy.RequireTenant(c)
	if !ok {
		return
	}
	id := c.Param("id")
	if !uuidHasFormat(id) {
		utils.BadRequest(c, "invalid worker id")
		return
	}
	var req struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	}
	_ = c.ShouldBindJSON(&req) // body opcional: sin URL se usa la publicada
	payloadURL := strings.TrimSpace(req.URL)
	if len(payloadURL) > 2048 {
		utils.BadRequest(c, "invalid payload url")
		return
	}
	if payloadURL != "" {
		parsed, err := url.Parse(payloadURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			utils.BadRequest(c, "invalid payload url")
			return
		}
	}
	// El hash viaja con la URL: el agente verifica lo que bajó antes de detener
	// el worker, así un .zip truncado o cambiado no deja la máquina sin código.
	// Sin URL no hay hash (el agente usa su payload publicado, que no conocemos).
	payloadSHA := strings.ToLower(strings.TrimSpace(req.SHA256))
	if payloadSHA != "" && !isSHA256Hex(payloadSHA) {
		utils.BadRequest(c, "invalid payload sha256")
		return
	}
	if payloadSHA != "" && payloadURL == "" {
		utils.BadRequest(c, "sha256 requires a payload url")
		return
	}
	// Un worker anterior a minUpdateReportVersion ignora el pedido: encolarlo
	// dejaba el panel en «Actualizando…» sin forma de saber que no pasó nada.
	// Se le pide una pasada manual del instalador, que es la única salida real.
	version, verr := m.store.WorkerVersion(c.Request.Context(), t.ID, id)
	if verr != nil {
		if errors.Is(verr, ErrWorkerAuth) {
			utils.NotFound(c, "worker not found")
			return
		}
		utils.InternalError(c, verr.Error())
		return
	}
	if !versionAtLeast(version, minUpdateReportVersion) {
		reported := version
		if reported == "" {
			reported = "sin versión reportada"
		}
		utils.Conflict(c, "el worker de esa GPU ("+reported+") no reporta el resultado de una "+
			"actualización remota: ejecutá el instalador una vez en esa máquina y desde ahí se "+
			"actualiza sola")
		return
	}
	if err := m.store.RequestUpdate(c.Request.Context(), t.ID, id, payloadURL, payloadSHA); err != nil {
		if errors.Is(err, ErrWorkerAuth) {
			utils.NotFound(c, "worker not found")
			return
		}
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, gin.H{"worker_id": id, "status": "queued"})
}

// WorkerClaim handles POST /api/v1/internal/workers/claim — long-poll de la
// cola: responde apenas hay un job (o al agotarse el wait, con job=null).
// El worker reintenta en bucle: sin jobs, la conexión casi no consume.
func (m *Module) WorkerClaim(c *gin.Context) {
	w := workerFrom(c)
	wait := 25 * time.Second
	if s := c.Query("wait"); s != "" {
		if secs, err := strconv.Atoi(s); err == nil && secs > 0 && secs <= 60 {
			wait = time.Duration(secs) * time.Second
		}
	}
	// Drenaje: una GPU en pausa termina el job en curso y no reclama nuevos. Se
	// espera el long-poll igual que sin trabajo, así el agente no golpetea el
	// back en bucle; al reanudarla vuelve a reclamar en el latido siguiente.
	if w.Paused {
		select {
		case <-c.Request.Context().Done():
		case <-time.After(wait):
			utils.Success(c, gin.H{"job": nil, "paused": true})
		}
		return
	}
	deadline := time.Now().Add(wait)
	for {
		job, err := m.store.Claim(c.Request.Context(), w.ID, w.TenantID)
		if err != nil {
			utils.InternalError(c, err.Error())
			return
		}
		if job != nil {
			// El contrato es `{"job": {...}}`, igual que la respuesta vacía
			// (`{"job": null}`): el agente lee `data.job` y antes descartaba el
			// job pelado en silencio — el back lo marcaba 'running' y nadie lo
			// ejecutaba nunca.
			utils.Success(c, gin.H{"job": job})
			return
		}
		if time.Now().After(deadline) {
			utils.Success(c, gin.H{"job": nil})
			return
		}
		select {
		case <-c.Request.Context().Done():
			return
		case <-time.After(1 * time.Second):
		}
	}
}

// reportRequest es el progreso del job en ejecución.
type reportRequest struct {
	TaskID       string  `json:"task_id" binding:"required"`
	Status       string  `json:"status"` // queued|running|failed|cancelled
	Progress     float64 `json:"progress"`
	StreamStatus string  `json:"stream_status"`
	ErrorMessage string  `json:"error_message"`
	// Pasos del denoising (0 = el worker no los informa).
	CurrentStep int `json:"current_step"`
	TotalSteps  int `json:"total_steps"`
}

// WorkerReport handles POST /api/v1/internal/workers/report — progreso y
// estados terminales (failed/cancelled). El completed llega junto al
// artefacto (AttachArtifact), nunca solo.
func (m *Module) WorkerReport(c *gin.Context) {
	w := workerFrom(c)
	var req reportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if req.Status == "completed" {
		utils.BadRequest(c, "completed requires the artifact upload")
		return
	}
	if err := m.store.ReportProgress(c.Request.Context(), w.ID, req.TaskID,
		req.Status, req.Progress, req.StreamStatus, req.ErrorMessage,
		req.CurrentStep, req.TotalSteps); err != nil {
		if errors.Is(err, ErrJobNotFound) {
			utils.NotFound(c, "job not found for this worker")
			return
		}
		utils.InternalError(c, err.Error())
		return
	}
	utils.Message(c, "reported")
}

// WorkerArtifact handles POST /api/v1/internal/workers/artifacts — subida
// multipart del output terminado. El back es el dueño del archivo: lo guarda
// en su outputs/ y linkea el job. Idempotente por task_id.
func (m *Module) WorkerArtifact(c *gin.Context) {
	w := workerFrom(c)
	taskID := c.PostForm("task_id")
	if taskID == "" {
		utils.BadRequest(c, "task_id is required")
		return
	}
	file, err := c.FormFile("file")
	if err != nil {
		utils.BadRequest(c, "file is required: "+err.Error())
		return
	}
	f, err := file.Open()
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	defer f.Close()
	// io.ReadAll en vez de un Read único: un solo Read puede devolver menos
	// bytes que file.Size y dejar el artefacto truncado.
	data, err := io.ReadAll(f)
	if err != nil {
		utils.InternalError(c, "read upload: "+err.Error())
		return
	}
	if len(data) == 0 {
		utils.BadRequest(c, "empty artifact")
		return
	}
	localURL, err := utils.SaveBinaryOutput(data, file.Filename)
	if err != nil {
		utils.InternalError(c, "store artifact: "+err.Error())
		return
	}
	if err := m.store.AttachArtifact(c.Request.Context(), w.ID, taskID,
		file.Filename, localURL); err != nil {
		if errors.Is(err, ErrJobNotFound) {
			utils.NotFound(c, "job not found for this worker")
			return
		}
		utils.InternalError(c, err.Error())
		return
	}
	log.Printf("[workerbridge] worker %s uploaded artifact for %s: %s", shortID(w.ID), taskID, localURL)
	utils.Success(c, gin.H{"artifact_url": localURL})
}

// ─── Reconciler ────────────────────────────────────────────────

// ReconcileLoop barre jobs huérfanos (worker murió a mitad de generación)
// para que nada quede "running" para siempre. Corre en main con el stop
// channel del shutdown.
func ReconcileLoop(store *Store, stop <-chan struct{}) {
	ticker := time.NewTicker(2 * time.Minute)
	// Gracia para dar por perdido un claim: un job en ejecución reporta su
	// primer evento en segundos, y el worker publica jobs_active en el
	// heartbeat (RequeueStale no toca filas de una máquina ocupada).
	const unclaimedGrace = 2 * time.Minute
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			n, err := store.FailOrphans(ctx)
			if err != nil {
				log.Printf("[workerbridge] reconcile: %v", err)
			} else if n > 0 {
				log.Printf("[workerbridge] reconcile: %d orphaned job(s) marked failed", n)
			}
			// Reclamos cuya respuesta se perdió: la fila quedó 'running' sin
			// ejecutor y sin esto no la recupera nadie.
			if r, rerr := store.RequeueStale(ctx, unclaimedGrace); rerr != nil {
				log.Printf("[workerbridge] reconcile requeue: %v", rerr)
			} else if r > 0 {
				log.Printf("[workerbridge] reconcile: %d claimed-but-unstarted job(s) requeued", r)
			}
			cancel()
		}
	}
}

// Store accessor para wiring externo (reconciler arranca desde main).
func (m *Module) Store() BridgeStore { return m.store }

// ensure sql import es usado (ErrNoRows en el scan de codigos via database/sql).
var _ = sql.ErrNoRows
