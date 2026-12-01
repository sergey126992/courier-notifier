-- Очередь разбора отказов. Внешнего ключа на notifications нет:
-- запись переживает очистку журнала.

-- +goose Up
CREATE TABLE dlq_entries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    notification_id bigint NOT NULL,
    channel varchar(16) NOT NULL,
    state varchar(16) NOT NULL DEFAULT 'open',
    event_id uuid NOT NULL,
    event_type varchar(64) NOT NULL,
    order_id bigint,
    recipient_id bigint NOT NULL,
    recipient_role varchar(16) NOT NULL,
    error_class varchar(32),
    error_code varchar(64),
    attempts smallint NOT NULL DEFAULT 0,
    correlation_id varchar(128),
    failed_at timestamptz NOT NULL,
    replay_count integer NOT NULL DEFAULT 0,
    last_replayed_at timestamptz,
    resolved_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT dlq_entries_state_check
        CHECK (state IN ('open', 'replayed', 'resolved')),
    CONSTRAINT dlq_entries_channel_check
        CHECK (channel IN ('email', 'push', 'telegram')),
    CONSTRAINT dlq_entries_attempts_check CHECK (attempts >= 0),
    CONSTRAINT dlq_entries_replay_count_check CHECK (replay_count >= 0),
    CONSTRAINT dlq_entries_notification_channel_unique
        UNIQUE (notification_id, channel)
);

CREATE INDEX dlq_entries_state_failed_at_index
    ON dlq_entries (state, failed_at);
CREATE INDEX dlq_entries_resolved_at_index
    ON dlq_entries (resolved_at);
CREATE INDEX dlq_entries_channel_failed_at_index
    ON dlq_entries (channel, failed_at DESC);

COMMENT ON TABLE dlq_entries IS
    'Снимок отказа без тела сообщения и персональных данных; запись переживает очистку журнала';

-- +goose Down
DROP TABLE IF EXISTS dlq_entries;
