-- Обработанные входящие сообщения: одна запись на пару «сообщение — потребитель».

-- +goose Up
CREATE TABLE inbox_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    message_id uuid NOT NULL,
    consumer varchar(64) NOT NULL,
    stream varchar(128) NOT NULL,
    status varchar(16) NOT NULL DEFAULT 'accepted',
    error_code varchar(64),
    received_at timestamptz NOT NULL DEFAULT now(),
    processed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT inbox_messages_status_check
        CHECK (status IN ('accepted', 'processed', 'skipped', 'invalid')),
    CONSTRAINT inbox_messages_message_consumer_unique
        UNIQUE (message_id, consumer)
);

CREATE INDEX inbox_messages_created_at_index
    ON inbox_messages (created_at);

COMMENT ON TABLE inbox_messages IS
    'Inbox сервиса. Порядок: захват ключа → эффект → подтверждение; повторная доставка не даёт второго эффекта';

-- +goose Down
DROP TABLE IF EXISTS inbox_messages;
