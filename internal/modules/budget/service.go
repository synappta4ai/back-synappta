package budget

import (
	"database/sql"
	"fmt"
	"log"
	"strings"

	"synapta/config"
)

// Service is the budget domain service.
type Service struct {
	store  *Store
	db     *sql.DB
	mailer *Mailer
	// notifyFn sends a threshold alert; channel == "" means all enabled
	// tenant channels.
	notifyFn func(channel string, title, body string, data map[string]string)
}

func NewService(store *Store) *Service {
	return &Service{store: store, db: store.db}
}

// SetMailer wires the global SMTP mailer.
func (s *Service) SetMailer(cfg *config.Config) {
	if cfg == nil {
		return
	}
	s.mailer = &Mailer{
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		User:     cfg.SMTPUser,
		Password: cfg.SMTPPassword,
		From:     cfg.SMTPFrom,
		UseTLS:   cfg.SMTPTLS,
	}
}

// SetChannelNotifier wires the tenant channel fan-out for threshold alerts.
// channel is the channel name/id of the rule, or "" for all enabled channels.
func (s *Service) SetChannelNotifier(fn func(channel string, title, body string, data map[string]string)) {
	s.notifyFn = fn
}

// Store exposes the store for handlers.
func (s *Service) Store() *Store { return s.store }

// ─── Agency hook (no import cycle; matches agency.BudgetHook) ────

// Reserve returns the charge ID when a budget was debited, "" when no budget
// applies or the modality is not covered, and an error when the generation
// must be blocked.
func (s *Service) Reserve(userID int64, projectID, modality string, estimatedUSD float64) (string, error) {
	res, err := s.store.Reserve(userID, projectID, modality, estimatedUSD)
	if err != nil {
		return "", err
	}
	if res == nil {
		return "", nil
	}
	if res.Blocked {
		return "", fmt.Errorf("presupuesto: %s", res.Reason)
	}
	if res.Exceeded {
		s.sendExceededMail(res.BudgetID)
	}
	s.checkThresholds(res.BudgetID)
	return res.ChargeID, nil
}

// Allocate tops up a budget and re-evaluates threshold alerts.
func (s *Service) Allocate(id string, amount float64, actorID int64, reason string) error {
	if err := s.store.Allocate(id, amount, actorID, reason); err != nil {
		return err
	}
	s.checkThresholds(id)
	return nil
}

// Adjust applies an audited adjustment and re-evaluates threshold alerts.
func (s *Service) Adjust(id string, amount float64, actorID int64, reason string) error {
	if err := s.store.Adjust(id, amount, actorID, reason); err != nil {
		return err
	}
	s.checkThresholds(id)
	return nil
}

// Transfer moves balance and re-evaluates threshold alerts on both budgets.
func (s *Service) Transfer(fromID, toID string, amount float64, actorID int64, reason string) error {
	if err := s.store.Transfer(fromID, toID, amount, actorID, reason); err != nil {
		return err
	}
	s.checkThresholds(fromID)
	s.checkThresholds(toID)
	return nil
}

// DeactivateProjectBudgets deactivates a deleted project's active budgets.
func (s *Service) DeactivateProjectBudgets(projectID string, actorID int64) error {
	return s.store.DeactivateProjectBudgets(projectID, actorID, "proyecto eliminado")
}

// Refund releases a reservation that never reached a provider task.
func (s *Service) Refund(chargeID string) error {
	return s.store.Refund(chargeID)
}

// AttachTask binds a reservation to the provider task id.
func (s *Service) AttachTask(chargeID, taskID string) error {
	return s.store.AttachTask(chargeID, taskID)
}

// SettleByTask captures or refunds the charge when a task reaches a terminal status.
// El correo de sobrepaso se envía solo en el débito (Reserve), no acá.
func (s *Service) SettleByTask(taskID, status string, realUSD float64) error {
	charge, _ := s.store.ChargeByTask(taskID)
	if err := s.store.SettleByTask(taskID, status, realUSD); err != nil {
		return err
	}
	if charge != nil {
		s.checkThresholds(charge.BudgetID)
	}
	return nil
}

// BackfillRealCost corrects the captured real cost with an audited adjustment.
// El correo de sobrepaso se envía solo en el débito (Reserve), no acá.
func (s *Service) BackfillRealCost(taskID string, realUSD float64) error {
	budgetID, changed, err := s.store.BackfillRealCost(taskID, realUSD)
	if err != nil || !changed {
		return err
	}
	s.checkThresholds(budgetID)
	return nil
}

// sendExceededMail notifies the budget creator when amount + overspend is exceeded.
func (s *Service) sendExceededMail(budgetID string) {
	b, err := s.store.GetByID(budgetID)
	if err != nil || b == nil || strings.TrimSpace(b.CreatorEmail) == "" {
		return
	}
	subject := "Presupuesto sobrepasado"
	body := fmt.Sprintf("El presupuesto %s superó el monto + sobregiro.\nMonto: $%.2f · Sobregiro: $%.2f · Tope: $%.2f · Saldo: $%.2f",
		b.ID, b.AmountUSD, b.OverspendUSD, b.CapUSD, b.BalanceUSD)
	go func() {
		if err := s.mailer.Send(b.CreatorEmail, subject, body); err != nil {
			log.Printf("[budget] exceeded mail budget=%s: %v", b.ID, err)
		}
	}()
}

// checkThresholds fires configured percentage alerts without duplicates.
func (s *Service) checkThresholds(budgetID string) {
	if s.notifyFn == nil {
		return
	}
	b, err := s.store.GetByID(budgetID)
	if err != nil || b == nil || b.AmountUSD <= 0 {
		return
	}
	rules, err := s.store.ListAlertRules(budgetID)
	if err != nil {
		return
	}
	pct := b.BalanceUSD / b.AmountUSD * 100
	for _, r := range rules {
		if pct > r.ThresholdPct {
			// Reset the fired state when the balance is healthy again.
			_, _ = s.db.Exec(`UPDATE budget_alert_state SET fired_at = NULL WHERE rule_id = $1 AND budget_id = $2`, r.ID, budgetID)
			continue
		}
		var fired sql.NullTime
		err := s.db.QueryRow(`SELECT fired_at FROM budget_alert_state WHERE rule_id = $1 AND budget_id = $2`, r.ID, budgetID).Scan(&fired)
		var balance float64
		_ = s.db.QueryRow(`SELECT last_balance FROM budget_alert_state WHERE rule_id = $1 AND budget_id = $2`, r.ID, budgetID).Scan(&balance)
		if err == nil && fired.Valid && abs(balance-b.BalanceUSD) < 0.000001 {
			continue
		}
		title := fmt.Sprintf("Presupuesto al %.0f%%", pct)
		body := fmt.Sprintf("Saldo $%.2f de $%.2f (monto + sobregiro $%.2f)", b.BalanceUSD, b.AmountUSD, b.CapUSD)
		s.notifyFn(r.Channel, title, body, map[string]string{"type": "budget-threshold", "budget_id": b.ID})
		_, _ = s.db.Exec(`INSERT INTO budget_alert_state (rule_id, budget_id, last_balance, fired_at)
			VALUES ($1,$2,$3,NOW())
			ON CONFLICT (rule_id, budget_id) DO UPDATE SET last_balance = EXCLUDED.last_balance, fired_at = NOW()`,
			r.ID, budgetID, b.BalanceUSD)
	}
}
