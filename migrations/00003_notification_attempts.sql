-- Попытки отправки: только добавление, без updated_at.

-- +goose Up
CREATE TABLE notification_attempts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    notification_id bigint NOT NULL
        REFERENCES notifications (id) ON DELETE CASCADE,
    attempt smallint NOT NULL,
    status varchar(16) NOT NULL,
    error_class varchar(32),
    error_code varchar(64),
    error_message text,
    provider_code varchar(64),
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT notification_attempts_attempt_check CHECK (attempt > 0),
    CONSTRAINT notification_attempts_status_check
        CHECK (status IN ('sent', 'error', 'failed')),
    CONSTRAINT notification_attempts_notification_attempt_unique
        UNIQUE (notification_id, attempt)
);

CREATE INDEX notification_attempts_created_at_index
    ON notification_attempts (created_at);

COMMENT ON TABLE notification_attempts IS
    'История попыток отправки: строки только добавляются и не переписываются';
COMMENT ON COLUMN notification_attempts.error_message IS
    'Безопасный текст причины без email, телефонов и токенов';

-- +goose Down
DROP TABLE IF EXISTS notification_attempts;
