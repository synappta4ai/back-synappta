package credential

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"synapta/internal/utils"
)

// ProviderBalance is the per-provider credit snapshot the navbar indicator
// consumes. Balance is the remaining amount; Spent/Used are informational.
type ProviderBalance struct {
	Provider  string   `json:"provider"`
	Status    string   `json:"status"` // ok | usage_only | not_configured | error
	Currency  string   `json:"currency,omitempty"`
	Balance   *float64 `json:"balance,omitempty"`
	Total     *float64 `json:"total,omitempty"`
	Used      *float64 `json:"used,omitempty"`
	Spent     *float64 `json:"spent,omitempty"`
	Budget    *float64 `json:"budget,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

const (
	openRouterCreditsBase = "https://openrouter.ai/api/v1"
	higgsfieldUsageBase   = "https://api.higgsfield.ai"
	balancesTimeout       = 8 * time.Second
)

// Balances handles GET /credentials/balances: the OpenRouter and Higgsfield
// credit snapshots of the tenant. It never fails as a whole: each provider
// reports ok, usage_only, not_configured or error.
func (h *Handler) Balances(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), balancesTimeout)
	defer cancel()
	client := &http.Client{Timeout: balancesTimeout}

	providers := []ProviderBalance{
		h.openRouterBalance(ctx, client),
		h.higgsfieldBalance(ctx, client),
	}
	utils.Success(c, gin.H{"providers": providers})
}

// openRouterBalance calls GET /credits. Remaining = total_credits - total_usage.
// The endpoint needs a management key; with an inference-only key OpenRouter
// answers 403 and the indicator reports it instead of inventing a balance.
func (h *Handler) openRouterBalance(ctx context.Context, client *http.Client) ProviderBalance {
	const provider = ProviderOpenRouter
	cred, err := h.Resolve(provider)
	if err != nil {
		return balanceError(provider, err)
	}
	if cred == nil || strings.TrimSpace(cred.APIKey) == "" {
		return ProviderBalance{Provider: provider, Status: "not_configured", Reason: "sin API key de OpenRouter"}
	}
	base := strings.TrimRight(strings.TrimSpace(cred.BaseURL), "/")
	if base == "" {
		base = openRouterCreditsBase
	}
	total, used, err := openRouterCredits(ctx, client, base, cred.APIKey)
	if err != nil {
		return balanceError(provider, err)
	}
	remaining := total - used
	return ProviderBalance{
		Provider:  provider,
		Status:    "ok",
		Currency:  "USD",
		Balance:   &remaining,
		Total:     &total,
		Used:      &used,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

// openRouterCredits reads total purchased/used credits from GET /credits.
func openRouterCredits(ctx context.Context, client *http.Client, base, apiKey string) (total, used float64, err error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/credits", nil)
	if err != nil {
		return 0, 0, err
	}
	request.Header.Set("Authorization", "Bearer "+apiKey)
	request.Header.Set("X-Title", "Synappta")
	resp, err := client.Do(request)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode >= 400 {
		return 0, 0, fmt.Errorf("OpenRouter /credits respondio HTTP %d: %s", resp.StatusCode, clipText(string(raw), 180))
	}
	var parsed struct {
		Data struct {
			TotalCredits float64 `json:"total_credits"`
			TotalUsage   float64 `json:"total_usage"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return 0, 0, fmt.Errorf("respuesta invalida de OpenRouter /credits")
	}
	return parsed.Data.TotalCredits, parsed.Data.TotalUsage, nil
}

// higgsfieldBalance reads usage analytics and, when a budget is configured,
// derives the remaining amount. Higgsfield's public API has no balance
// endpoint, so without HIGGSFIELD_BUDGET_USD (or a budget_usd in the
// credential extra) the provider reports usage_only.
func (h *Handler) higgsfieldBalance(ctx context.Context, client *http.Client) ProviderBalance {
	const provider = ProviderHiggsfield
	cred, err := h.Resolve(provider)
	if err != nil {
		return balanceError(provider, err)
	}
	if cred == nil || strings.TrimSpace(cred.AuthKey()) == "" {
		return ProviderBalance{Provider: provider, Status: "not_configured", Reason: "sin credenciales de Higgsfield"}
	}
	spent, err := higgsfieldMonthSpend(ctx, client, cred)
	if err != nil {
		return ProviderBalance{Provider: provider, Status: "error", Reason: err.Error()}
	}
	balance := ProviderBalance{
		Provider:  provider,
		Status:    "usage_only",
		Currency:  "USD",
		Spent:     &spent,
		Reason:    "La API de Higgsfield no expone el saldo; se muestra el gasto del mes. Configura HIGGSFIELD_BUDGET_USD para calcular el restante.",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if budget, ok := higgsfieldBudget(cred.Extra); ok {
		remaining := budget - spent
		balance.Status = "ok"
		balance.Budget = &budget
		balance.Balance = &remaining
		balance.Reason = "Saldo restante calculado con el presupuesto configurado menos el gasto del mes."
	}
	return balance
}

// higgsfieldMonthSpend sums the cost of completed generations this month.
func higgsfieldMonthSpend(ctx context.Context, client *http.Client, cred *Resolve) (float64, error) {
	base := strings.TrimRight(strings.TrimSpace(cred.BaseURL), "/")
	if base == "" {
		base = higgsfieldUsageBase
	}
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	query := url.Values{}
	query.Set("start", start.Format(time.RFC3339))
	query.Set("end", now.Format(time.RFC3339))
	query.Set("timeframe", "day")
	query.Set("expand", "time_series")
	query.Set("limit", "100")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models/usage?"+query.Encode(), nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Key "+cred.AuthKey())
	resp, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("Higgsfield /models/usage respondio HTTP %d: %s", resp.StatusCode, clipText(string(raw), 180))
	}
	var parsed struct {
		TimeSeries []struct {
			Results []struct {
				Cost string `json:"cost"`
			} `json:"results"`
		} `json:"time_series"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return 0, fmt.Errorf("respuesta invalida de Higgsfield /models/usage")
	}
	var spent float64
	for _, bucket := range parsed.TimeSeries {
		for _, result := range bucket.Results {
			if value, err := strconv.ParseFloat(strings.TrimSpace(result.Cost), 64); err == nil {
				spent += value
			}
		}
	}
	return spent, nil
}

// higgsfieldBudget resolves the optional budget: env wins over the credential
// extra JSON (budget_usd or monthly_budget_usd).
func higgsfieldBudget(extra string) (float64, bool) {
	if raw := strings.TrimSpace(os.Getenv("HIGGSFIELD_BUDGET_USD")); raw != "" {
		if value, err := strconv.ParseFloat(raw, 64); err == nil && value > 0 {
			return value, true
		}
		log.Printf("[balances] HIGGSFIELD_BUDGET_USD=%q invalido", raw)
	}
	if strings.TrimSpace(extra) == "" {
		return 0, false
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(extra), &fields); err != nil {
		return 0, false
	}
	for _, key := range []string{"budget_usd", "monthly_budget_usd"} {
		switch value := fields[key].(type) {
		case float64:
			if value > 0 {
				return value, true
			}
		case string:
			if parsed, err := strconv.ParseFloat(value, 64); err == nil && parsed > 0 {
				return parsed, true
			}
		}
	}
	return 0, false
}

func balanceError(provider string, err error) ProviderBalance {
	log.Printf("[balances] %s: %v", provider, err)
	return ProviderBalance{Provider: provider, Status: "error", Reason: err.Error()}
}

func clipText(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) <= max {
		return value
	}
	return value[:max] + "..."
}
