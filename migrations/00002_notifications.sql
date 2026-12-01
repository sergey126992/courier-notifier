-- Журнал уведомлений сервиса.
--
-- Порядок обработки события закреплён комментарием: захват ключа
-- дедупликации → эффект (строка журнала) → подтверждение входящего
-- сообщения. Строка журнала не переписывается: меняется только состояние.

-- +goose Up
CREATE TABLE notifications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id uuid NOT NULL,
    correlation_id varchar(128),
    order_id bigint,
    tracking_code varchar(32) NOT NULL,
    recipient_id bigint NOT NULL,
    recipient_role varchar(16) NOT NULL,
    channel varchar(16) NOT NULL,
    event_type varchar(64) NOT NULL,
    template varchar(64) NOT NULL,
    status varchar(16) NOT NULL DEFAULT 'created',
    attempts smallint NOT NULL DEFAULT 0,
    last_error_code varchar(64),
    sent_at timestamptz,
    next_attempt_at timestamptz,
    deferred_until timestamptz,
    fallback_from_notification_id bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT notifications_status_check
        CHECK (status IN ('created', 'queued', 'sent', 'error', 'failed')),
    CONSTRAINT notifications_channel_check
        CHECK (channel IN ('email', 'push', 'telegram')),
    CONSTRAINT notifications_recipient_role_check
        CHECK (recipient_role IN ('sender', 'courier', 'dispatcher', 'admin')),
    CONSTRAINT notifications_attempts_check CHECK (attempts >= 0),
    CONSTRAINT notifications_event_recipient_channel_unique
        UNIQUE (event_id, recipient_id, channel)
);

CREATE INDEX notifications_status_created_at_index
    ON notifications (status, created_at);
CREATE INDEX notifications_order_id_index
    ON notifications (order_id);
CREATE INDEX notifications_deferred_until_index
    ON notifications (deferred_until)
    WHERE deferred_until IS NOT NULL;
CREATE INDEX notifications_next_attempt_at_index
    ON notifications (next_attempt_at)
    WHERE next_attempt_at IS NOT NULL AND status IN ('created', 'error');

COMMENT ON TABLE notifications IS
    'Журнал уведомлений. Порядок: захват ключа дедупликации → эффект → подтверждение; история не переписывается.';
COMMENT ON COLUMN notifications.recipient_id IS
    'Идентификатор получателя из события; внешнего ключа на таблицы монолита нет';
COMMENT ON COLUMN notifications.fallback_from_notification_id IS
    'Ссылка на предыдущее уведомление цепочки замещения; внешнего ключа нет';

-- +goose Down
DROP TABLE IF EXISTS notifications;
