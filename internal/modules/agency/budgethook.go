package agency

// BudgetHook is the optional budget integration of the agency core.
// The budget module implements it; nil means no budget enforcement.
type BudgetHook interface {
	// Reserve debits the estimated cost of a video/image generation before
	// calling the provider. Returns "" when no budget applies (or the modality
	// is not covered) and an error when the generation must be blocked.
	Reserve(userID int64, projectID, modality string, estimatedUSD float64) (string, error)
	// Refund releases a reservation that never reached a provider task.
	Refund(chargeID string) error
	// AttachTask binds a reservation to the provider task id.
	AttachTask(chargeID, taskID string) error
	// SettleByTask captures (succeeded) or refunds (failed/cancelled) a task.
	SettleByTask(taskID, status string, realUSD float64) error
	// BackfillRealCost corrects the captured real cost with an audited adjustment.
	BackfillRealCost(taskID string, realUSD float64) error
}

// SetBudgetHook wires the budget hook (nil disables budget enforcement).
func (s *Core) SetBudgetHook(h BudgetHook) { s.budgetHook = h }
