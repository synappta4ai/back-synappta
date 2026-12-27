package agency

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ─── Generation logs ────────────────────────────────────────────

// GenerationLog stores the complete log for a generation task,
// linking the client payload with the AI response via task ID.
type GenerationLog struct {
	ID               string           `json:"id"`
	TaskID           string           `json:"task_id"`
	ModelName        string           `json:"model_name"`
	UserID           *int             `json:"user_id"`
	EventID          string           `json:"event_id"`
	ProgramID        string           `json:"program_id"`
	PieceID          string           `json:"piece_id"`
	PieceCode        string           `json:"piece_code"`
	GenerationNumber int              `json:"generation_number"`
	Request          string           `json:"request"` // original client payload (JSON)
	Outputs          []OutputResource `json:"outputs"`
	Status           string           `json:"status"`
	ErrorMessage     string           `json:"error_message"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at,omitempty"`
	DeletedAt        *time.Time       `json:"deleted_at,omitempty"`
	// Tipo de recurso de la generacion (video, image, audio, text).
	ResourceType string `json:"resource_type"`
	// Tipos de contenido enviados (ej. "text,image").
	ContentTypes string `json:"content_types"`
	// Costo estimado de la generacion en USD.
	EstimatedCost float64 `json:"estimated_cost"`
	// Fuente del costo: "api_response", "calculator", "pending",
	// "provider_estimate" (informado por la API del proveedor), "provider_refund".
	CostSource string `json:"cost_source"`
	// Costo en creditos del proveedor (Higgsfield cobra en creditos).
	CostCredits float64 `json:"cost_credits"`
	// Identificador con el que la generacion aparece como "Transaction ID"
	// en la consola del proveedor (request_id de Higgsfield).
	ProviderTransactionID string `json:"provider_transaction_id"`
	// Provider usage tokens (video/text generation accounting).
	UsageTokens           int64 `json:"usage_tokens"`
	UsageCompletionTokens int64 `json:"usage_completion_tokens"`
	// Video metadata from the provider response.
	VideoDuration   int    `json:"video_duration"`
	VideoResolution string `json:"video_resolution"`
	VideoRatio      string `json:"video_ratio"`
	VideoSeed       int64  `json:"video_seed"`
	VideoFPS        int    `json:"video_fps"`
	// Estimated progress percent 0-100 (100 on terminal states).
	Progress int `json:"progress"`
	// Two-check rating set by the creator ("Buena toma" / "Elegida final").
	RatingGood  bool `json:"rating_good"`
	RatingFinal bool `json:"rating_final"`
	// Enriched fields (LEFT JOIN, not stored in generation_logs)
	EventName       string `json:"event_name"`
	UserDisplayName string `json:"user_display_name"`
	PieceName       string `json:"piece_name"`
	// Project the generated resource was assigned to after saving it to the
	// library (empty when it hasn't been assigned anywhere).
	AssignedEventID   string `json:"assigned_event_id,omitempty"`
	AssignedEventName string `json:"assigned_event_name,omitempty"`
}

// ListLogsFilter holds pagination and filter params for listing logs.
type ListLogsFilter struct {
	Page         int    `form:"page"`
	Limit        int    `form:"limit"`
	EventID      string `form:"event_id"`
	ProgramID    string `form:"program_id"`
	PieceID      string `form:"piece_id"`
	Status       string `form:"status"`
	ModelName    string `form:"model_name"`
	UserID       int    `form:"user_id"`
	DateFrom     string `form:"date_from"`
	DateTo       string `form:"date_to"`
	ResourceType string `form:"resource_type"`
	// HasOutputs filters to generations with at least one stored output.
	HasOutputs bool `form:"-"`
}

// ListLogsResponse holds the paginated response for listing logs.
type ListLogsResponse struct {
	Logs       []GenerationLog `json:"logs"`
	Total      int             `json:"total"`
	Page       int             `json:"page"`
	Limit      int             `json:"limit"`
	TotalPages int             `json:"total_pages"`
}

// CostSummaryResponse holds the total cost for filtered generation logs.
type CostSummaryResponse struct {
	TotalCost float64 `json:"total_cost"`
}

// ─── GenerationLogStore ─────────────────────────────────────────

// GenerationLogStore persists generation logs in the tenant schema.
type GenerationLogStore struct {
	db *sql.DB
}

// NewGenerationLogStore builds a log store over a tenant pool.
func NewGenerationLogStore(db *sql.DB) *GenerationLogStore {
	return &GenerationLogStore{db: db}
}

const genLogListCols = `gl.id, gl.task_id, gl.model_name,
		gl.status,
		COALESCE(gl.error_message, '') AS error_message,
		gl.user_id,
		COALESCE(gl.event_id::text, '') AS event_id,
		COALESCE(gl.program_id::text, '') AS program_id,
		COALESCE(gl.piece_id::text, '') AS piece_id,
		COALESCE(gl.piece_code, '') AS piece_code,
		COALESCE(gl.generation_number, 0) AS generation_number,
		COALESCE(gl.outputs, '') AS outputs,
		gl.resource_type, gl.content_types,
		gl.estimated_cost, gl.cost_source,
		gl.cost_credits, COALESCE(gl.provider_transaction_id, '') AS provider_transaction_id,
		gl.usage_tokens, gl.usage_completion_tokens,
		gl.video_duration, COALESCE(gl.video_resolution, '') AS video_resolution,
		COALESCE(gl.video_ratio, '') AS video_ratio,
		gl.video_seed, gl.video_fps, gl.progress,
		gl.rating_good, gl.rating_final,
		gl.created_at, gl.updated_at`

const genLogFullCols = `gl.id, gl.task_id, gl.model_name,
		COALESCE(gl.request_payload, '') AS request_payload,
		COALESCE(gl.outputs, '') AS outputs,
		gl.status,
		COALESCE(gl.error_message, '') AS error_message,
		gl.user_id,
		COALESCE(gl.event_id::text, '') AS event_id,
		COALESCE(gl.program_id::text, '') AS program_id,
		COALESCE(gl.piece_id::text, '') AS piece_id,
		COALESCE(gl.piece_code, '') AS piece_code,
		COALESCE(gl.generation_number, 0) AS generation_number,
		gl.resource_type, gl.content_types,
		gl.estimated_cost, gl.cost_source,
		gl.cost_credits, COALESCE(gl.provider_transaction_id, '') AS provider_transaction_id,
		gl.usage_tokens, gl.usage_completion_tokens,
		gl.video_duration, COALESCE(gl.video_resolution, '') AS video_resolution,
		COALESCE(gl.video_ratio, '') AS video_ratio,
		gl.video_seed, gl.video_fps, gl.progress,
		gl.rating_good, gl.rating_final,
		gl.created_at, gl.updated_at, gl.deleted_at`

const genLogJoinCols = `COALESCE(ev.name, '') AS event_name,
		COALESCE(ap.event_id::text, '') AS assigned_event_id,
		COALESCE(ap.name, '') AS assigned_event_name,
		COALESCE(u.name || ' ' || u.surname, '') AS user_display_name,
		COALESCE(pc.name, '') AS piece_name`

const genLogFromJoins = `FROM generation_logs gl
		LEFT JOIN events ev ON ev.id = gl.event_id
		LEFT JOIN pieces pc ON pc.id = gl.piece_id
		LEFT JOIN users u ON u.id = gl.user_id
		LEFT JOIN LATERAL (
			SELECT ef.event_id, ev2.name
			FROM file_generations fg
			JOIN event_files ef ON ef.file_id = fg.file_id
			JOIN events ev2 ON ev2.id = ef.event_id
			WHERE fg.task_id = gl.task_id
				AND ef.event_id IS DISTINCT FROM gl.event_id
			ORDER BY ef.created_at, ef.id
			LIMIT 1
		) ap ON TRUE`

// scanListRow scans a list query row (without request payload).
func (s *GenerationLogStore) scanListRow(row *GenerationLog, scanner interface {
	Scan(dest ...interface{}) error
}) error {
	var outputsStr string
	err := scanner.Scan(
		&row.ID, &row.TaskID, &row.ModelName,
		&row.Status, &row.ErrorMessage,
		&row.UserID, &row.EventID, &row.ProgramID, &row.PieceID, &row.PieceCode,
		&row.GenerationNumber,
		&outputsStr,
		&row.ResourceType, &row.ContentTypes,
		&row.EstimatedCost, &row.CostSource,
		&row.CostCredits, &row.ProviderTransactionID,
		&row.UsageTokens, &row.UsageCompletionTokens,
		&row.VideoDuration, &row.VideoResolution, &row.VideoRatio,
		&row.VideoSeed, &row.VideoFPS, &row.Progress,
		&row.RatingGood, &row.RatingFinal,
		&row.CreatedAt, &row.UpdatedAt,
		&row.EventName, &row.AssignedEventID, &row.AssignedEventName,
		&row.UserDisplayName, &row.PieceName,
	)
	if err != nil {
		return err
	}
	if outputsStr != "" {
		json.Unmarshal([]byte(outputsStr), &row.Outputs)
	}
	return nil
}

// scanDetailRow scans a detail query row (includes request payload and outputs).
func (s *GenerationLogStore) scanDetailRow(row *GenerationLog, scanner interface {
	Scan(dest ...interface{}) error
}) error {
	var outputsStr string
	err := scanner.Scan(
		&row.ID, &row.TaskID, &row.ModelName,
		&row.Request, &outputsStr,
		&row.Status, &row.ErrorMessage,
		&row.UserID, &row.EventID, &row.ProgramID, &row.PieceID, &row.PieceCode,
		&row.GenerationNumber,
		&row.ResourceType, &row.ContentTypes,
		&row.EstimatedCost, &row.CostSource,
		&row.CostCredits, &row.ProviderTransactionID,
		&row.UsageTokens, &row.UsageCompletionTokens,
		&row.VideoDuration, &row.VideoResolution, &row.VideoRatio,
		&row.VideoSeed, &row.VideoFPS, &row.Progress,
		&row.RatingGood, &row.RatingFinal,
		&row.CreatedAt, &row.UpdatedAt, &row.DeletedAt,
		&row.EventName, &row.AssignedEventID, &row.AssignedEventName,
		&row.UserDisplayName, &row.PieceName,
	)
	if err != nil {
		return err
	}
	if outputsStr != "" {
		json.Unmarshal([]byte(outputsStr), &row.Outputs)
	}
	return nil
}

// Create inserts a new generation log entry.
func (s *GenerationLogStore) Create(log *GenerationLog) error {
	query := `INSERT INTO generation_logs (task_id, model_name, request_payload, outputs, status, error_message, user_id, event_id, program_id, piece_id, piece_code, generation_number, resource_type, content_types, estimated_cost, cost_source, cost_credits, provider_transaction_id, video_duration, video_resolution, video_ratio)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		RETURNING id, created_at, updated_at`

	outputsStr := marshalOutputs(log.Outputs)

	return s.db.QueryRow(query,
		log.TaskID,
		log.ModelName,
		nullIfEmptyStr(log.Request),
		nullIfEmptyStr(outputsStr),
		log.Status,
		nullIfEmptyStr(log.ErrorMessage),
		log.UserID,
		nullIfEmptyStr(log.EventID),
		nullIfEmptyStr(log.ProgramID),
		nullIfEmptyStr(log.PieceID),
		log.PieceCode,
		log.GenerationNumber,
		log.ResourceType,
		log.ContentTypes,
		log.EstimatedCost,
		log.CostSource,
		log.CostCredits,
		log.ProviderTransactionID,
		log.VideoDuration,
		log.VideoResolution,
		log.VideoRatio,
	).Scan(&log.ID, &log.CreatedAt, &log.UpdatedAt)
}

// GetByID returns a single log entry by its ID (includes full payload).
func (s *GenerationLogStore) GetByID(id string) (*GenerationLog, error) {
	log := &GenerationLog{}
	query := `SELECT ` + genLogFullCols + `, ` + genLogJoinCols + ` ` + genLogFromJoins + ` WHERE gl.id = $1 AND gl.deleted_at IS NULL`
	if err := s.scanDetailRow(log, s.db.QueryRow(query, id)); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return log, nil
}

// GetByTaskID returns a log entry by its task ID (includes full payload).
func (s *GenerationLogStore) GetByTaskID(taskID string) (*GenerationLog, error) {
	log := &GenerationLog{}
	query := `SELECT ` + genLogFullCols + `, ` + genLogJoinCols + ` ` + genLogFromJoins + ` WHERE gl.task_id = $1 AND gl.deleted_at IS NULL`
	if err := s.scanDetailRow(log, s.db.QueryRow(query, taskID)); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return log, nil
}

// UpdateByTaskID updates a log entry by its task ID (when async tasks complete).
func (s *GenerationLogStore) UpdateByTaskID(taskID string, outputs []OutputResource, status, errorMessage string) error {
	query := `UPDATE generation_logs
		SET outputs = $1, status = $2, error_message = $3, updated_at = NOW()
		WHERE task_id = $4 AND deleted_at IS NULL`

	outputsStr := marshalOutputs(outputs)

	result, err := s.db.Exec(query, nullIfEmptyStr(outputsStr), status, nullIfEmptyStr(errorMessage), taskID)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return fmt.Errorf("generation log not found for task: %s", taskID)
	}
	return nil
}

// RefundProviderCostByTaskID zeroes the provider-reported spend of a task
// (Higgsfield refunds failed/nsfw/canceled requests). Only rows whose cost
// came from the provider estimate are touched, so locally-calculated costs
// (Seedance, Seedream) keep their behavior. Returns the affected row count.
func (s *GenerationLogStore) RefundProviderCostByTaskID(taskID string) (int64, error) {
	query := `UPDATE generation_logs SET
		estimated_cost = 0, cost_credits = 0, cost_source = 'provider_refund', updated_at = NOW()
		WHERE task_id = $1 AND deleted_at IS NULL AND cost_source = 'provider_estimate'`
	res, err := s.db.Exec(query, taskID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ListCostBackfillCandidates returns the newest rows whose spend is missing
// (empty/pending source, or a $0 calculator row) so the login-triggered
// backfill can recompute them from request_payload. Gemini rows are filtered
// by the caller (free tier, $0 is genuine).
func (s *GenerationLogStore) ListCostBackfillCandidates(limit int) ([]GenerationLog, error) {
	query := `SELECT id, task_id, model_name,
		COALESCE(request_payload, '') AS request_payload,
		estimated_cost, COALESCE(cost_source, '') AS cost_source,
		video_duration, COALESCE(video_resolution, '') AS video_resolution,
		COALESCE(video_ratio, '') AS video_ratio
		FROM generation_logs
		WHERE deleted_at IS NULL
		AND cost_source <> 'provider_refund'
		AND (cost_source = '' OR cost_source = 'pending'
			OR (estimated_cost = 0 AND cost_source = 'calculator')
			OR (video_resolution = '' AND request_payload LIKE '%resolution%'))
		ORDER BY created_at DESC LIMIT $1`
	rows, err := s.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GenerationLog
	for rows.Next() {
		var l GenerationLog
		if err := rows.Scan(&l.ID, &l.TaskID, &l.ModelName, &l.Request,
			&l.EstimatedCost, &l.CostSource,
			&l.VideoDuration, &l.VideoResolution, &l.VideoRatio); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetGenerateResponseBody returns the stored submit-phase response for a task
// (sync generators answer inline, so usage/cost figures live here, not in a
// poll row). Empty string when no submit trace was recorded.
func (s *ServerCommunicationStore) GetGenerateResponseBody(taskID string) (string, error) {
	var body string
	err := s.db.QueryRow(
		`SELECT COALESCE(response_body, '') FROM server_communications
		 WHERE task_id = $1 AND phase = 'generate'
		 ORDER BY created_at DESC LIMIT 1`,
		taskID,
	).Scan(&body)
	if err != nil {
		return "", err
	}
	return body, nil
}

// ApplyCostBackfill patches a row with a recomputed spend and request shape.
// A zero cost or empty source/ratio leaves the stored value untouched, so
// partial recomputes never erase data. Cost writes only land on rows without
// a provider-reported spend.
func (s *GenerationLogStore) ApplyCostBackfill(id string, cost float64, source string, duration int, resolution, ratio string) error {
	query := `UPDATE generation_logs SET
		estimated_cost = CASE WHEN $1::float8 > 0 AND cost_source NOT IN ('provider_estimate', 'provider_usage', 'provider_price', 'api_response', 'provider_refund') THEN $1::float8 ELSE estimated_cost END,
		cost_source = CASE WHEN $2::text <> '' AND cost_source NOT IN ('provider_estimate', 'provider_usage', 'provider_price', 'api_response', 'provider_refund') THEN $2::text ELSE cost_source END,
		video_duration = CASE WHEN video_duration = 0 AND $3::float8 > 0 THEN $3::float8 ELSE video_duration END,
		video_resolution = CASE WHEN video_resolution = '' AND $4::text <> '' THEN $4::text ELSE video_resolution END,
		video_ratio = CASE WHEN video_ratio = '' AND $5 <> '' THEN $5 ELSE video_ratio END,
		updated_at = NOW()
		WHERE id = $6 AND deleted_at IS NULL`
	_, err := s.db.Exec(query, cost, source, duration, resolution, ratio, id)
	return err
}

// ApplyProviderCostByTaskID writes a recovered spend for one task: each leg
// updates only when a value was found, and refunded rows are never touched.
// Rows with a local cost are left to ApplyCostBackfill.
func (s *GenerationLogStore) ApplyProviderCostByTaskID(taskID string, usd, credits float64, source string) error {
	query := `UPDATE generation_logs SET
		estimated_cost = CASE WHEN $2::float8 > 0 THEN $2::float8 ELSE estimated_cost END,
		cost_credits = CASE WHEN $3::float8 > 0 THEN $3::float8 ELSE cost_credits END,
		cost_source = CASE WHEN $4::text <> '' THEN $4::text ELSE cost_source END,
		updated_at = NOW()
		WHERE task_id = $1 AND deleted_at IS NULL
		AND cost_source <> 'provider_refund'`
	_, err := s.db.Exec(query, taskID, usd, credits, source)
	return err
}

// ApplyProviderCostByID writes a recovered spend on the exact row the trace
// read: a task ID can repeat across retried or refunded submits, so the
// task-scoped update could land on a different row than the reported one.
// Refunded rows are never touched. Returns the rows actually updated.
func (s *GenerationLogStore) ApplyProviderCostByID(id string, usd, credits float64, source string) (int64, error) {
	query := `UPDATE generation_logs SET
		estimated_cost = CASE WHEN $2::float8 > 0 THEN $2::float8 ELSE estimated_cost END,
		cost_credits = CASE WHEN $3::float8 > 0 THEN $3::float8 ELSE cost_credits END,
		cost_source = CASE WHEN $4::text <> '' THEN $4::text ELSE cost_source END,
		updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL
		AND cost_source <> 'provider_refund'`
	var appliedCost float64
	var appliedSource string
	err := s.db.QueryRow(query+` RETURNING estimated_cost, COALESCE(cost_source, '')`,
		id, usd, credits, source).Scan(&appliedCost, &appliedSource)
	if err != nil {
		if err == sql.ErrNoRows {
			log.Printf("[cost-recovery] apply id=%s usd=%.4f source=%s: sin fila aplicable", id, usd, source)
			return 0, nil
		}
		return 0, err
	}
	log.Printf("[cost-recovery] apply id=%s usd=%.4f credits=%.3f source=%s → stored cost=%.4f source=%s",
		id, usd, credits, source, appliedCost, appliedSource)
	return 1, nil
}

// GetCostByID returns the stored spend of one row so the recovery trace
// reports exactly the row it repaired.
func (s *GenerationLogStore) GetCostByID(id string) (CostRecoveryRow, error) {
	var row CostRecoveryRow
	err := s.db.QueryRow(
		`SELECT estimated_cost, cost_credits, COALESCE(cost_source, '')
		 FROM generation_logs WHERE id = $1 AND deleted_at IS NULL`,
		id,
	).Scan(&row.EstimatedCost, &row.CostCredits, &row.CostSource)
	return row, err
}

// GetCostByTaskID returns the stored spend of a task: one cheap query so the
// recovery trace reports the row after the repair.
func (s *GenerationLogStore) GetCostByTaskID(taskID string) (CostRecoveryRow, error) {
	var row CostRecoveryRow
	err := s.db.QueryRow(
		`SELECT estimated_cost, cost_credits, COALESCE(cost_source, '')
		 FROM generation_logs WHERE task_id = $1 AND deleted_at IS NULL`,
		taskID,
	).Scan(&row.EstimatedCost, &row.CostCredits, &row.CostSource)
	return row, err
}

// UpdateMetadataByTaskID persists video generation metadata + progress sampled
// from the provider response. Only non-zero values overwrite existing ones so
// partial responses never erase previously stored data.
func (s *GenerationLogStore) UpdateMetadataByTaskID(taskID string, md VideoMetadata) error {
	query := `UPDATE generation_logs SET
		usage_tokens = GREATEST(usage_tokens, $1),
		usage_completion_tokens = GREATEST(usage_completion_tokens, $2),
		video_duration = CASE WHEN $3::float8 > 0 THEN $3::float8 ELSE video_duration END,
		video_resolution = CASE WHEN $4::text <> '' THEN $4::text ELSE video_resolution END,
		video_ratio = CASE WHEN $5 <> '' THEN $5 ELSE video_ratio END,
		video_seed = CASE WHEN $6 > 0 THEN $6 ELSE video_seed END,
		video_fps = CASE WHEN $7 > 0 THEN $7 ELSE video_fps END,
		progress = CASE WHEN progress >= 100 AND $8 < 100 THEN $8
		                ELSE GREATEST(progress, $8) END,
		updated_at = NOW()
		WHERE task_id = $9 AND deleted_at IS NULL`
	_, err := s.db.Exec(query,
		md.UsageTokens, md.UsageCompletionTokens,
		md.Duration, md.Resolution, md.Ratio, md.Seed, md.FPS,
		md.Progress, taskID,
	)
	return err
}

// GetProgressByTaskID returns the stored progress percent for a task.
func (s *GenerationLogStore) GetProgressByTaskID(taskID string) (int, error) {
	var progress int
	err := s.db.QueryRow(
		`SELECT progress FROM generation_logs WHERE task_id = $1 AND deleted_at IS NULL`,
		taskID,
	).Scan(&progress)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return progress, err
}

// List returns paginated generation logs, newest first (light columns).
func (s *GenerationLogStore) List(page, limit int) ([]GenerationLog, int, error) {
	return s.ListByFilter(ListLogsFilter{Page: page, Limit: limit})
}

// ListByFilter returns paginated generation logs filtered by the given criteria.
func (s *GenerationLogStore) ListByFilter(f ListLogsFilter) ([]GenerationLog, int, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Limit < 1 || f.Limit > 100 {
		f.Limit = 20
	}
	offset := (f.Page - 1) * f.Limit

	where, args := buildLogWhere(f)
	argIdx := len(args) + 1

	var total int
	countQuery := "SELECT COUNT(*) FROM generation_logs gl " + where
	if err := s.db.QueryRow(countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	query := "SELECT " + genLogListCols + ", " + genLogJoinCols + " " + genLogFromJoins + " " + where +
		" ORDER BY gl.created_at DESC LIMIT $" + itoa(argIdx) + " OFFSET $" + itoa(argIdx+1)
	args = append(args, f.Limit, offset)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var logs []GenerationLog
	for rows.Next() {
		var l GenerationLog
		if err := s.scanListRow(&l, rows); err != nil {
			return nil, 0, err
		}
		logs = append(logs, l)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return logs, total, nil
}

// SumCostByFilter returns the total estimated_cost matching the filters.
func (s *GenerationLogStore) SumCostByFilter(f ListLogsFilter) (float64, error) {
	where, args := buildLogWhere(f)
	query := "SELECT COALESCE(SUM(gl.estimated_cost), 0) FROM generation_logs gl " + where
	var total float64
	if err := s.db.QueryRow(query, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

// ─── Trash (papelera de videos/imágenes generadas) ──────────────

// TrashLog soft-deletes one generation (moves it to the trash). The row
// stays 30 days for recovery; the nightly purge removes it permanently.
func (s *GenerationLogStore) TrashLog(id string) error {
	res, err := s.db.Exec(`UPDATE generation_logs SET deleted_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RestoreLog returns a trashed generation to the gallery.
func (s *GenerationLogStore) RestoreLog(id string) error {
	res, err := s.db.Exec(`UPDATE generation_logs SET deleted_at = NULL, updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NOT NULL`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListTrash returns paginated trashed generations (newest trashed first).
// resourceType narrows to "video" / "image" ("" = all).
func (s *GenerationLogStore) ListTrash(page, limit int, resourceType string) ([]GenerationLog, int, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	offset := (page - 1) * limit

	where := "WHERE gl.deleted_at IS NOT NULL"
	args := []interface{}{}
	if resourceType != "" {
		where += " AND gl.resource_type = $1"
		args = append(args, resourceType)
	}

	var total int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM generation_logs gl "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	query := "SELECT " + genLogListCols + ", gl.deleted_at, " + genLogJoinCols + " " + genLogFromJoins + " " + where +
		" ORDER BY gl.deleted_at DESC LIMIT $" + itoa(len(args)+1) + " OFFSET $" + itoa(len(args)+2)
	args = append(args, limit, offset)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var logs []GenerationLog
	for rows.Next() {
		var l GenerationLog
		var outputsStr string
		if err := rows.Scan(
			&l.ID, &l.TaskID, &l.ModelName,
			&l.Status, &l.ErrorMessage,
			&l.UserID, &l.EventID, &l.ProgramID, &l.PieceID, &l.PieceCode,
			&l.GenerationNumber,
			&outputsStr,
			&l.ResourceType, &l.ContentTypes,
			&l.EstimatedCost, &l.CostSource,
			&l.CostCredits, &l.ProviderTransactionID,
			&l.UsageTokens, &l.UsageCompletionTokens,
			&l.VideoDuration, &l.VideoResolution, &l.VideoRatio,
			&l.VideoSeed, &l.VideoFPS, &l.Progress,
			&l.RatingGood, &l.RatingFinal,
			&l.CreatedAt, &l.UpdatedAt, &l.DeletedAt,
			&l.EventName, &l.AssignedEventID, &l.AssignedEventName,
			&l.UserDisplayName, &l.PieceName,
		); err != nil {
			return nil, 0, err
		}
		if outputsStr != "" {
			json.Unmarshal([]byte(outputsStr), &l.Outputs)
		}
		logs = append(logs, l)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return logs, total, nil
}

// ExpiredTrashRow is a trashed generation past its retention (for purge).
type ExpiredTrashRow struct {
	ID      string
	Outputs string
}

// ListExpiredTrash returns trashed rows older than the cutoff (bounded).
func (s *GenerationLogStore) ListExpiredTrash(cutoff time.Time, limit int) ([]ExpiredTrashRow, error) {
	if limit < 1 || limit > 1000 {
		limit = 500
	}
	rows, err := s.db.Query(`SELECT id, COALESCE(outputs, '') FROM generation_logs
		WHERE deleted_at IS NOT NULL AND deleted_at < $1 ORDER BY deleted_at ASC LIMIT $2`, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExpiredTrashRow
	for rows.Next() {
		var r ExpiredTrashRow
		if err := rows.Scan(&r.ID, &r.Outputs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteLogsByIDs permanently removes generation rows and their asset
// records (generated_assets mirrors the task outputs per piece).
func (s *GenerationLogStore) DeleteLogsByIDs(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := s.db.Exec(`DELETE FROM generated_assets WHERE task_id IN
		(SELECT task_id FROM generation_logs WHERE id = ANY($1))`, ids); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM generation_logs WHERE id = ANY($1)`, ids)
	return err
}

// ListRecentByUser returns the user's most recent generations (own rows only).
// Includes the request payload so clients can rebuild the original studio
// request (prompt, ratio, resolution, duration) after a page reload.
func (s *GenerationLogStore) ListRecentByUser(userID int64, limit int) ([]GenerationLog, error) {
	if limit < 1 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT `+genLogFullCols+`, `+genLogJoinCols+` `+genLogFromJoins+`
		WHERE gl.deleted_at IS NULL AND gl.user_id = $1
		ORDER BY gl.created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []GenerationLog
	for rows.Next() {
		var l GenerationLog
		if err := s.scanDetailRow(&l, rows); err != nil {
			return nil, err
		}
		logs = append(logs, l)
	}
	return logs, rows.Err()
}

// UserHistoryFilter selects the caller's generations for the studio
// date-history (session recovery). FromDate/ToDate are optional bounds on
// created_at (inclusive/exclusive respectively); ResourceType filters by modality.
type UserHistoryFilter struct {
	FromDate     *time.Time
	ToDate       *time.Time
	ResourceType string
	// Cuando viene seteado, la consulta devuelve TODAS las generaciones del
	// evento (proyecto) en lugar de las filas del propio usuario.
	EventID string
	Limit   int
}

// ListHistoryByUser returns the user's generations inside an optional
// created_at window (own rows only, newest first), including the request
// payload so the client can rebuild and re-run the original studio request.
func (s *GenerationLogStore) ListHistoryByUser(userID int64, f UserHistoryFilter) ([]GenerationLog, error) {
	if f.Limit < 1 || f.Limit > 200 {
		f.Limit = 100
	}
	query := `SELECT ` + genLogFullCols + `, ` + genLogJoinCols + ` ` + genLogFromJoins + `
		WHERE gl.deleted_at IS NULL`
	args := []interface{}{}
	if f.EventID != "" {
		// Project view (projects page): all the generations of the event —
		// the event belongs to this tenant DB, so the rows are tenant-scoped.
		args = append(args, f.EventID)
		query += fmt.Sprintf(" AND gl.event_id = $%d", len(args))
	} else {
		args = append(args, userID)
		query += fmt.Sprintf(" AND gl.user_id = $%d", len(args))
	}
	if f.FromDate != nil {
		args = append(args, *f.FromDate)
		query += fmt.Sprintf(" AND gl.created_at >= $%d", len(args))
	}
	if f.ToDate != nil {
		args = append(args, *f.ToDate)
		query += fmt.Sprintf(" AND gl.created_at < $%d", len(args))
	}
	if f.ResourceType != "" {
		args = append(args, f.ResourceType)
		query += fmt.Sprintf(" AND gl.resource_type = $%d", len(args))
	}
	query += fmt.Sprintf(" ORDER BY gl.created_at DESC LIMIT $%d", len(args)+1)
	args = append(args, f.Limit)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []GenerationLog
	for rows.Next() {
		var l GenerationLog
		if err := s.scanDetailRow(&l, rows); err != nil {
			return nil, err
		}
		logs = append(logs, l)
	}
	return logs, rows.Err()
}

// UpdateRatingByTaskID sets the two-check rating of one task. Only the owner
// may rate: the update matches user_id too and returns rows affected (0 =
// not found or not the caller's row).
func (s *GenerationLogStore) UpdateRatingByTaskID(taskID string, userID int64, good, final bool) (int64, error) {
	res, err := s.db.Exec(`UPDATE generation_logs
		SET rating_good = $2, rating_final = $3, updated_at = CURRENT_TIMESTAMP
		WHERE task_id = $1 AND user_id = $4 AND deleted_at IS NULL`,
		taskID, good, final, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListNonFinalTaskIDs returns task ids with a non-terminal status (reconciler input).
func (s *GenerationLogStore) ListNonFinalTaskIDs(limit int) ([]GenerationLog, error) {
	rows, err := s.db.Query(`SELECT `+genLogFullCols+`, `+genLogJoinCols+` `+genLogFromJoins+`
		WHERE gl.deleted_at IS NULL AND gl.status NOT IN ('succeeded', 'failed', 'cancelled')
		ORDER BY gl.created_at ASC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []GenerationLog
	for rows.Next() {
		var l GenerationLog
		if err := s.scanDetailRow(&l, rows); err != nil {
			return nil, err
		}
		logs = append(logs, l)
	}
	return logs, rows.Err()
}

func buildLogWhere(f ListLogsFilter) (string, []interface{}) {
	where := "WHERE gl.deleted_at IS NULL"
	args := []interface{}{}
	argIdx := 1
	add := func(col string, val interface{}, ilike bool) {
		if ilike {
			where += fmt.Sprintf(" AND %s ILIKE $%d", col, argIdx)
			args = append(args, "%"+fmt.Sprint(val)+"%")
		} else {
			where += fmt.Sprintf(" AND %s = $%d", col, argIdx)
			args = append(args, val)
		}
		argIdx++
	}
	if f.EventID != "" {
		add("gl.event_id", f.EventID, false)
	}
	if f.ProgramID != "" {
		add("gl.program_id", f.ProgramID, false)
	}
	if f.PieceID != "" {
		add("gl.piece_id", f.PieceID, false)
	}
	if f.Status != "" {
		add("gl.status", f.Status, false)
	}
	if f.ModelName != "" {
		add("gl.model_name", f.ModelName, true)
	}
	if f.UserID > 0 {
		add("gl.user_id", f.UserID, false)
	}
	if f.DateFrom != "" {
		add("gl.created_at", f.DateFrom, false)
	}
	if f.DateTo != "" {
		add("gl.created_at", f.DateTo+"T23:59:59Z", false)
	}
	if f.ResourceType != "" {
		add("gl.resource_type", f.ResourceType, false)
	}
	// Only generations that actually produced an output (used by the videos
	// gallery; empty outputs have nothing to show).
	if f.HasOutputs {
		where += " AND gl.outputs IS NOT NULL AND gl.outputs <> '' AND gl.outputs <> '[]'"
	}
	return where, args
}

func marshalOutputs(outputs []OutputResource) string {
	if len(outputs) == 0 {
		return ""
	}
	b, err := json.Marshal(outputs)
	if err != nil {
		return ""
	}
	return string(b)
}

func nullIfEmptyStr(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// ─── Server communications ─────────────────────────────────────

// ServerCommunication stores a trace of every request sent to an external AI API.
// Credential fields are ALWAYS stored masked (see credential.MaskPublic) — never raw secrets.
type ServerCommunication struct {
	ID        string `json:"id"`
	TaskID    string `json:"task_id"`
	ModelName string `json:"model_name"`
	Endpoint  string `json:"endpoint"`
	Method    string `json:"method"`
	// phase separates the generation submit ("generate") from status polls
	// ("poll") so both traces of one task group into a single logical record.
	Phase string `json:"phase,omitempty"`
	// Polling aggregates: how many polls happened and the submit→finish span.
	PollCount       int       `json:"poll_count"`
	StartedAt       time.Time `json:"started_at,omitempty"`
	FinishedAt      time.Time `json:"finished_at,omitempty"`
	TotalDurationMs int64     `json:"total_duration_ms"`
	RequestBody     string    `json:"request_body,omitempty"`
	ResponseBody    string    `json:"response_body,omitempty"`
	// List trims bodies to a preview: true when the full text must be
	// fetched with GetByID (detail dialog). Estimate bodies are tiny and
	// never trimmed, so the cost column keeps working from the list.
	RequestTruncated  bool   `json:"request_truncated,omitempty"`
	ResponseTruncated bool   `json:"response_truncated,omitempty"`
	StatusCode        int    `json:"status_code"`
	DurationMs        int64  `json:"duration_ms"`
	ErrorMessage      string `json:"error_message,omitempty"`
	// Audit: who triggered the call.
	UserID     int64  `json:"user_id"`
	Username   string `json:"username"`
	TenantSlug string `json:"tenant_slug"`
	// Audit: which credentials were used (masked).
	CredentialProvider string    `json:"credential_provider"`
	APIKeyMask         string    `json:"api_key_mask"`
	AccessKeyMask      string    `json:"access_key_mask"`
	SecretKeyMask      string    `json:"secret_key_mask"`
	AuthType           string    `json:"auth_type"` // bearer | ak_sk | none
	CreatedAt          time.Time `json:"created_at"`
}

// ServerCommunicationStore persists external API traces.
type ServerCommunicationStore struct {
	db *sql.DB
}

// NewServerCommunicationStore builds a comm store over a tenant pool.
func NewServerCommunicationStore(db *sql.DB) *ServerCommunicationStore {
	return &ServerCommunicationStore{db: db}
}

const serverCommCols = `id, task_id, model_name, endpoint, method,
	COALESCE(phase, '') AS phase,
	COALESCE(poll_count, 0) AS poll_count,
	COALESCE(started_at, '0001-01-01T00:00:00Z') AS started_at,
	COALESCE(finished_at, '0001-01-01T00:00:00Z') AS finished_at,
	COALESCE(total_duration_ms, 0) AS total_duration_ms,
	COALESCE(request_body, '') AS request_body,
	COALESCE(response_body, '') AS response_body,
	status_code, duration_ms,
	COALESCE(error_message, '') AS error_message,
	COALESCE(user_id, 0) AS user_id,
	COALESCE(username, '') AS username,
	COALESCE(tenant_slug, '') AS tenant_slug,
	COALESCE(credential_provider, '') AS credential_provider,
	COALESCE(api_key_mask, '') AS api_key_mask,
	COALESCE(access_key_mask, '') AS access_key_mask,
	COALESCE(secret_key_mask, '') AS secret_key_mask,
	COALESCE(auth_type, '') AS auth_type,
	created_at`

// Create inserts a server communication trace.
//
// Polling traces (phase "poll") are task-focused: when a poll trace for the
// same task already exists, it is UPDATED in place — the response body and
// status refresh to the latest terminal poll, poll_count accumulates, and
// total_duration_ms is recomputed as submit→finish so the log shows one row
// per task event instead of one row per polling tick.
func (s *ServerCommunicationStore) Create(log *ServerCommunication) error {
	if log.ID == "" {
		log.ID = uuid.New().String()
	}
	if log.Phase == "poll" && log.TaskID != "" {
		// Task-focused upsert: keep a single poll trace per task, refreshed on
		// every terminal poll (newest response_body / status wins). poll_count
		// accumulates; total_duration_ms = finished_at - started_at spans the
		// whole generation so progress can be estimated while polling.
		query := `UPDATE server_communications SET
			response_body = $1,
			status_code = $2,
			error_message = $3,
			poll_count = COALESCE(poll_count, 0) + 1,
			started_at = COALESCE(started_at, $6::timestamptz),
			finished_at = CASE WHEN $5::timestamptz IS NOT NULL THEN NOW() ELSE finished_at END,
			total_duration_ms = CASE
				WHEN $5::timestamptz IS NOT NULL AND started_at IS NOT NULL
					AND started_at > '0001-01-01'::timestamptz AND started_at < NOW()
				THEN LEAST(
					(EXTRACT(EPOCH FROM (NOW() - started_at)) * 1000)::BIGINT,
					999999999
				)
				ELSE total_duration_ms END,
			created_at = NOW()
			WHERE task_id = $4 AND phase = 'poll'
			RETURNING id, COALESCE(started_at, '0001-01-01T00:00:00Z'),
				COALESCE(finished_at, '0001-01-01T00:00:00Z'), poll_count, total_duration_ms`
		var existingID string
		err := s.db.QueryRow(query,
			nullIfEmptyStr(log.ResponseBody), log.StatusCode, nullIfEmptyStr(log.ErrorMessage), log.TaskID, nullTimePtr(log.FinishedAt), nullTimePtr(log.StartedAt),
		).Scan(&existingID, &log.StartedAt, &log.FinishedAt, &log.PollCount, &log.TotalDurationMs)
		if err == nil {
			log.ID = existingID
			log.CreatedAt = log.FinishedAt
			return nil
		}
		// No existing poll trace for this task — fall through to insert.
	}
	query := `INSERT INTO server_communications
		(id, task_id, model_name, endpoint, method, phase, poll_count, started_at, finished_at, total_duration_ms,
		 request_body, response_body, status_code, duration_ms, error_message,
		 user_id, username, tenant_slug, credential_provider, api_key_mask, access_key_mask, secret_key_mask, auth_type, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7,
			CASE WHEN $8::timestamptz IS NULL THEN NOW() ELSE $8::timestamptz END,
			CASE WHEN $9::timestamptz IS NULL THEN NOW() ELSE $9::timestamptz END,
			$10,
			$11, $12, $13, $14, $15,
			$16, $17, $18, $19, $20, $21, $22, $23, NOW())
		RETURNING created_at`
	return s.db.QueryRow(query, log.ID, log.TaskID, log.ModelName, log.Endpoint, log.Method,
		nullIfEmptyStr(log.Phase), log.PollCount,
		nullTimePtr(log.StartedAt), nullTimePtr(log.FinishedAt), log.TotalDurationMs,
		nullIfEmptyStr(log.RequestBody), nullIfEmptyStr(log.ResponseBody),
		log.StatusCode, log.DurationMs, nullIfEmptyStr(log.ErrorMessage),
		log.UserID, log.Username, log.TenantSlug, log.CredentialProvider,
		log.APIKeyMask, log.AccessKeyMask, log.SecretKeyMask, log.AuthType).
		Scan(&log.CreatedAt)
}

// nullTimePtr returns nil for the zero time so the insert stores NULL and
// defaults to NOW() instead of year 1.
func nullTimePtr(t time.Time) interface{} {
	if t.IsZero() {
		return nil
	}
	return &t
}

// AttachTaskIDByPhase stamps the task ID onto the most recent row of the
// given phase for a model. Used to backfill the generation submit trace once
// the provider returns the task ID, so generate and poll rows share it.
func (s *ServerCommunicationStore) AttachTaskIDByPhase(phase, taskID, modelName string) error {
	query := `UPDATE server_communications
		SET task_id = $1
		WHERE id = (
			SELECT id FROM server_communications
			WHERE phase = $2 AND task_id = '' AND model_name = $3
			ORDER BY created_at DESC
			LIMIT 1
		)`
	result, err := s.db.Exec(query, taskID, phase, modelName)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return fmt.Errorf("no %s trace to attach task %s", phase, taskID)
	}
	return nil
}

// GetByTaskIDAndPhase returns the newest trace of a task for one phase
// ("generate", "estimate" or "poll"), or nil when there is none.
func (s *ServerCommunicationStore) GetByTaskIDAndPhase(taskID, phase string) (*ServerCommunication, error) {
	log := &ServerCommunication{}
	err := s.db.QueryRow(
		`SELECT `+serverCommCols+` FROM server_communications
		 WHERE task_id = $1 AND phase = $2
		 ORDER BY created_at DESC LIMIT 1`,
		taskID, phase,
	).Scan(
		&log.ID, &log.TaskID, &log.ModelName, &log.Endpoint, &log.Method,
		&log.Phase, &log.PollCount, &log.StartedAt, &log.FinishedAt, &log.TotalDurationMs,
		&log.RequestBody, &log.ResponseBody,
		&log.StatusCode, &log.DurationMs, &log.ErrorMessage,
		&log.UserID, &log.Username, &log.TenantSlug, &log.CredentialProvider,
		&log.APIKeyMask, &log.AccessKeyMask, &log.SecretKeyMask, &log.AuthType,
		&log.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return log, nil
}

// GetByID returns one trace, or nil.
func (s *ServerCommunicationStore) GetByID(id string) (*ServerCommunication, error) {
	log := &ServerCommunication{}
	err := s.db.QueryRow(`SELECT `+serverCommCols+` FROM server_communications WHERE id = $1`, id).Scan(
		&log.ID, &log.TaskID, &log.ModelName, &log.Endpoint, &log.Method,
		&log.Phase, &log.PollCount, &log.StartedAt, &log.FinishedAt, &log.TotalDurationMs,
		&log.RequestBody, &log.ResponseBody,
		&log.StatusCode, &log.DurationMs, &log.ErrorMessage,
		&log.UserID, &log.Username, &log.TenantSlug, &log.CredentialProvider,
		&log.APIKeyMask, &log.AccessKeyMask, &log.SecretKeyMask, &log.AuthType,
		&log.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return log, nil
}

// ServerCommFilter holds optional filters for listing server communications.
// Status accepts "ok" (2xx) or "error" (0 or >= 400); empty lists every row.
// Dates are ISO days (YYYY-MM-DD) filtering created_at.
type ServerCommFilter struct {
	TaskID    string
	ModelName string
	Provider  string
	Status    string
	Username  string
	DateFrom  string
	DateTo    string
	Page      int
	Limit     int
}

// ServerCommListResponse holds paginated results.
type ServerCommListResponse struct {
	Logs       []ServerCommunication `json:"logs"`
	Total      int                   `json:"total"`
	Page       int                   `json:"page"`
	Limit      int                   `json:"limit"`
	TotalPages int                   `json:"total_pages"`
}

// serverCommListCols mirrors serverCommCols but trims the bodies: the list
// view never renders them (only the tiny estimate payload is parsed, for the
// cost column), while request/response TEXT can hold megabytes (base64
// images, full provider dumps). Fetching 20 full TOAST values per page made
// the paginated endpoint slow. Full bodies still come from GetByID.
const serverCommListCols = `id, task_id, model_name, endpoint, method,
	COALESCE(phase, '') AS phase,
	COALESCE(poll_count, 0) AS poll_count,
	COALESCE(started_at, '0001-01-01T00:00:00Z') AS started_at,
	COALESCE(finished_at, '0001-01-01T00:00:00Z') AS finished_at,
	COALESCE(total_duration_ms, 0) AS total_duration_ms,
	LEFT(COALESCE(request_body, ''), 4000) AS request_body,
	LEFT(COALESCE(response_body, ''), 4000) AS response_body,
	status_code, duration_ms,
	COALESCE(error_message, '') AS error_message,
	COALESCE(user_id, 0) AS user_id,
	COALESCE(username, '') AS username,
	COALESCE(tenant_slug, '') AS tenant_slug,
	COALESCE(credential_provider, '') AS credential_provider,
	COALESCE(api_key_mask, '') AS api_key_mask,
	COALESCE(access_key_mask, '') AS access_key_mask,
	COALESCE(secret_key_mask, '') AS secret_key_mask,
	COALESCE(auth_type, '') AS auth_type,
	created_at,
	(LENGTH(COALESCE(request_body, '')) > 4000) AS request_truncated,
	(LENGTH(COALESCE(response_body, '')) > 4000) AS response_truncated`

// List returns paginated traces.
func (s *ServerCommunicationStore) List(filter ServerCommFilter) (*ServerCommListResponse, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.Limit < 1 || filter.Limit > 100 {
		filter.Limit = 20
	}
	offset := (filter.Page - 1) * filter.Limit

	conditions := []string{}
	args := []interface{}{}
	addArg := func(cond string, value interface{}) {
		args = append(args, value)
		conditions = append(conditions, fmt.Sprintf(cond, len(args)))
	}
	if filter.TaskID != "" {
		addArg("task_id = $%d", filter.TaskID)
	}
	if filter.ModelName != "" {
		addArg("model_name = $%d", filter.ModelName)
	}
	if filter.Provider != "" {
		addArg("credential_provider = $%d", filter.Provider)
	}
	if filter.Username != "" {
		addArg("username ILIKE $%d", "%"+filter.Username+"%")
	}
	switch filter.Status {
	case "ok":
		conditions = append(conditions, "status_code BETWEEN 200 AND 299")
	case "error":
		conditions = append(conditions, "(status_code = 0 OR status_code >= 400)")
	}
	if filter.DateFrom != "" {
		addArg("created_at >= $%d::date", filter.DateFrom)
	}
	if filter.DateTo != "" {
		addArg("created_at < ($%d::date + INTERVAL '1 day')", filter.DateTo)
	}
	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}
	argIdx := len(args) + 1

	var total int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM server_communications"+where, args...).Scan(&total); err != nil {
		return nil, err
	}

	query := "SELECT " + serverCommListCols + " FROM server_communications" + where +
		" ORDER BY created_at DESC LIMIT $" + itoa(argIdx) + " OFFSET $" + itoa(argIdx+1)
	args = append(args, filter.Limit, offset)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []ServerCommunication
	for rows.Next() {
		var l ServerCommunication
		if err := rows.Scan(&l.ID, &l.TaskID, &l.ModelName, &l.Endpoint, &l.Method,
			&l.Phase, &l.PollCount, &l.StartedAt, &l.FinishedAt, &l.TotalDurationMs,
			&l.RequestBody, &l.ResponseBody,
			&l.StatusCode, &l.DurationMs, &l.ErrorMessage,
			&l.UserID, &l.Username, &l.TenantSlug, &l.CredentialProvider,
			&l.APIKeyMask, &l.AccessKeyMask, &l.SecretKeyMask, &l.AuthType,
			&l.CreatedAt, &l.RequestTruncated, &l.ResponseTruncated); err != nil {
			return nil, err
		}
		logs = append(logs, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	totalPages := (total + filter.Limit - 1) / filter.Limit
	if totalPages < 1 {
		totalPages = 1
	}
	return &ServerCommListResponse{
		Logs: logs, Total: total, Page: filter.Page, Limit: filter.Limit, TotalPages: totalPages,
	}, nil
}

// ─── Generated assets ───────────────────────────────────────────

// GeneratedAsset is a resource produced by a model (video, image...).
type GeneratedAsset struct {
	ID               string     `json:"id"`
	TaskID           string     `json:"task_id"`
	ModelName        string     `json:"model_name"`
	UserID           *int       `json:"user_id,omitempty"`
	EventID          string     `json:"event_id,omitempty"`
	ProgramID        string     `json:"program_id,omitempty"`
	PieceID          string     `json:"piece_id,omitempty"`
	PieceCode        string     `json:"piece_code,omitempty"`
	GenerationNumber int        `json:"generation_number"`
	OriginalURL      string     `json:"original_url"`
	LocalPath        string     `json:"local_path,omitempty"`
	Filename         string     `json:"filename,omitempty"`
	MimeType         string     `json:"mime_type,omitempty"`
	FileSize         int64      `json:"file_size"`
	Status           string     `json:"status"` // pending, confirmed, failed
	ConfirmedAt      *time.Time `json:"confirmed_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	DeletedAt        *time.Time `json:"deleted_at,omitempty"`
}

// GeneratedAssetStore persists generated assets in the tenant schema.
type GeneratedAssetStore struct {
	db *sql.DB
}

// NewGeneratedAssetStore builds the store over a tenant pool.
func NewGeneratedAssetStore(db *sql.DB) *GeneratedAssetStore {
	return &GeneratedAssetStore{db: db}
}

const genAssetCols = `id, task_id, COALESCE(model_name,'') AS model_name,
	user_id, COALESCE(event_id::text,'') AS event_id, COALESCE(program_id::text,'') AS program_id,
	COALESCE(piece_id::text,'') AS piece_id, COALESCE(piece_code,'') AS piece_code,
	COALESCE(generation_number,0) AS generation_number,
	original_url, COALESCE(local_path,'') AS local_path,
	COALESCE(filename,'') AS filename, COALESCE(mime_type,'') AS mime_type,
	COALESCE(file_size,0) AS file_size, status,
	confirmed_at, created_at, updated_at, deleted_at`

func scanAsset(a *GeneratedAsset, sc interface {
	Scan(dest ...interface{}) error
}) error {
	return sc.Scan(
		&a.ID, &a.TaskID, &a.ModelName,
		&a.UserID, &a.EventID, &a.ProgramID, &a.PieceID, &a.PieceCode, &a.GenerationNumber,
		&a.OriginalURL, &a.LocalPath,
		&a.Filename, &a.MimeType, &a.FileSize, &a.Status,
		&a.ConfirmedAt, &a.CreatedAt, &a.UpdatedAt, &a.DeletedAt,
	)
}

// Create inserts a new generated asset (status: pending).
func (s *GeneratedAssetStore) Create(a *GeneratedAsset) error {
	query := `INSERT INTO generated_assets (task_id, model_name, user_id, event_id, program_id, piece_id, piece_code, generation_number, original_url, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, created_at, updated_at`
	return s.db.QueryRow(query,
		a.TaskID, a.ModelName, a.UserID,
		nullIfEmptyStr(a.EventID), nullIfEmptyStr(a.ProgramID), nullIfEmptyStr(a.PieceID),
		nullIfEmptyStr(a.PieceCode), a.GenerationNumber,
		a.OriginalURL, a.Status,
	).Scan(&a.ID, &a.CreatedAt, &a.UpdatedAt)
}

// ListByPiece returns the assets of a piece, ordered by created_at DESC.
func (s *GeneratedAssetStore) ListByPiece(pieceID string) ([]GeneratedAsset, error) {
	rows, err := s.db.Query(`SELECT `+genAssetCols+` FROM generated_assets
		WHERE deleted_at IS NULL AND piece_id = $1 ORDER BY created_at DESC`, pieceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var assets []GeneratedAsset
	for rows.Next() {
		var a GeneratedAsset
		if err := scanAsset(&a, rows); err != nil {
			return nil, err
		}
		assets = append(assets, a)
	}
	return assets, rows.Err()
}

// ListPendingByTask returns pending assets of a task.
func (s *GeneratedAssetStore) ListPendingByTask(taskID string) ([]GeneratedAsset, error) {
	rows, err := s.db.Query(`SELECT `+genAssetCols+` FROM generated_assets
		WHERE deleted_at IS NULL AND task_id = $1 AND status = 'pending' ORDER BY created_at DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var assets []GeneratedAsset
	for rows.Next() {
		var a GeneratedAsset
		if err := scanAsset(&a, rows); err != nil {
			return nil, err
		}
		assets = append(assets, a)
	}
	return assets, rows.Err()
}

// Confirm marks an asset confirmed with its local path.
func (s *GeneratedAssetStore) Confirm(id, localPath, filename, mimeType string, fileSize int64) error {
	query := `UPDATE generated_assets
		SET status = 'confirmed', local_path = $1, filename = $2, mime_type = $3, file_size = $4, confirmed_at = NOW(), updated_at = NOW()
		WHERE id = $5 AND deleted_at IS NULL`
	result, err := s.db.Exec(query, localPath, filename, mimeType, fileSize, id)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return fmt.Errorf("generated asset not found")
	}
	return nil
}

// Fail marks an asset as failed.
func (s *GeneratedAssetStore) Fail(id string) error {
	_, err := s.db.Exec(`UPDATE generated_assets SET status = 'failed', updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL`, id)
	return err
}

// ─── Model assets (BytePlus gallery sync) ───────────────────────

// ModelAsset represents a file synced with a model's asset library.
// Gallery models reference assets as asset://<id>; others use the CDN URL.
type ModelAsset struct {
	ID           string    `json:"id"`
	ModelID      string    `json:"model_id"`
	FileID       string    `json:"file_id"`
	AssetID      string    `json:"asset_id"`
	AssetGroupID string    `json:"asset_group_id"`
	Status       string    `json:"status"` // "syncing", "active", "failed"
	ErrorMessage string    `json:"error_message,omitempty"`
	AssetURL     string    `json:"asset_url,omitempty"`
	AssetType    string    `json:"asset_type,omitempty"`
	ReferenceURI string    `json:"reference_uri,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ModelSyncSummary aggregates model_assets per model.
type ModelSyncSummary struct {
	ModelID  string     `json:"model_id"`
	Total    int        `json:"total"`
	Active   int        `json:"active"`
	Failed   int        `json:"failed"`
	Syncing  int        `json:"syncing"`
	LastSync *time.Time `json:"last_sync,omitempty"`
}

const modelAssetCols = `id, model_id, file_id, asset_id, asset_group_id, status,
	COALESCE(error_message,'') AS error_message, COALESCE(asset_url,'') AS asset_url,
	COALESCE(asset_type,'') AS asset_type, COALESCE(reference_uri,'') AS reference_uri,
	created_at, updated_at`

// AssetSyncStore persists the model↔asset sync mappings.
type AssetSyncStore struct {
	db *sql.DB
}

// NewAssetSyncStore builds the store over a tenant pool.
func NewAssetSyncStore(db *sql.DB) *AssetSyncStore {
	return &AssetSyncStore{db: db}
}

// Create inserts a sync record.
func (s *AssetSyncStore) Create(ma *ModelAsset) error {
	if ma.ID == "" {
		ma.ID = uuid.New().String()
	}
	query := `INSERT INTO model_assets (id, model_id, file_id, asset_id, asset_group_id, status, error_message, asset_type)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING created_at, updated_at`
	return s.db.QueryRow(query, ma.ID, ma.ModelID, ma.FileID, ma.AssetID,
		ma.AssetGroupID, ma.Status, nullIfEmptyStr(ma.ErrorMessage), ma.AssetType).
		Scan(&ma.CreatedAt, &ma.UpdatedAt)
}

// GetByID returns one sync record, or nil.
func (s *AssetSyncStore) GetByID(id string) (*ModelAsset, error) {
	ma := &ModelAsset{}
	err := s.db.QueryRow(`SELECT `+modelAssetCols+` FROM model_assets WHERE id = $1`, id).
		Scan(&ma.ID, &ma.ModelID, &ma.FileID, &ma.AssetID, &ma.AssetGroupID, &ma.Status,
			&ma.ErrorMessage, &ma.AssetURL, &ma.AssetType, &ma.ReferenceURI, &ma.CreatedAt, &ma.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return ma, nil
}

// GetByModelAndFile returns the latest sync record for a model+file pair.
func (s *AssetSyncStore) GetByModelAndFile(modelID, fileID string) (*ModelAsset, error) {
	ma := &ModelAsset{}
	err := s.db.QueryRow(`SELECT `+modelAssetCols+` FROM model_assets
		WHERE model_id = $1 AND file_id = $2 ORDER BY created_at DESC LIMIT 1`, modelID, fileID).
		Scan(&ma.ID, &ma.ModelID, &ma.FileID, &ma.AssetID, &ma.AssetGroupID, &ma.Status,
			&ma.ErrorMessage, &ma.AssetURL, &ma.AssetType, &ma.ReferenceURI, &ma.CreatedAt, &ma.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return ma, nil
}

// ListByModel returns all sync records of a model.
func (s *AssetSyncStore) ListByModel(modelID string) ([]ModelAsset, error) {
	rows, err := s.db.Query(`SELECT `+modelAssetCols+` FROM model_assets
		WHERE model_id = $1 ORDER BY created_at DESC`, modelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var assets []ModelAsset
	for rows.Next() {
		var ma ModelAsset
		if err := rows.Scan(&ma.ID, &ma.ModelID, &ma.FileID, &ma.AssetID, &ma.AssetGroupID, &ma.Status,
			&ma.ErrorMessage, &ma.AssetURL, &ma.AssetType, &ma.ReferenceURI, &ma.CreatedAt, &ma.UpdatedAt); err != nil {
			return nil, err
		}
		assets = append(assets, ma)
	}
	return assets, rows.Err()
}

// UpdateStatus persists the final sync result.
func (s *AssetSyncStore) UpdateStatus(id, status, errorMessage, assetID, assetURL, assetType, referenceURI string) error {
	_, err := s.db.Exec(`UPDATE model_assets SET status = $1, error_message = $2, asset_id = $3,
		asset_url = $4, asset_type = $5, reference_uri = $6, updated_at = NOW() WHERE id = $7`,
		status, nullIfEmptyStr(errorMessage), assetID, assetURL, assetType, referenceURI, id)
	return err
}

// GetByFileIDs returns active sync records for the given file IDs, grouped by file.
func (s *AssetSyncStore) GetByFileIDs(fileIDs []string) (map[string][]ModelAsset, error) {
	result := make(map[string][]ModelAsset)
	if len(fileIDs) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(fileIDs))
	args := make([]interface{}, len(fileIDs))
	for i, id := range fileIDs {
		args[i] = id
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	query := fmt.Sprintf(`SELECT %s FROM model_assets WHERE file_id IN (%s) AND status = 'active' ORDER BY created_at DESC`,
		modelAssetCols, strings.Join(placeholders, ","))

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var ma ModelAsset
		if err := rows.Scan(&ma.ID, &ma.ModelID, &ma.FileID, &ma.AssetID, &ma.AssetGroupID, &ma.Status,
			&ma.ErrorMessage, &ma.AssetURL, &ma.AssetType, &ma.ReferenceURI, &ma.CreatedAt, &ma.UpdatedAt); err != nil {
			return nil, err
		}
		result[ma.FileID] = append(result[ma.FileID], ma)
	}
	return result, rows.Err()
}

// ListModelSummaries aggregates sync records per model.
func (s *AssetSyncStore) ListModelSummaries() ([]ModelSyncSummary, error) {
	rows, err := s.db.Query(`SELECT model_id, COUNT(*) AS total,
			COUNT(*) FILTER (WHERE status = 'active') AS active,
			COUNT(*) FILTER (WHERE status = 'failed') AS failed,
			COUNT(*) FILTER (WHERE status = 'syncing') AS syncing,
			MAX(updated_at) AS last_sync
		FROM model_assets GROUP BY model_id ORDER BY last_sync DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var summaries []ModelSyncSummary
	for rows.Next() {
		var m ModelSyncSummary
		if err := rows.Scan(&m.ModelID, &m.Total, &m.Active, &m.Failed, &m.Syncing, &m.LastSync); err != nil {
			return nil, err
		}
		summaries = append(summaries, m)
	}
	return summaries, rows.Err()
}

// ListRecentErrors returns the last failed sync attempts for a file in a model.
func (s *AssetSyncStore) ListRecentErrors(modelID, fileID string, limit int) ([]ModelAsset, error) {
	rows, err := s.db.Query(`SELECT `+modelAssetCols+` FROM model_assets
		WHERE model_id = $1 AND file_id = $2 AND status = 'failed'
		ORDER BY created_at DESC LIMIT $3`, modelID, fileID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ModelAsset
	for rows.Next() {
		var ma ModelAsset
		if err := rows.Scan(&ma.ID, &ma.ModelID, &ma.FileID, &ma.AssetID, &ma.AssetGroupID, &ma.Status,
			&ma.ErrorMessage, &ma.AssetURL, &ma.AssetType, &ma.ReferenceURI, &ma.CreatedAt, &ma.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, ma)
	}
	return out, rows.Err()
}
