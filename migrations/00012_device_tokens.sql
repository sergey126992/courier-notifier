-- Токены устройств для push.

-- +goose Up
CREATE TABLE device_tokens (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL,
    token varchar(512) NOT NULL,
    fingerprint varchar(64) NOT NULL,
    platform varchar(32) NOT NULL,
    locale varchar(8),
    app_version varchar(32),
    last_seen_at timestamptz NOT NULL,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT device_tokens_token_unique UNIQUE (token),
    CONSTRAINT device_tokens_token_check CHECK (token <> '')
);

CREATE INDEX device_tokens_user_id_active_index
    ON device_tokens (user_id)
    WHERE revoked_at IS NULL;
CREATE INDEX device_tokens_platform_index
    ON device_tokens (platform);

COMMENT ON TABLE device_tokens IS
    'Полный токен нужен только для отправки; в журнал пишется fingerprint';

-- +goose Down
DROP TABLE IF EXISTS device_tokens;
