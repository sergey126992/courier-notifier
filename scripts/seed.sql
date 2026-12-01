-- Демонстрационные данные сервиса оповещений.
--
-- Наполняются контакты получателей, токены устройств и настройки одного
-- получателя: без контактов канал email отвечает «получатель неизвестен».
-- Скрипт идемпотентен: повторный запуск обновляет те же строки.
--
-- Запуск: make seed (или psql из контейнера postgres).

-- Отправители 900000…900049 и курьеры 900000…900019 получают адрес.
INSERT INTO recipient_contacts (user_id, email, locale)
SELECT value, 'recipient-' || value || '@example.test', 'ru'
FROM generate_series(900000, 900049) AS value
ON CONFLICT (user_id) DO UPDATE
SET email = EXCLUDED.email,
    locale = EXCLUDED.locale,
    updated_at = now();

-- Токены устройств курьеров: канал push находит активный токен.
INSERT INTO device_tokens (user_id, token, fingerprint, platform, locale, app_version, last_seen_at)
SELECT value,
       'demo-token-' || value,
       'demo-fp-' || value,
       'android',
       'ru',
       '1.0.0',
       now()
FROM generate_series(900000, 900019) AS value
ON CONFLICT (token) DO UPDATE
SET last_seen_at = now(),
    revoked_at = NULL,
    updated_at = now();

-- Настройки получателя: только email, остальные каналы не выбраны.
INSERT INTO notification_preferences (user_id, event_type, channels, locale)
VALUES (900000, 'order.delivered', '["email"]'::jsonb, 'ru')
ON CONFLICT (user_id, event_type) DO UPDATE
SET channels = EXCLUDED.channels,
    locale = EXCLUDED.locale,
    updated_at = now();
