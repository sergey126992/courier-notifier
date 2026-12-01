-- Служебная миграция каркаса: доказывает, что механизм миграций
-- применяет и откатывает изменения.

-- +goose Up
CREATE TABLE IF NOT EXISTS service_bootstrap (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    note text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

COMMENT ON TABLE service_bootstrap IS 'Служебная таблица каркаса: проверка работы миграций';

INSERT INTO service_bootstrap (note) VALUES ('каркас сервиса оповещений');

-- +goose Down
DROP TABLE IF EXISTS service_bootstrap;
