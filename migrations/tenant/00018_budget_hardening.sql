-- +goose Up
-- +goose StatementBegin

-- Ajustes posteriores a 00017, en migración separada para no romper bases
-- donde 00017 ya se aplicó.
ALTER TABLE generation_budget_charges
    ADD COLUMN IF NOT EXISTS project_id UUID REFERENCES events(id) ON DELETE SET NULL;

-- Un dueño (proyecto o usuario) no puede tener más de un presupuesto activo.
CREATE UNIQUE INDEX IF NOT EXISTS idx_budgets_active_owner ON budgets(owner_type, owner_id)
    WHERE owner_type IS NOT NULL AND active = TRUE;

ALTER TABLE budget_alert_rules
    ADD COLUMN IF NOT EXISTS channel VARCHAR(128) NOT NULL DEFAULT '';

-- +goose StatementEnd

-- +goose Down
DROP INDEX IF EXISTS idx_budgets_active_owner;
ALTER TABLE budget_alert_rules DROP COLUMN IF EXISTS channel;
ALTER TABLE generation_budget_charges DROP COLUMN IF EXISTS project_id;
