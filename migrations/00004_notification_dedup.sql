-- Ключ дедупликации события на пару «получатель — канал».

-- +goose Up
CREATE TABLE notification_dedup (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id uuid NOT NULL,
    recipient_id bigint NOT NULL,
    channel varchar(16) NOT NULL,
    notification_id bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT notification_dedup_event_recipient_channel_unique
        UNIQUE (event_id, recipient_id, channel),
    CONSTRAINT notification_dedup_channel_check
        CHECK (channel IN ('email', 'push', 'telegram'))
);

CREATE INDEX notification_dedup_created_at_index
    ON notification_dedup (created_at);

COMMENT ON TABLE notification_dedup IS
    'Ключ дедупликации захватывается до эффекта; внешнего ключа на журнал нет';

-- +goose Down
DROP TABLE IF EXISTS notification_dedup;
