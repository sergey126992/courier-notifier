-- Привязки каналов: одна активная привязка на пару «пользователь — канал».

-- +goose Up
CREATE TABLE channel_bindings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL,
    channel varchar(16) NOT NULL,
    address varchar(512) NOT NULL,
    verified_at timestamptz,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT channel_bindings_channel_check
        CHECK (channel IN ('email', 'push', 'telegram')),
    CONSTRAINT channel_bindings_address_check CHECK (address <> '')
);

CREATE UNIQUE INDEX channel_bindings_active_unique
    ON channel_bindings (user_id, channel)
    WHERE revoked_at IS NULL;
CREATE INDEX channel_bindings_user_id_index
    ON channel_bindings (user_id);

COMMENT ON TABLE channel_bindings IS
    'Адрес привязки — персональные данные: в логи и ответы API не выводится';

-- +goose Down
DROP TABLE IF EXISTS channel_bindings;
