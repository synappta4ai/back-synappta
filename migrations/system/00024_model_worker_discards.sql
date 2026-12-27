-- +goose Up
-- +goose StatementBegin

-- ─── Worker model discards ──────────────────────────────────────
-- Modelos del worker que un admin descartó: no se listan ni en /admin/gpu
-- ni en los selectores (/models). Los pesos en disco no se tocan: volver a
-- activarlos los muestra de nuevo tal como estaban.
CREATE TABLE IF NOT EXISTS model_worker_discards (
    model_name TEXT NOT NULL PRIMARY KEY,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS model_worker_discards;
