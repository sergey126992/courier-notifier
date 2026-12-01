-- Контакты получателей: единственная строка на пользователя.

-- +goose Up
CREATE TABLE recipient_contacts (
    user_id bigint PRIMARY KEY,
    email varchar(320) NOT NULL,
    locale varchar(8) NOT NULL,
    source_event_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX recipient_contacts_updated_at_index
    ON recipient_contacts (updated_at);

COMMENT ON TABLE recipient_contacts IS
    'Единственное место хранения email получателя; email не попадает в журналы и ошибки';

-- +goose Down
DROP TABLE IF EXISTS recipient_contacts;
