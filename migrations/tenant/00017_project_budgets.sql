-- +goose Up
-- +goose StatementBegin

-- Presupuestos en USD para proyectos (events) y usuarios.
-- owner_type/owner_id quedan NULL mientras el presupuesto no tiene dueño.
-- No hay columna de saldo: se calcula desde budget_movements.
CREATE TABLE budgets (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_type       VARCHAR(16) CHECK (owner_type IN ('project', 'user')),
    owner_id         VARCHAR(64),
    amount_usd       DOUBLE PRECISION NOT NULL DEFAULT 0,
    currency         VARCHAR(3) NOT NULL DEFAULT 'USD',
    transferable     BOOLEAN NOT NULL DEFAULT TRUE,
    overspend_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    overspend_cap_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    expires_at       TIMESTAMP WITH TIME ZONE,
    applies_to_video BOOLEAN NOT NULL DEFAULT TRUE,
    applies_to_image BOOLEAN NOT NULL DEFAULT TRUE,
    active           BOOLEAN NOT NULL DEFAULT TRUE,
    created_by       BIGINT NOT NULL,
    created_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by       BIGINT NOT NULL DEFAULT 0,
    updated_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK ((owner_type IS NULL) = (owner_id IS NULL))
);
CREATE INDEX idx_budgets_owner ON budgets(owner_type, owner_id);
CREATE INDEX idx_budgets_active ON budgets(active);

-- Historial de solo inserción. amount_usd con signo: positivo = entrada de saldo,
-- negativo = consumo/salida de saldo.
CREATE TABLE budget_movements (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    budget_id          UUID NOT NULL REFERENCES budgets(id) ON DELETE CASCADE,
    kind               VARCHAR(24) NOT NULL CHECK (kind IN ('allocation','transfer_out','transfer_in','debit','capture','refund','adjustment')),
    amount_usd         DOUBLE PRECISION NOT NULL,
    estimated_usd      DOUBLE PRECISION NOT NULL DEFAULT 0,
    real_usd           DOUBLE PRECISION NOT NULL DEFAULT 0,
    actor_user_id      BIGINT NOT NULL,
    project_id         UUID REFERENCES events(id) ON DELETE SET NULL,
    task_id            VARCHAR(255) NOT NULL DEFAULT '',
    generation_log_id  UUID,
    related_budget_id  UUID REFERENCES budgets(id) ON DELETE SET NULL,
    reason             TEXT NOT NULL DEFAULT '',
    created_at         TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_budget_movements_budget ON budget_movements(budget_id, created_at DESC);
CREATE INDEX idx_budget_movements_task ON budget_movements(task_id);

-- Cargo por generación: reserva/captura/devolución.
CREATE TABLE generation_budget_charges (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    budget_id        UUID NOT NULL REFERENCES budgets(id) ON DELETE CASCADE,
    generation_log_id UUID,
    task_id          VARCHAR(255) NOT NULL DEFAULT '',
    modality         VARCHAR(16) NOT NULL DEFAULT '',
    estimated_usd    DOUBLE PRECISION NOT NULL DEFAULT 0,
    real_usd         DOUBLE PRECISION NOT NULL DEFAULT 0,
    charged_usd      DOUBLE PRECISION NOT NULL DEFAULT 0,
    status           VARCHAR(16) NOT NULL DEFAULT 'reserved',
    created_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX idx_generation_budget_charges_task_budget
    ON generation_budget_charges(task_id, budget_id) WHERE task_id <> '';
CREATE INDEX idx_generation_budget_charges_task ON generation_budget_charges(task_id);

CREATE TABLE budget_alert_rules (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    budget_id   UUID NOT NULL REFERENCES budgets(id) ON DELETE CASCADE,
    threshold_pct DOUBLE PRECISION NOT NULL DEFAULT 80,
    created_at  TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE budget_alert_state (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    rule_id     UUID NOT NULL REFERENCES budget_alert_rules(id) ON DELETE CASCADE,
    budget_id   UUID NOT NULL REFERENCES budgets(id) ON DELETE CASCADE,
    last_balance DOUBLE PRECISION,
    fired_at    TIMESTAMP WITH TIME ZONE,
    UNIQUE(rule_id, budget_id)
);

-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS budget_alert_state CASCADE;
DROP TABLE IF EXISTS budget_alert_rules CASCADE;
DROP TABLE IF EXISTS generation_budget_charges CASCADE;
DROP TABLE IF EXISTS budget_movements CASCADE;
DROP TABLE IF EXISTS budgets CASCADE;
