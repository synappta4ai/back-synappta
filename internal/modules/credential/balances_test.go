package credential

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenRouterCredits(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/credits" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"data":{"total_credits":100.5,"total_usage":25.75}}`))
	}))
	defer server.Close()
	total, used, err := openRouterCredits(context.Background(), server.Client(), server.URL, "test-key")
	if err != nil {
		t.Fatalf("openRouterCredits() error = %v", err)
	}
	if total != 100.5 || used != 25.75 {
		t.Fatalf("got total=%v used=%v", total, used)
	}
}

func TestHiggsfieldMonthSpend(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models/usage" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Key id:secret" {
			t.Errorf("authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"time_series":[{"results":[{"cost":"1.25"},{"cost":"2.50"}]},{"results":[{"cost":"0.25"}]}]}`))
	}))
	defer server.Close()
	cred := &Resolve{AccessKeyID: "id", SecretAccessKey: "secret", BaseURL: server.URL}
	spent, err := higgsfieldMonthSpend(context.Background(), server.Client(), cred)
	if err != nil {
		t.Fatalf("higgsfieldMonthSpend() error = %v", err)
	}
	if spent != 4 {
		t.Fatalf("spent = %v, want 4", spent)
	}
}

func TestHiggsfieldBudget(t *testing.T) {
	t.Setenv("HIGGSFIELD_BUDGET_USD", "50")
	if budget, ok := higgsfieldBudget(`{"budget_usd":10}`); !ok || budget != 50 {
		t.Fatalf("env budget = %v ok=%v, want 50", budget, ok)
	}
	t.Setenv("HIGGSFIELD_BUDGET_USD", "")
	if budget, ok := higgsfieldBudget(`{"monthly_budget_usd":"12.5"}`); !ok || budget != 12.5 {
		t.Fatalf("extra budget = %v ok=%v, want 12.5", budget, ok)
	}
	if _, ok := higgsfieldBudget(`{}`); ok {
		t.Fatal("empty extra should not report a budget")
	}
}
