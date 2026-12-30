package budget

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"synapta/internal/utils"
)

// Handler exposes budget endpoints.
type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Service returns the underlying service.
func (h *Handler) Service() *Service { return h.svc }

func roleLevel(c *gin.Context) int {
	if raw, ok := c.Get("role_level"); ok {
		if f, ok := raw.(float64); ok {
			return int(f)
		}
	}
	return 3
}

// AssignToProjectTx assigns an unassigned budget to a project inside the
// project-creation transaction.
func (s *Service) AssignToProjectTx(tx *sql.Tx, budgetID, projectID string) error {
	if budgetID == "" {
		return nil
	}
	return s.store.AssignOwnerTx(tx, budgetID, "project", projectID)
}

// CreateDraftForProjectTx creates a budget already owned by the project inside
// the project-creation transaction.
func (s *Service) CreateDraftForProjectTx(tx *sql.Tx, projectID string, amountUSD float64, transferable, overEnabled *bool, overPct *float64, expires *time.Time, video, image *bool, actorID int64) (string, error) {
	req := &CreateRequest{
		OwnerType: "project", OwnerID: projectID, AmountUSD: amountUSD, Transferable: transferable,
		OverspendEnabled: overEnabled, OverspendCapPct: overPct, ExpiresAt: expires,
		AppliesToVideo: video, AppliesToImage: image,
	}
	return s.store.CreateInTx(tx, req, actorID)
}

// ProjectBudgets handles GET /projects/:id/budgets. Admins see all the
// project's budgets; other users only see the ones they created.
func (h *Handler) ProjectBudgets(c *gin.Context) {
	var createdBy int64
	if roleLevel(c) > 2 {
		createdBy = utils.UserIDFromContext(c)
	}
	items, err := h.svc.store.ListByProject(c.Param("id"), createdBy)
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, items)
}

// Create handles POST /budgets.
func (h *Handler) Create(c *gin.Context) {
	var req CreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	// Gestión solo admin: el alta desde creación de proyecto usa new_budget en /events.
	b, err := h.svc.store.Create(&req, utils.UserIDFromContext(c))
	if err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	utils.Created(c, b)
}

// List handles GET /budgets.
func (h *Handler) List(c *gin.Context) {
	items, err := h.svc.store.List(c.Query("owner_type"), c.Query("owner_id"), c.Query("active"))
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, items)
}

// Mine handles GET /budgets/mine: budgets created by the caller, so a non-admin
// creator can view and edit their expiry.
func (h *Handler) Mine(c *gin.Context) {
	items, err := h.svc.store.ListCreatedBy(utils.UserIDFromContext(c))
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, items)
}

// Available handles GET /budgets/available (active, unassigned).
func (h *Handler) Available(c *gin.Context) {
	items, err := h.svc.store.ListAvailable()
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, items)
}

// GetByID handles GET /budgets/:id.
func (h *Handler) GetByID(c *gin.Context) {
	b, err := h.svc.store.GetByID(c.Param("id"))
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	if b == nil {
		utils.NotFound(c, "budget not found")
		return
	}
	utils.Success(c, b)
}

// Update handles PATCH /budgets/:id.
func (h *Handler) Update(c *gin.Context) {
	id := c.Param("id")
	var req UpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	actor := utils.UserIDFromContext(c)
	creatorOnly := false
	if roleLevel(c) > 2 {
		// Non-admins: only the creator may change/remove the expiry.
		cur, err := h.svc.store.GetByID(id)
		if err != nil {
			utils.InternalError(c, err.Error())
			return
		}
		if cur == nil {
			utils.NotFound(c, "budget not found")
			return
		}
		if cur.CreatedBy != actor {
			utils.Forbidden(c, "only admins or the budget creator can edit this budget")
			return
		}
		creatorOnly = true
	}
	b, err := h.svc.store.Update(id, &req, actor, creatorOnly)
	if err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if b == nil {
		utils.NotFound(c, "budget not found")
		return
	}
	utils.Success(c, b)
}

// Allocate handles POST /budgets/:id/allocations.
func (h *Handler) Allocate(c *gin.Context) {
	var body struct {
		AmountUSD float64 `json:"amount_usd"`
		Reason    string  `json:"reason"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.Allocate(c.Param("id"), body.AmountUSD, utils.UserIDFromContext(c), body.Reason); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	b, _ := h.svc.store.GetByID(c.Param("id"))
	utils.Success(c, b)
}

// Transfer handles POST /budgets/:id/transfers.
func (h *Handler) Transfer(c *gin.Context) {
	var body struct {
		ToBudgetID string  `json:"to_budget_id"`
		AmountUSD  float64 `json:"amount_usd"`
		Reason     string  `json:"reason"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if body.ToBudgetID == "" {
		utils.BadRequest(c, "to_budget_id is required")
		return
	}
	err := h.svc.Transfer(c.Param("id"), body.ToBudgetID, body.AmountUSD, utils.UserIDFromContext(c), body.Reason)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			utils.NotFound(c, err.Error())
			return
		}
		utils.BadRequest(c, err.Error())
		return
	}
	utils.Message(c, "transfer completed")
}

// Adjust handles POST /budgets/:id/adjustments.
func (h *Handler) Adjust(c *gin.Context) {
	var body struct {
		AmountUSD float64 `json:"amount_usd"`
		Reason    string  `json:"reason"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.Adjust(c.Param("id"), body.AmountUSD, utils.UserIDFromContext(c), body.Reason); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	b, _ := h.svc.store.GetByID(c.Param("id"))
	utils.Success(c, b)
}

// Movements handles GET /budgets/:id/movements.
func (h *Handler) Movements(c *gin.Context) {
	id := c.Param("id")
	b, err := h.svc.store.GetByID(id)
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	if b == nil {
		utils.NotFound(c, "budget not found")
		return
	}
	items, err := h.svc.store.ListMovements(id)
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, gin.H{"budget": b, "movements": items})
}

// Charges handles GET /budgets/:id/charges.
func (h *Handler) Charges(c *gin.Context) {
	items, err := h.svc.store.ListCharges(c.Param("id"))
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, items)
}

// GenerationCharge handles GET /budget-charges/:taskId. Non-admins can only
// read the charge of their own generation task.
func (h *Handler) GenerationCharge(c *gin.Context) {
	taskID := c.Param("taskId")
	charge, err := h.svc.store.ChargeByTask(taskID)
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	if charge == nil {
		utils.NotFound(c, "no budget charge for this generation")
		return
	}
	if roleLevel(c) > 2 {
		owners, err := h.svc.store.TaskOwners([]string{taskID})
		if err != nil {
			utils.InternalError(c, err.Error())
			return
		}
		if owners[taskID] != utils.UserIDFromContext(c) {
			utils.NotFound(c, "no budget charge for this generation")
			return
		}
	}
	utils.Success(c, charge)
}

// GenerationCharges handles GET /budget-charges?task_ids=a,b,c. Non-admins
// only receive charges of their own generation tasks.
func (h *Handler) GenerationCharges(c *gin.Context) {
	raw := c.Query("task_ids")
	var ids []string
	for _, part := range strings.Split(raw, ",") {
		if id := strings.TrimSpace(part); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) > 200 {
		ids = ids[:200]
	}
	items, err := h.svc.store.ListChargesByTasks(ids)
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	if roleLevel(c) > 2 {
		owners, err := h.svc.store.TaskOwners(ids)
		if err != nil {
			utils.InternalError(c, err.Error())
			return
		}
		actor := utils.UserIDFromContext(c)
		filtered := make([]Charge, 0, len(items))
		for _, ch := range items {
			if owners[ch.TaskID] == actor {
				filtered = append(filtered, ch)
			}
		}
		items = filtered
	}
	if items == nil {
		items = []Charge{}
	}
	utils.Success(c, items)
}

// ListAlertRules handles GET /budgets/:id/alert-rules.
func (h *Handler) ListAlertRules(c *gin.Context) {
	rules, err := h.svc.store.ListAlertRules(c.Param("id"))
	if err != nil {
		utils.InternalError(c, err.Error())
		return
	}
	utils.Success(c, rules)
}

// CreateAlertRule handles POST /budgets/:id/alert-rules.
func (h *Handler) CreateAlertRule(c *gin.Context) {
	var body struct {
		ThresholdPct float64 `json:"threshold_pct"`
		Channel      string  `json:"channel"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	rule, err := h.svc.store.CreateAlertRule(c.Param("id"), body.ThresholdPct, body.Channel)
	if err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	utils.Created(c, rule)
}

// DeleteAlertRule handles DELETE /budgets/:id/alert-rules/:ruleId.
func (h *Handler) DeleteAlertRule(c *gin.Context) {
	if err := h.svc.store.DeleteAlertRule(c.Param("id"), c.Param("ruleId")); err != nil {
		if err == sql.ErrNoRows {
			utils.NotFound(c, "rule not found")
			return
		}
		utils.InternalError(c, err.Error())
		return
	}
	utils.Message(c, "rule deleted")
}

// ─── Module ──────────────────────────────────────────────────────

// HandlerResolver supplies the tenant-scoped handler.
type HandlerResolver func(c *gin.Context) (*Handler, bool)

// Module registers budget routes.
type Module struct {
	resolve HandlerResolver
}

func NewModule(resolve HandlerResolver) *Module { return &Module{resolve: resolve} }

func (m *Module) Name() string { return "budgets" }

func (m *Module) Register(rg *gin.RouterGroup, authMw, tenantMw, adminMw gin.HandlerFunc) {
	g := rg.Group("/budgets")
	g.Use(authMw, tenantMw)
	{
		g.GET("", adminMw, m.h("List"))
		g.GET("/available", m.h("Available"))
		g.GET("/mine", m.h("Mine"))
		g.POST("", adminMw, m.h("Create"))
		g.GET("/:id", adminMw, m.h("GetByID"))
		g.PATCH("/:id", m.h("Update"))
		g.POST("/:id/allocations", adminMw, m.h("Allocate"))
		g.POST("/:id/transfers", adminMw, m.h("Transfer"))
		g.POST("/:id/adjustments", adminMw, m.h("Adjust"))
		g.GET("/:id/movements", adminMw, m.h("Movements"))
		g.GET("/:id/charges", adminMw, m.h("Charges"))
		g.GET("/:id/alert-rules", adminMw, m.h("ListAlertRules"))
		g.POST("/:id/alert-rules", adminMw, m.h("CreateAlertRule"))
		g.DELETE("/:id/alert-rules/:ruleId", adminMw, m.h("DeleteAlertRule"))
	}
	// Ruta propia: /generations/:id ya está tomada por el módulo event.
	gg := rg.Group("/budget-charges")
	gg.Use(authMw, tenantMw)
	{
		gg.GET("", m.h("GenerationCharges"))
		gg.GET("/:taskId", m.h("GenerationCharge"))
	}
	pg := rg.Group("/projects")
	pg.Use(authMw, tenantMw)
	{
		pg.GET("/:id/budgets", m.h("ProjectBudgets"))
	}
}

func (m *Module) h(method string) gin.HandlerFunc {
	return func(c *gin.Context) {
		hdl, ok := m.resolve(c)
		if !ok {
			return
		}
		switch method {
		case "List":
			hdl.List(c)
		case "Available":
			hdl.Available(c)
		case "Mine":
			hdl.Mine(c)
		case "Create":
			hdl.Create(c)
		case "GetByID":
			hdl.GetByID(c)
		case "Update":
			hdl.Update(c)
		case "Allocate":
			hdl.Allocate(c)
		case "Transfer":
			hdl.Transfer(c)
		case "Adjust":
			hdl.Adjust(c)
		case "Movements":
			hdl.Movements(c)
		case "Charges":
			hdl.Charges(c)
		case "GenerationCharge":
			hdl.GenerationCharge(c)
		case "GenerationCharges":
			hdl.GenerationCharges(c)
		case "ProjectBudgets":
			hdl.ProjectBudgets(c)
		case "ListAlertRules":
			hdl.ListAlertRules(c)
		case "CreateAlertRule":
			hdl.CreateAlertRule(c)
		case "DeleteAlertRule":
			hdl.DeleteAlertRule(c)
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "unknown handler method"})
		}
	}
}
