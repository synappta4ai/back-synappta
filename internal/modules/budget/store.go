// Package budget implements USD budgets for projects and users.
//
// A budget has no stored balance: balance = amount + overspend + sum(movements).
// Movements are append-only (only real_usd is corrected by the cost backfill).
package budget

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MinRemainingUSD is the minimum balance that must remain after a debit.
const MinRemainingUSD = 3.0

var (
	ErrNotFound = errors.New("budget not found")
	ErrBlocked  = errors.New("budget blocked")
)

var errActiveOwnerExists = errors.New("el dueño ya tiene un presupuesto activo")

// querier is the common subset of *sql.DB and *sql.Tx.
type querier interface {
	QueryRow(query string, args ...interface{}) *sql.Row
}

// ownerHasOtherActive reports whether the owner already has another active budget.
func ownerHasOtherActive(q querier, ownerType, ownerID, excludeID string) (bool, error) {
	if ownerType == "" || ownerID == "" {
		return false, nil
	}
	var exists bool
	err := q.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM budgets WHERE owner_type = $1 AND owner_id = $2
		AND active = TRUE AND ($3 = '' OR id::text <> $3))`, ownerType, ownerID, excludeID).Scan(&exists)
	return exists, err
}

func isActiveOwnerDup(err error) bool {
	return err != nil && strings.Contains(err.Error(), "idx_budgets_active_owner")
}

// Budget is one allocation row plus computed balance fields.
type Budget struct {
	ID                string     `json:"id"`
	OwnerType         string     `json:"owner_type"`
	OwnerID           string     `json:"owner_id"`
	OwnerName         string     `json:"owner_name"`
	AmountUSD         float64    `json:"amount_usd"`
	Currency          string     `json:"currency"`
	Transferable      bool       `json:"transferable"`
	OverspendEnabled  bool       `json:"overspend_enabled"`
	OverspendCapPct   float64    `json:"overspend_cap_pct"`
	ExpiresAt         *time.Time `json:"expires_at"`
	AppliesToVideo    bool       `json:"applies_to_video"`
	AppliesToImage    bool       `json:"applies_to_image"`
	Active            bool       `json:"active"`
	CreatedBy         int64      `json:"created_by"`
	CreatorEmail      string     `json:"creator_email,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedBy         int64      `json:"updated_by"`
	UpdatedAt         time.Time  `json:"updated_at"`
	OverspendUSD      float64    `json:"overspend_usd"`
	CapUSD            float64    `json:"cap_usd"`
	SpentUSD          float64    `json:"spent_usd"`
	BalanceUSD        float64    `json:"balance_usd"`
}

func (b *Budget) computeBalance(spent float64) {
	b.OverspendUSD = 0
	if b.OverspendEnabled && b.OverspendCapPct > 0 {
		b.OverspendUSD = b.AmountUSD * b.OverspendCapPct / 100
	}
	b.CapUSD = b.AmountUSD + b.OverspendUSD
	// spent = sum of consumption movements (negative sums = credits).
	b.SpentUSD = spent
	b.BalanceUSD = b.CapUSD + spent
}

// Movement is one history row. AmountUSD is signed: positive = balance in,
// negative = balance out (debit/capture/transfer_out/adjustment negative).
type Movement struct {
	ID               string    `json:"id"`
	BudgetID         string    `json:"budget_id"`
	Kind             string    `json:"kind"`
	AmountUSD        float64   `json:"amount_usd"`
	EstimatedUSD     float64   `json:"estimated_usd"`
	RealUSD          float64   `json:"real_usd"`
	ActorUserID      int64     `json:"actor_user_id"`
	ActorUserName    string    `json:"actor_user_name"`
	ProjectID        string    `json:"project_id,omitempty"`
	ProjectName      string    `json:"project_name,omitempty"`
	TaskID           string    `json:"task_id,omitempty"`
	GenerationLogID  string    `json:"generation_log_id,omitempty"`
	RelatedBudgetID  string    `json:"related_budget_id,omitempty"`
	Reason           string    `json:"reason"`
	BalanceAfter     float64   `json:"balance_after"`
	CreatedAt        time.Time `json:"created_at"`
}

// Charge is one generation charge row.
type Charge struct {
	ID              string    `json:"id"`
	BudgetID        string    `json:"budget_id"`
	ProjectID       string    `json:"project_id,omitempty"`
	GenerationLogID string    `json:"generation_log_id,omitempty"`
	TaskID          string    `json:"task_id"`
	Modality        string    `json:"modality"`
	EstimatedUSD    float64   `json:"estimated_usd"`
	RealUSD         float64   `json:"real_usd"`
	ChargedUSD      float64   `json:"charged_usd"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// AlertRule is a threshold alert configuration.
type AlertRule struct {
	ID           string  `json:"id"`
	BudgetID     string  `json:"budget_id"`
	ThresholdPct float64 `json:"threshold_pct"`
	Channel      string  `json:"channel"`
}

// CreateRequest is the create payload.
type CreateRequest struct {
	OwnerType         string     `json:"owner_type"`
	OwnerID           string     `json:"owner_id"`
	AmountUSD         float64    `json:"amount_usd"`
	Transferable      *bool      `json:"transferable"`
	OverspendEnabled  *bool      `json:"overspend_enabled"`
	OverspendCapPct   *float64   `json:"overspend_cap_pct"`
	ExpiresAt         *time.Time `json:"expires_at"`
	AppliesToVideo    *bool      `json:"applies_to_video"`
	AppliesToImage    *bool      `json:"applies_to_image"`
}

// UpdateRequest is the patch payload.
type UpdateRequest struct {
	OwnerType         *string    `json:"owner_type"`
	OwnerID           *string    `json:"owner_id"`
	AmountUSD         *float64   `json:"amount_usd"`
	Transferable      *bool      `json:"transferable"`
	OverspendEnabled  *bool      `json:"overspend_enabled"`
	OverspendCapPct   *float64   `json:"overspend_cap_pct"`
	ExpiresAt         *time.Time `json:"expires_at"`
	ClearExpiry       bool       `json:"clear_expiry"`
	AppliesToVideo    *bool      `json:"applies_to_video"`
	AppliesToImage    *bool      `json:"applies_to_image"`
	Active            *bool      `json:"active"`
	Reason            string     `json:"reason"`
}

// Store persists budgets in the tenant schema.
type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store { return &Store{db: db} }

const budgetCols = `b.id, COALESCE(b.owner_type,'') AS owner_type, COALESCE(b.owner_id,'') AS owner_id,
	COALESCE(CASE WHEN b.owner_type = 'project' THEN ev.name WHEN b.owner_type = 'user' THEN u.name || ' ' || u.surname ELSE '' END, '') AS owner_name,
	b.amount_usd, b.currency, b.transferable, b.overspend_enabled, b.overspend_cap_pct,
	b.expires_at, b.applies_to_video, b.applies_to_image, b.active,
	b.created_by, COALESCE(cu.email,'') AS creator_email, b.created_at, b.updated_by, b.updated_at,
	COALESCE((SELECT SUM(m.amount_usd) FROM budget_movements m WHERE m.budget_id = b.id), 0) AS spent_sum`

const budgetFrom = `FROM budgets b
	LEFT JOIN events ev ON b.owner_type = 'project' AND ev.id::text = b.owner_id
	LEFT JOIN users u ON b.owner_type = 'user' AND u.id::text = b.owner_id
	LEFT JOIN users cu ON cu.id = b.created_by`

func scanBudget(sc interface{ Scan(dest ...interface{}) error }, b *Budget) error {
	var spent float64
	if err := sc.Scan(
		&b.ID, &b.OwnerType, &b.OwnerID, &b.OwnerName,
		&b.AmountUSD, &b.Currency, &b.Transferable, &b.OverspendEnabled, &b.OverspendCapPct,
		&b.ExpiresAt, &b.AppliesToVideo, &b.AppliesToImage, &b.Active,
		&b.CreatedBy, &b.CreatorEmail, &b.CreatedAt, &b.UpdatedBy, &b.UpdatedAt, &spent,
	); err != nil {
		return err
	}
	b.computeBalance(spent)
	return nil
}

type rowQuerier interface {
	QueryRow(query string, args ...interface{}) *sql.Row
	Query(query string, args ...interface{}) (*sql.Rows, error)
	Exec(query string, args ...interface{}) (sql.Result, error)
}

// Create inserts a budget and its initial allocation movement (when owned).
func (s *Store) Create(req *CreateRequest, actorID int64) (*Budget, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id, err := s.createInTx(tx, req, actorID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetByID(id)
}

// CreateInTx creates a budget inside the caller's transaction (project creation).
func (s *Store) CreateInTx(tx *sql.Tx, req *CreateRequest, actorID int64) (string, error) {
	return s.createInTx(tx, req, actorID)
}

func (s *Store) createInTx(tx *sql.Tx, req *CreateRequest, actorID int64) (string, error) {
	ownerType := strings.TrimSpace(req.OwnerType)
	ownerID := strings.TrimSpace(req.OwnerID)
	if (ownerType == "") != (ownerID == "") {
		return "", fmt.Errorf("owner_type and owner_id must be provided together")
	}
	if ownerType != "" && ownerType != "project" && ownerType != "user" {
		return "", fmt.Errorf("owner_type must be project, user or empty (unassigned)")
	}
	if req.AmountUSD <= 0 {
		return "", fmt.Errorf("amount_usd must be greater than 0")
	}
	if ownerType != "" {
		dup, err := ownerHasOtherActive(tx, ownerType, ownerID, "")
		if err != nil {
			return "", err
		}
		if dup {
			return "", errActiveOwnerExists
		}
	}
	transferable := true
	if req.Transferable != nil {
		transferable = *req.Transferable
	}
	overEnabled := false
	if req.OverspendEnabled != nil {
		overEnabled = *req.OverspendEnabled
	}
	overPct := 0.0
	if req.OverspendCapPct != nil {
		overPct = *req.OverspendCapPct
	}
	if overPct < 0 || overPct > 100 {
		return "", fmt.Errorf("overspend_cap_pct out of range (0-100)")
	}
	video, image := true, true
	if req.AppliesToVideo != nil {
		video = *req.AppliesToVideo
	}
	if req.AppliesToImage != nil {
		image = *req.AppliesToImage
	}
	if !video && !image {
		return "", fmt.Errorf("at least one modality (video or image) must be enabled")
	}
	id := uuid.New().String()
	var ownerT, ownerI interface{}
	if ownerType != "" {
		ownerT, ownerI = ownerType, ownerID
	}
	_, err := tx.Exec(`INSERT INTO budgets
		(id, owner_type, owner_id, amount_usd, transferable, overspend_enabled, overspend_cap_pct,
		 expires_at, applies_to_video, applies_to_image, active, created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,TRUE,$11,$11)`,
		id, ownerT, ownerI, req.AmountUSD, transferable, overEnabled, overPct,
		req.ExpiresAt, video, image, actorID)
	if err != nil {
		if isActiveOwnerDup(err) {
			return "", errActiveOwnerExists
		}
		return "", err
	}
	if ownerType != "" {
		// Registro de la asignación inicial en el historial.
		if _, err = tx.Exec(`INSERT INTO budget_movements
			(budget_id, kind, amount_usd, actor_user_id, reason) VALUES ($1,'adjustment',0,$2,'creación del presupuesto')`,
			id, actorID); err != nil {
			return "", err
		}
	}
	return id, nil
}

// GetByID returns one budget with computed balance.
func (s *Store) GetByID(id string) (*Budget, error) {
	b := &Budget{}
	err := scanBudget(s.db.QueryRow(`SELECT `+budgetCols+` `+budgetFrom+` WHERE b.id = $1`, id), b)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return b, err
}

// List returns budgets filtered by owner type, active flag and owner id.
func (s *Store) List(ownerType, ownerID, active string) ([]Budget, error) {
	where := "WHERE 1=1"
	args := []interface{}{}
	idx := 1
	if ownerType != "" {
		where += fmt.Sprintf(" AND b.owner_type = $%d", idx)
		args = append(args, ownerType)
		idx++
	}
	if ownerID != "" {
		where += fmt.Sprintf(" AND b.owner_id = $%d", idx)
		args = append(args, ownerID)
		idx++
	}
	if active == "true" {
		where += " AND b.active = TRUE"
	} else if active == "false" {
		where += " AND b.active = FALSE"
	}
	rows, err := s.db.Query(`SELECT `+budgetCols+` `+budgetFrom+` `+where+` ORDER BY b.created_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Budget
	for rows.Next() {
		var b Budget
		if err := scanBudget(rows, &b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if out == nil {
		out = []Budget{}
	}
	return out, rows.Err()
}

// DeactivateProjectBudgets deactivates the active budgets owned by a project
// (used when the project is deleted). History is preserved.
func (s *Store) DeactivateProjectBudgets(projectID string, actorID int64, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id FROM budgets WHERE owner_type = 'project' AND owner_id = $1 AND active = TRUE FOR UPDATE`, projectID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(reason) == "" {
		reason = "proyecto eliminado"
	}
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE budgets SET active = FALSE, updated_by = $2, updated_at = NOW() WHERE id = $1`, id, actorID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO budget_movements (budget_id, kind, amount_usd, actor_user_id, reason)
			VALUES ($1,'adjustment',0,$2,$3)`, id, actorID, reason); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListByProject returns the budgets of a project. createdBy != 0 restricts the
// list to budgets created by that user (non-admin creator).
func (s *Store) ListByProject(projectID string, createdBy int64) ([]Budget, error) {
	rows, err := s.db.Query(`SELECT `+budgetCols+` `+budgetFrom+
		` WHERE b.owner_type = 'project' AND b.owner_id = $1 AND ($2 = 0 OR b.created_by = $2)
		ORDER BY b.created_at DESC`, projectID, createdBy)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Budget
	for rows.Next() {
		var b Budget
		if err := scanBudget(rows, &b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if out == nil {
		out = []Budget{}
	}
	return out, rows.Err()
}

// ListCreatedBy returns budgets created by actorID (for the creator's expiry UI).
func (s *Store) ListCreatedBy(actorID int64) ([]Budget, error) {
	rows, err := s.db.Query(`SELECT `+budgetCols+` `+budgetFrom+` WHERE b.created_by = $1 ORDER BY b.created_at DESC`, actorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Budget
	for rows.Next() {
		var b Budget
		if err := scanBudget(rows, &b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if out == nil {
		out = []Budget{}
	}
	return out, rows.Err()
}

// ListAvailable returns active budgets with no owner (for project creation).
func (s *Store) ListAvailable() ([]Budget, error) {
	rows, err := s.db.Query(`SELECT ` + budgetCols + ` ` + budgetFrom +
		` WHERE b.active = TRUE AND b.owner_type IS NULL ORDER BY b.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Budget
	for rows.Next() {
		var b Budget
		if err := scanBudget(rows, &b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if out == nil {
		out = []Budget{}
	}
	return out, rows.Err()
}

// AssignOwner assigns an unassigned budget to a project or user, once.
// Returns nil if the budget already has an owner.
func (s *Store) AssignOwner(id, ownerType, ownerID string) error {
	return assignOwner(s.db, id, ownerType, ownerID)
}

// AssignOwnerTx assigns an unassigned budget inside the caller's transaction.
func (s *Store) AssignOwnerTx(tx *sql.Tx, id, ownerType, ownerID string) error {
	return assignOwner(tx, id, ownerType, ownerID)
}

type execQuerier interface {
	querier
	Exec(query string, args ...interface{}) (sql.Result, error)
}

func assignOwner(q execQuerier, id, ownerType, ownerID string) error {
	dup, err := ownerHasOtherActive(q, ownerType, ownerID, "")
	if err != nil {
		return err
	}
	if dup {
		return errActiveOwnerExists
	}
	res, err := q.Exec(`UPDATE budgets SET owner_type = $2, owner_id = $3, updated_at = NOW(),
		updated_by = 0 WHERE id = $1 AND owner_type IS NULL AND active = TRUE`, id, ownerType, ownerID)
	if err != nil {
		if isActiveOwnerDup(err) {
			return errActiveOwnerExists
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("budget is not available for assignment")
	}
	return nil
}

// Update applies editable fields. Type/owner can only be filled when unassigned.
func (s *Store) Update(id string, req *UpdateRequest, actorID int64, allowCreatorOnly bool) (*Budget, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var b Budget
	var spent float64
	err = tx.QueryRow(`SELECT `+budgetCols+` `+budgetFrom+` WHERE b.id = $1 FOR UPDATE OF b`, id).Scan(
		&b.ID, &b.OwnerType, &b.OwnerID, &b.OwnerName,
		&b.AmountUSD, &b.Currency, &b.Transferable, &b.OverspendEnabled, &b.OverspendCapPct,
		&b.ExpiresAt, &b.AppliesToVideo, &b.AppliesToImage, &b.Active,
		&b.CreatedBy, &b.CreatorEmail, &b.CreatedAt, &b.UpdatedBy, &b.UpdatedAt, &spent)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b.computeBalance(spent)

	onlyExpiry := allowCreatorOnly
	if onlyExpiry {
		// El creador solo puede cambiar o quitar el vencimiento.
		if req.AmountUSD != nil || req.Transferable != nil || req.OverspendEnabled != nil ||
			req.OverspendCapPct != nil || req.AppliesToVideo != nil || req.AppliesToImage != nil ||
			req.Active != nil || req.OwnerType != nil || req.OwnerID != nil {
			return nil, fmt.Errorf("only the budget creator or an admin can change these fields")
		}
	}

	// Owner assignment (only once, only while unassigned).
	newOwnerType, newOwnerID := b.OwnerType, b.OwnerID
	if req.OwnerType != nil || req.OwnerID != nil {
		if b.OwnerType != "" {
			return nil, fmt.Errorf("owner_type and owner_id cannot change once assigned")
		}
		ot := ""
		if req.OwnerType != nil {
			ot = strings.TrimSpace(*req.OwnerType)
		}
		oi := ""
		if req.OwnerID != nil {
			oi = strings.TrimSpace(*req.OwnerID)
		}
		if (ot == "") != (oi == "") || (ot != "project" && ot != "user") {
			return nil, fmt.Errorf("owner_type must be project or user, with owner_id")
		}
		newOwnerType, newOwnerID = ot, oi
	}

	amount := b.AmountUSD
	if req.AmountUSD != nil {
		if *req.AmountUSD <= 0 {
			return nil, fmt.Errorf("amount_usd must be greater than 0")
		}
		amount = *req.AmountUSD
	}
	overEnabled := b.OverspendEnabled
	if req.OverspendEnabled != nil {
		overEnabled = *req.OverspendEnabled
	}
	overPct := b.OverspendCapPct
	if req.OverspendCapPct != nil {
		if *req.OverspendCapPct < 0 || *req.OverspendCapPct > 100 {
			return nil, fmt.Errorf("overspend_cap_pct out of range (0-100)")
		}
		overPct = *req.OverspendCapPct
	}
	// El nuevo tope (monto + sobregiro) debe quedar por encima del saldo disponible actual.
	if req.AmountUSD != nil || req.OverspendEnabled != nil || req.OverspendCapPct != nil {
		newOver := 0.0
		if overEnabled {
			newOver = amount * overPct / 100
		}
		newCap := amount + newOver
		available := b.CapUSD + spent
		if newCap <= available {
			return nil, fmt.Errorf("new amount + overspend (%.2f) must be above available balance (%.2f)", newCap, available)
		}
	}
	video, image := b.AppliesToVideo, b.AppliesToImage
	if req.AppliesToVideo != nil {
		video = *req.AppliesToVideo
	}
	if req.AppliesToImage != nil {
		image = *req.AppliesToImage
	}
	if !video && !image {
		return nil, fmt.Errorf("at least one modality (video or image) must be enabled")
	}
	transferable := b.Transferable
	if req.Transferable != nil {
		transferable = *req.Transferable
	}
	active := b.Active
	if req.Active != nil {
		active = *req.Active
	}
	expires := b.ExpiresAt
	if req.ClearExpiry {
		expires = nil
	} else if req.ExpiresAt != nil {
		expires = req.ExpiresAt
	}
	// Un dueño solo puede tener un presupuesto activo a la vez.
	if newOwnerType != "" && active {
		dup, err := ownerHasOtherActive(tx, newOwnerType, newOwnerID, id)
		if err != nil {
			return nil, err
		}
		if dup {
			return nil, errActiveOwnerExists
		}
	}

	var ownerT, ownerI interface{}
	if newOwnerType != "" {
		ownerT, ownerI = newOwnerType, newOwnerID
	}
	_, err = tx.Exec(`UPDATE budgets SET
		owner_type = $2, owner_id = $3, amount_usd = $4, transferable = $5,
		overspend_enabled = $6, overspend_cap_pct = $7, expires_at = $8,
		applies_to_video = $9, applies_to_image = $10, active = $11,
		updated_by = $12, updated_at = NOW()
		WHERE id = $1`,
		id, ownerT, ownerI, amount, transferable, overEnabled, overPct, expires,
		video, image, active, actorID)
	if err != nil {
		if isActiveOwnerDup(err) {
			return nil, errActiveOwnerExists
		}
		return nil, err
	}
	// Todo cambio de configuración queda auditado con actor y motivo, aunque
	// la petición no traiga motivo. Los campos sin cambio no generan fila.
	changes := configChanges(&b, newOwnerType, newOwnerID, amount, overEnabled, overPct, video, image, transferable, active, expires)
	if len(changes) > 0 {
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			reason = "cambio de configuración: " + strings.Join(changes, ", ")
		}
		_, err = tx.Exec(`INSERT INTO budget_movements
			(budget_id, kind, amount_usd, actor_user_id, reason) VALUES ($1,'adjustment',0,$2,$3)`,
			id, actorID, reason)
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetByID(id)
}

// configChanges lists the configuration fields that differ from the current
// row, for the audit trail.
func configChanges(b *Budget, ownerType, ownerID string, amount float64, overEnabled bool, overPct float64, video, image, transferable, active bool, expires *time.Time) []string {
	var out []string
	if ownerType != b.OwnerType || ownerID != b.OwnerID {
		out = append(out, "asignación de dueño")
	}
	if amount != b.AmountUSD {
		out = append(out, "monto")
	}
	if overEnabled != b.OverspendEnabled {
		out = append(out, "sobregiro")
	}
	if overPct != b.OverspendCapPct {
		out = append(out, "porcentaje de sobregiro")
	}
	if video != b.AppliesToVideo || image != b.AppliesToImage {
		out = append(out, "modalidades")
	}
	if transferable != b.Transferable {
		out = append(out, "transferible")
	}
	if active != b.Active {
		out = append(out, "estado")
	}
	if !sameTime(expires, b.ExpiresAt) {
		out = append(out, "vencimiento")
	}
	return out
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// Allocate adds balance to a budget (recarga): movement allocation (+amount).
// amount_usd stays as the overspend base; the balance comes from movements.
func (s *Store) Allocate(id string, amount float64, actorID int64, reason string) error {
	if amount <= 0 {
		return fmt.Errorf("amount must be greater than 0")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT id FROM budgets WHERE id = $1 FOR UPDATE`, id); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO budget_movements (budget_id, kind, amount_usd, actor_user_id, reason)
		VALUES ($1,'allocation',$2,$3,$4)`, id, amount, actorID, firstNonEmpty(reason, "recarga"))
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE budgets SET updated_by = $2, updated_at = NOW() WHERE id = $1`, id, actorID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Transfer moves balance between two budgets. Both must be transferable.
func (s *Store) Transfer(fromID, toID string, amount float64, actorID int64, reason string) error {
	if amount <= 0 {
		return fmt.Errorf("amount must be greater than 0")
	}
	if fromID == toID {
		return fmt.Errorf("cannot transfer to the same budget")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var fromT, toT, fromActive, toActive bool
	var fromDesc, toDesc string
	if err := tx.QueryRow(`SELECT transferable, active, COALESCE(owner_type || ':' || owner_id, 'sin dueño') FROM budgets WHERE id = $1 FOR UPDATE`, fromID).Scan(&fromT, &fromActive, &fromDesc); err != nil {
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		return err
	}
	if err := tx.QueryRow(`SELECT transferable, active, COALESCE(owner_type || ':' || owner_id, 'sin dueño') FROM budgets WHERE id = $1 FOR UPDATE`, toID).Scan(&toT, &toActive, &toDesc); err != nil {
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		return err
	}
	if !fromT || !toT {
		return fmt.Errorf("both budgets must be transferable")
	}
	if !fromActive || !toActive {
		return fmt.Errorf("both budgets must be active to transfer")
	}
	var spentFrom float64
	_ = tx.QueryRow(`SELECT COALESCE(SUM(amount_usd),0) FROM budget_movements WHERE budget_id = $1`, fromID).Scan(&spentFrom)
	var a, pct float64
	var en bool
	if err := tx.QueryRow(`SELECT amount_usd, overspend_enabled, overspend_cap_pct FROM budgets WHERE id = $1`, fromID).Scan(&a, &en, &pct); err != nil {
		return err
	}
	cap := a
	if en {
		cap += a * pct / 100
	}
	if cap+spentFrom-amount < MinRemainingUSD {
		return fmt.Errorf("insufficient balance: at least $%.2f must remain", MinRemainingUSD)
	}
	relOut, relIn := toID, fromID
	if _, err := tx.Exec(`INSERT INTO budget_movements (budget_id, kind, amount_usd, actor_user_id, related_budget_id, reason)
		VALUES ($1,'transfer_out',$2,$3,$4,$5)`, fromID, -amount, actorID, relOut, firstNonEmpty(reason, "transferencia")); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO budget_movements (budget_id, kind, amount_usd, actor_user_id, related_budget_id, reason)
		VALUES ($1,'transfer_in',$2,$3,$4,$5)`, toID, amount, actorID, relIn, firstNonEmpty(reason, "transferencia")); err != nil {
		return err
	}
	return tx.Commit()
}

// Adjust adds an audited adjustment movement with a signed amount.
func (s *Store) Adjust(id string, amount float64, actorID int64, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return fmt.Errorf("reason is required for adjustments")
	}
	if amount == 0 {
		return fmt.Errorf("amount must be non-zero")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT id FROM budgets WHERE id = $1 FOR UPDATE`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO budget_movements (budget_id, kind, amount_usd, actor_user_id, reason)
		VALUES ($1,'adjustment',$2,$3,$4)`, id, amount, actorID, reason); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE budgets SET updated_by = $2, updated_at = NOW() WHERE id = $1`, id, actorID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ListMovements returns the history (newest first) with running balance after each row.
func (s *Store) ListMovements(budgetID string) ([]Movement, error) {
	b, err := s.GetByID(budgetID)
	if err != nil || b == nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT m.id, m.budget_id, m.kind, m.amount_usd, m.estimated_usd, m.real_usd,
		m.actor_user_id, COALESCE(u.name || ' ' || u.surname, '') AS actor_user_name,
		COALESCE(m.project_id::text,'') AS project_id, COALESCE(ev.name,'') AS project_name,
		m.task_id, COALESCE(m.generation_log_id::text,'') AS generation_log_id,
		COALESCE(m.related_budget_id::text,'') AS related_budget_id, m.reason, m.created_at
		FROM budget_movements m
		LEFT JOIN users u ON u.id = m.actor_user_id
		LEFT JOIN events ev ON ev.id = m.project_id
		WHERE m.budget_id = $1 ORDER BY m.created_at ASC, m.id ASC`, budgetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var asc []Movement
	for rows.Next() {
		var m Movement
		if err := rows.Scan(&m.ID, &m.BudgetID, &m.Kind, &m.AmountUSD, &m.EstimatedUSD, &m.RealUSD,
			&m.ActorUserID, &m.ActorUserName, &m.ProjectID, &m.ProjectName,
			&m.TaskID, &m.GenerationLogID, &m.RelatedBudgetID, &m.Reason, &m.CreatedAt); err != nil {
			return nil, err
		}
		asc = append(asc, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Running balance from the cap plus movements in chronological order.
	running := b.CapUSD
	for i := range asc {
		running += asc[i].AmountUSD
		asc[i].BalanceAfter = running
	}
	// Newest first for display.
	out := make([]Movement, 0, len(asc))
	for i := len(asc) - 1; i >= 0; i-- {
		out = append(out, asc[i])
	}
	return out, nil
}

// ListCharges returns generation charges for one budget.
func (s *Store) ListCharges(budgetID string) ([]Charge, error) {
	rows, err := s.db.Query(`SELECT id, budget_id, COALESCE(project_id::text,''), COALESCE(generation_log_id::text,''), task_id, modality,
		estimated_usd, real_usd, charged_usd, status, created_at, updated_at
		FROM generation_budget_charges WHERE budget_id = $1 ORDER BY created_at DESC`, budgetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Charge
	for rows.Next() {
		var c Charge
		if err := rows.Scan(&c.ID, &c.BudgetID, &c.ProjectID, &c.GenerationLogID, &c.TaskID, &c.Modality,
			&c.EstimatedUSD, &c.RealUSD, &c.ChargedUSD, &c.Status, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if out == nil {
		out = []Charge{}
	}
	return out, rows.Err()
}

// ListChargesByTasks returns the charges of the given task IDs, newest first.
func (s *Store) ListChargesByTasks(taskIDs []string) ([]Charge, error) {
	if len(taskIDs) == 0 {
		return []Charge{}, nil
	}
	rows, err := s.db.Query(`SELECT id, budget_id, COALESCE(project_id::text,''), COALESCE(generation_log_id::text,''), task_id, modality,
		estimated_usd, real_usd, charged_usd, status, created_at, updated_at
		FROM generation_budget_charges WHERE task_id = ANY($1) ORDER BY created_at DESC`, taskIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Charge
	for rows.Next() {
		var c Charge
		if err := rows.Scan(&c.ID, &c.BudgetID, &c.ProjectID, &c.GenerationLogID, &c.TaskID, &c.Modality,
			&c.EstimatedUSD, &c.RealUSD, &c.ChargedUSD, &c.Status, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if out == nil {
		out = []Charge{}
	}
	return out, rows.Err()
}

// TaskOwners maps task_id to the user_id of its generation log (0 if none).
func (s *Store) TaskOwners(taskIDs []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(`SELECT DISTINCT ON (task_id) task_id, COALESCE(user_id, 0)
		FROM generation_logs WHERE task_id = ANY($1) AND deleted_at IS NULL
		ORDER BY task_id, created_at DESC`, taskIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var taskID string
		var userID int64
		if err := rows.Scan(&taskID, &userID); err != nil {
			return nil, err
		}
		out[taskID] = userID
	}
	return out, rows.Err()
}

// ChargeByTask returns the charge of a task, or nil.
func (s *Store) ChargeByTask(taskID string) (*Charge, error) {
	c := &Charge{}
	err := s.db.QueryRow(`SELECT id, budget_id, COALESCE(project_id::text,''), COALESCE(generation_log_id::text,''), task_id, modality,
		estimated_usd, real_usd, charged_usd, status, created_at, updated_at
		FROM generation_budget_charges WHERE task_id = $1 ORDER BY created_at DESC LIMIT 1`, taskID).Scan(
		&c.ID, &c.BudgetID, &c.ProjectID, &c.GenerationLogID, &c.TaskID, &c.Modality,
		&c.EstimatedUSD, &c.RealUSD, &c.ChargedUSD, &c.Status, &c.CreatedAt, &c.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return c, err
}

// ─── Charge lifecycle ────────────────────────────────────────────

// Reservation is returned by Reserve when a budget was charged.
type Reservation struct {
	ChargeID string
	BudgetID string
	Blocked  bool
	Reason   string
	Exceeded bool // amount + overspend exceeded after this debit
}

// Reserve resolves the budget (project active first, user second), checks
// modality, expiry, balance >= $3 and writes the debit movement + charge.
func (s *Store) Reserve(userID int64, projectID, modality string, estimatedUSD float64) (*Reservation, error) {
	if modality != "video" && modality != "image" {
		return nil, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var budgetID string
	// Project budget first (active only). A deactivated budget counts as absent.
	err = tx.QueryRow(`SELECT id FROM budgets
		WHERE owner_type = 'project' AND owner_id = $1 AND active = TRUE
		ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, projectID).Scan(&budgetID)
	if err == sql.ErrNoRows {
		err = nil
		// Fall back to the user's active budget.
		err = tx.QueryRow(`SELECT id FROM budgets
			WHERE owner_type = 'user' AND owner_id = $1 AND active = TRUE
			ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, fmt.Sprintf("%d", userID)).Scan(&budgetID)
	}
	if err == sql.ErrNoRows {
		return nil, nil // no budget: generation runs normally, no discount
	}
	if err != nil {
		return nil, err
	}

	var amount, pct, spent float64
	var overEnabled, active, video, image bool
	var expires *time.Time
	if err := tx.QueryRow(`SELECT amount_usd, overspend_enabled, overspend_cap_pct, expires_at,
		applies_to_video, applies_to_image, active FROM budgets WHERE id = $1`, budgetID).
		Scan(&amount, &overEnabled, &pct, &expires, &video, &image, &active); err != nil {
		return nil, err
	}
	// Modalidad no cubierta: la generación sigue normal y sin descuento.
	if (modality == "video" && !video) || (modality == "image" && !image) {
		return nil, nil
	}
	if expires != nil && expires.Before(time.Now()) {
		return &Reservation{Blocked: true, Reason: "el presupuesto está vencido"}, nil
	}
	_ = tx.QueryRow(`SELECT COALESCE(SUM(amount_usd),0) FROM budget_movements WHERE budget_id = $1`, budgetID).Scan(&spent)
	cap := amount
	if overEnabled {
		cap += amount * pct / 100
	}
	balance := cap + spent
	if estimatedUSD > 0 && balance-estimatedUSD < MinRemainingUSD {
		return &Reservation{Blocked: true, Reason: fmt.Sprintf("saldo insuficiente: deben quedar al menos $%.2f (saldo $%.2f, costo estimado $%.2f)", MinRemainingUSD, balance, estimatedUSD)}, nil
	}

	chargeID := uuid.New().String()
	var projArg interface{}
	if projectID != "" {
		projArg = projectID
	}
	if _, err := tx.Exec(`INSERT INTO generation_budget_charges
		(id, budget_id, project_id, task_id, modality, estimated_usd, real_usd, charged_usd, status)
		VALUES ($1,$2,$3,'',$4,$5,$5,0,'reserved')`, chargeID, budgetID, projArg, modality, estimatedUSD); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO budget_movements
		(budget_id, kind, amount_usd, estimated_usd, real_usd, actor_user_id, project_id, task_id, reason)
		VALUES ($1,'debit',$2,$3,$3,$4,$5,'','generación de ' || $6::text)`,
		budgetID, -estimatedUSD, estimatedUSD, userID, projArg, modality); err != nil {
		return nil, err
	}
	newBalance := balance - estimatedUSD
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Reservation{ChargeID: chargeID, BudgetID: budgetID, Exceeded: newBalance < 0}, nil
}

// Refund cancels a reservation that never reached a provider task.
func (s *Store) Refund(chargeID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var budgetID, status, projectID string
	var est float64
	err = tx.QueryRow(`SELECT budget_id, COALESCE(project_id::text,''), status, estimated_usd FROM generation_budget_charges WHERE id = $1 FOR UPDATE`, chargeID).
		Scan(&budgetID, &projectID, &status, &est)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if status != "reserved" {
		return nil
	}
	if _, err := tx.Exec(`INSERT INTO budget_movements
		(budget_id, kind, amount_usd, estimated_usd, real_usd, actor_user_id, project_id, task_id, reason)
		VALUES ($1,'refund',$2,$3,$3,0,$4,'','devolución de reserva')`, budgetID, est, est, nullableString(projectID)); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE generation_budget_charges SET status = 'refunded', updated_at = NOW() WHERE id = $1`, chargeID); err != nil {
		return err
	}
	return tx.Commit()
}

// AttachTask binds a reservation to the provider task ID.
func (s *Store) AttachTask(chargeID, taskID string) error {
	if chargeID == "" || taskID == "" {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var budgetID, oldTask string
	if err := tx.QueryRow(`SELECT budget_id, task_id FROM generation_budget_charges WHERE id = $1 FOR UPDATE`, chargeID).
		Scan(&budgetID, &oldTask); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if _, err := tx.Exec(`UPDATE generation_budget_charges SET task_id = $2, updated_at = NOW() WHERE id = $1`, chargeID, taskID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE budget_movements SET task_id = $2 WHERE budget_id = $1 AND task_id = '' AND kind = 'debit'`, budgetID, taskID); err != nil {
		return err
	}
	return tx.Commit()
}

// SettleByTask captures (success) or refunds (failed/cancelled) the charge of a task.
func (s *Store) SettleByTask(taskID, status string, realUSD float64) error {
	if taskID == "" {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var c Charge
	err = tx.QueryRow(`SELECT id, budget_id, COALESCE(project_id::text,''), status, estimated_usd, real_usd, charged_usd
		FROM generation_budget_charges WHERE task_id = $1 ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, taskID).
		Scan(&c.ID, &c.BudgetID, &c.ProjectID, &c.Status, &c.EstimatedUSD, &c.RealUSD, &c.ChargedUSD)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if c.Status != "reserved" {
		return nil
	}
	if status != "succeeded" {
		// Devolución de la reserva.
		if _, err := tx.Exec(`INSERT INTO budget_movements
			(budget_id, kind, amount_usd, estimated_usd, real_usd, actor_user_id, project_id, task_id, reason)
			VALUES ($1,'refund',$2,$3,$3,0,$4,$5,'generación fallida/cancelada')`,
			c.BudgetID, c.EstimatedUSD, c.EstimatedUSD, nullableString(c.ProjectID), taskID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE generation_budget_charges SET status = 'refunded', updated_at = NOW() WHERE id = $1`, c.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	real := realUSD
	if real <= 0 {
		real = c.EstimatedUSD
	}
	diff := real - c.EstimatedUSD
	if _, err := tx.Exec(`UPDATE generation_budget_charges
		SET status = 'captured', real_usd = $2, charged_usd = $2, updated_at = NOW() WHERE id = $1`, c.ID, real); err != nil {
		return err
	}
	// Corrige real_usd en el movimiento de débito (única excepción de edición).
	if _, err := tx.Exec(`UPDATE budget_movements SET real_usd = $2
		WHERE budget_id = $1 AND task_id = $3 AND kind = 'debit'`, c.BudgetID, real, taskID); err != nil {
		return err
	}
	if diff != 0 {
		if _, err := tx.Exec(`INSERT INTO budget_movements
			(budget_id, kind, amount_usd, estimated_usd, real_usd, actor_user_id, project_id, task_id, reason)
			VALUES ($1,'capture',$2,$3,$4,0,$5,$6,'ajuste a costo real')`,
			c.BudgetID, -diff, c.EstimatedUSD, real, nullableString(c.ProjectID), taskID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// BackfillRealCost corrects the captured real cost with an adjustment movement.
// Returns the budget ID when the charge changed (for exceed notification).
func (s *Store) BackfillRealCost(taskID string, newReal float64) (string, bool, error) {
	if taskID == "" || newReal <= 0 {
		return "", false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()
	var c Charge
	err = tx.QueryRow(`SELECT id, budget_id, COALESCE(project_id::text,''), status, estimated_usd, real_usd, charged_usd
		FROM generation_budget_charges WHERE task_id = $1 ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, taskID).
		Scan(&c.ID, &c.BudgetID, &c.ProjectID, &c.Status, &c.EstimatedUSD, &c.RealUSD, &c.ChargedUSD)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if c.Status != "captured" || abs(newReal-c.ChargedUSD) < 0.000001 {
		return "", false, nil
	}
	diff := newReal - c.ChargedUSD
	if _, err := tx.Exec(`UPDATE generation_budget_charges
		SET real_usd = $2, charged_usd = $2, updated_at = NOW() WHERE id = $1`, c.ID, newReal); err != nil {
		return "", false, err
	}
	if _, err := tx.Exec(`UPDATE budget_movements SET real_usd = $2
		WHERE budget_id = $1 AND task_id = $3 AND kind IN ('debit','capture')`, c.BudgetID, newReal, taskID); err != nil {
		return "", false, err
	}
	if _, err := tx.Exec(`INSERT INTO budget_movements
		(budget_id, kind, amount_usd, estimated_usd, real_usd, actor_user_id, project_id, task_id, reason)
		VALUES ($1,'adjustment',$2,$3,$4,0,$5,$6,'corrección de costo real (backfill)')`,
		c.BudgetID, -diff, c.EstimatedUSD, newReal, nullableString(c.ProjectID), taskID); err != nil {
		return "", false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	return c.BudgetID, true, nil
}

// isExceeded reports whether the budget balance went below zero (amount + overspend exceeded).
func (s *Store) isExceeded(budgetID string) bool {
	b, err := s.GetByID(budgetID)
	if err != nil || b == nil {
		return false
	}
	return b.BalanceUSD < 0
}

// ─── Alert rules ─────────────────────────────────────────────────

func (s *Store) ListAlertRules(budgetID string) ([]AlertRule, error) {
	rows, err := s.db.Query(`SELECT id, budget_id, threshold_pct, channel FROM budget_alert_rules WHERE budget_id = $1 ORDER BY threshold_pct`, budgetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AlertRule
	for rows.Next() {
		var r AlertRule
		if err := rows.Scan(&r.ID, &r.BudgetID, &r.ThresholdPct, &r.Channel); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if out == nil {
		out = []AlertRule{}
	}
	return out, rows.Err()
}

func (s *Store) CreateAlertRule(budgetID string, pct float64, channel string) (*AlertRule, error) {
	if pct <= 0 || pct > 100 {
		return nil, fmt.Errorf("threshold_pct must be between 0 and 100")
	}
	channel = strings.TrimSpace(channel)
	if len(channel) > 128 {
		return nil, fmt.Errorf("channel is too long")
	}
	r := &AlertRule{}
	err := s.db.QueryRow(`INSERT INTO budget_alert_rules (budget_id, threshold_pct, channel)
		VALUES ($1,$2,$3) RETURNING id, budget_id, threshold_pct, channel`, budgetID, pct, channel).
		Scan(&r.ID, &r.BudgetID, &r.ThresholdPct, &r.Channel)
	return r, err
}

func (s *Store) DeleteAlertRule(budgetID, ruleID string) error {
	_, err := s.db.Exec(`DELETE FROM budget_alert_rules WHERE id = $1 AND budget_id = $2`, ruleID, budgetID)
	return err
}

func nullableString(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
