-- Журнал тестового push: только добавление.

-- +goose Up
CREATE TABLE push_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    notification_id bigint
        REFERENCES notifications (id) ON DELETE SET NULL,
    recipient_id bigint NOT NULL,
    template varchar(64) NOT NULL,
    body text NOT NULL,
    sent_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX push_messages_recipient_created_index
    ON push_messages (recipient_id, created_at DESC);

COMMENT ON TABLE push_messages IS
    'Журнал отправок тестового push: отправленное сообщение не переписывается';

-- +goose Down
DROP TABLE IF EXISTS push_messages;
