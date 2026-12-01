-- Одноразовые токены привязки Telegram: хранится хеш, а не значение.

-- +goose Up
CREATE TABLE telegram_link_tokens (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL,
    token_hash varchar(64) NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT telegram_link_tokens_token_hash_unique UNIQUE (token_hash),
    CONSTRAINT telegram_link_tokens_token_hash_check CHECK (token_hash <> '')
);

CREATE INDEX telegram_link_tokens_user_created_index
    ON telegram_link_tokens (user_id, created_at DESC);
CREATE INDEX telegram_link_tokens_expires_at_index
    ON telegram_link_tokens (expires_at);

COMMENT ON TABLE telegram_link_tokens IS
    'Хранится только SHA-256-хеш одноразового токена, открытого значения в базе нет';

-- +goose Down
DROP TABLE IF EXISTS telegram_link_tokens;
