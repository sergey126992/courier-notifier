-- Предпочтения получателя по типу события.

-- +goose Up
CREATE TABLE notification_preferences (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL,
    event_type varchar(64) NOT NULL,
    channels jsonb NOT NULL,
    quiet_hours jsonb,
    locale varchar(8) NOT NULL,
    critical_override boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT notification_preferences_user_event_unique
        UNIQUE (user_id, event_type),
    CONSTRAINT notification_preferences_channels_array_check
        CHECK (jsonb_typeof(channels) = 'array'),
    CONSTRAINT notification_preferences_quiet_hours_object_check
        CHECK (quiet_hours IS NULL OR jsonb_typeof(quiet_hours) = 'object')
);

CREATE INDEX notification_preferences_user_id_index
    ON notification_preferences (user_id);

COMMENT ON TABLE notification_preferences IS
    'Состав каналов проверяет домен; база держит только форму jsonb';

-- +goose Down
DROP TABLE IF EXISTS notification_preferences;
