-- +goose Up
-- +goose StatementBegin

-- El sobregiro se expresa como porcentaje de amount_usd y no puede salir de 0-100.
-- Migración separada para no tocar 00017 ni 00018 ya aplicadas.
UPDATE budgets SET overspend_cap_pct = 100 WHERE overspend_cap_pct > 100;
UPDATE budgets SET overspend_cap_pct = 0 WHERE overspend_cap_pct < 0;

ALTER TABLE budgets DROP CONSTRAINT IF EXISTS chk_budgets_overspend_cap_pct;
ALTER TABLE budgets ADD CONSTRAINT chk_budgets_overspend_cap_pct
    CHECK (overspend_cap_pct >= 0 AND overspend_cap_pct <= 100);

-- +goose StatementEnd

-- +goose Down
ALTER TABLE budgets DROP CONSTRAINT IF EXISTS chk_budgets_overspend_cap_pct;
