-- Очередь обратных событий сервиса.

-- +goose Up
CREATE TABLE outbox_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    message_id uuid NOT NULL DEFAULT gen_random_uuid(),
    event_type varchar(64) NOT NULL,
    schema_version varchar(16) NOT NULL,
    aggregate_type varchar(32) NOT NULL,
    aggregate_id bigint NOT NULL,
    payload jsonb NOT NULL,
    correlation_id varchar(128),
    published_at timestamptz,
    attempts smallint NOT NULL DEFAULT 0,
    last_error text,
    available_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT outbox_messages_message_id_unique UNIQUE (message_id),
    CONSTRAINT outbox_messages_attempts_check CHECK (attempts >= 0)
);

CREATE INDEX outbox_messages_pending_index
    ON outbox_messages (available_at, created_at, id)
    WHERE published_at IS NULL;

COMMENT ON TABLE outbox_messages IS
    'Обратные события: published_at выставляется только после подтверждения публикации';
COMMENT ON COLUMN outbox_messages.last_error IS
    'Технический код или безопасный текст причины без персональных данных';

-- +goose Down
DROP TABLE IF EXISTS outbox_messages;
