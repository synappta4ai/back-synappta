-- +goose Up
-- +goose StatementBegin

-- Pasos del denoising que informa el worker en cada reporte. La pantalla de
-- carga muestra "Paso N de X pasos" mientras el job corre; un job viejo (o un
-- worker que no los reporta) queda en 0 y el front no muestra el conteo.
ALTER TABLE worker_jobs ADD COLUMN current_step INT NOT NULL DEFAULT 0;
ALTER TABLE worker_jobs ADD COLUMN total_steps   INT NOT NULL DEFAULT 0;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE worker_jobs DROP COLUMN IF EXISTS total_steps;
ALTER TABLE worker_jobs DROP COLUMN IF EXISTS current_step;
-- +goose StatementEnd
