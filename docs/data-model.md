# Модель данных сервиса оповещений

| Поле | Значение |
|---|---|
| Статус | принято |
| Дата | 2026-11 |
| Источник истины | `migrations/*.sql`: SQL-файлы встроены в бинарник и применяются подкомандой `notifier migrate` |
| Связанные документы | [README](../README.md), [ADR-0001. Архитектура](adr/ADR-0001-архитектура.md), [Архитектура](architecture.md) |

## Назначение модели

У сервиса собственная база PostgreSQL 18: таблиц монолита он не читает и не
меняет. Схема собирается миграциями `migrations/00001…00013_*.sql`, у каждой
миграции есть парный `down`; приложение базу на старте не меняет.

Схема закрывает три задачи:

- журнал уведомлений и попыток — что отправляется, в каком состоянии и с
  какой попытки;
- идемпотентность — обработанные входящие сообщения, ключи дедупликации и
  очередь обратных событий;
- данные получателя — контакты, привязки каналов, предпочтения, токены
  устройств и токены привязки Telegram.

Имена таблиц, индексов и ограничений ниже совпадают с миграциями: их наличие
проверяет guard-тест `tests/integration/guard_test.go` (29 индексов,
28 ограничений, ровно два внешних ключа).

## Таблицы

### `service_bootstrap` (00001)

Служебная таблица каркаса: доказывает, что механизм миграций применяет и
откатывает изменения. Бизнес-нагрузки не несёт.

- Поля: `id` (identity), `note text NOT NULL`, `created_at timestamptz`.
- Ограничения: первичный ключ.

### `notifications` (00002)

Журнал уведомлений: одна строка — одно уведомление по паре «событие —
получатель — канал». Строка не переписывается по существу: меняются только
состояние, счётчик попыток и план повтора, а факты события остаются прежними.

- Поля: `event_id uuid NOT NULL`, `correlation_id`, `order_id`,
  `tracking_code varchar(32) NOT NULL`, `recipient_id bigint NOT NULL`,
  `recipient_role`, `channel`, `event_type`, `template`, `status` (по
  умолчанию `created`), `attempts`, `last_error_code`, `sent_at`,
  `next_attempt_at`, `deferred_until`, `fallback_from_notification_id`,
  `created_at`, `updated_at`.
- Ограничения: `notifications_event_recipient_channel_unique` —
  `UNIQUE (event_id, recipient_id, channel)`; `notifications_status_check`
  (`created`, `queued`, `sent`, `error`, `failed`);
  `notifications_channel_check` (`email`, `push`, `telegram`);
  `notifications_recipient_role_check` (`sender`, `courier`, `dispatcher`,
  `admin`); `notifications_attempts_check` (`attempts >= 0`).
- Индексы: `notifications_status_created_at_index (status, created_at)`,
  `notifications_order_id_index (order_id)`,
  `notifications_deferred_until_index (deferred_until) WHERE deferred_until IS NOT NULL`,
  `notifications_next_attempt_at_index (next_attempt_at) WHERE next_attempt_at IS NOT NULL AND status IN ('created', 'error')`.
- `fallback_from_notification_id` — ссылка на предыдущее уведомление цепочки
  замещения; внешнего ключа нет.

### `notification_attempts` (00003)

История попыток отправки. Строки только добавляются, `updated_at` нет.

- Поля: `notification_id`, `attempt`, `status`, `error_class`, `error_code`,
  `error_message`, `provider_code`, `created_at`.
- Ограничения: `notification_attempts_notification_attempt_unique` —
  `UNIQUE (notification_id, attempt)`; `notification_attempts_attempt_check`
  (`attempt > 0`); `notification_attempts_status_check` (`sent`, `error`,
  `failed`); внешний ключ `notification_id → notifications (id)` с каскадным
  удалением.
- Индексы: `notification_attempts_created_at_index (created_at)`.
- `error_message` — безопасный текст причины без email, телефонов и токенов.

### `notification_dedup` (00004)

Ключ дедупликации события на пару «получатель — канал». Захватывается до
эффекта, поэтому повторная доставка не создаёт вторую строку журнала.

- Поля: `event_id uuid NOT NULL`, `recipient_id bigint NOT NULL`, `channel`,
  `notification_id`, `created_at`.
- Ограничения: `notification_dedup_event_recipient_channel_unique` —
  `UNIQUE (event_id, recipient_id, channel)`; `notification_dedup_channel_check`
  (`email`, `push`, `telegram`).
- Индексы: `notification_dedup_created_at_index (created_at)`.
- `notification_id` — логическая ссылка на журнал без внешнего ключа.

### `inbox_messages` (00005)

Обработанные входящие сообщения: одна запись на пару «сообщение —
потребитель». Терминальное состояние (`processed`, `skipped`, `invalid`)
закрывает запись.

- Поля: `message_id uuid NOT NULL`, `consumer`, `stream`, `status` (по
  умолчанию `accepted`), `error_code`, `received_at`, `processed_at`,
  `created_at`.
- Ограничения: `inbox_messages_message_consumer_unique` —
  `UNIQUE (message_id, consumer)`; `inbox_messages_status_check` (`accepted`,
  `processed`, `skipped`, `invalid`).
- Индексы: `inbox_messages_created_at_index (created_at)`.

### `outbox_messages` (00006)

Очередь обратных событий. `published_at` выставляется только после
подтверждения публикации брокером.

- Поля: `message_id uuid` (по умолчанию `gen_random_uuid()`), `event_type`,
  `schema_version`, `aggregate_type`, `aggregate_id`, `payload jsonb NOT NULL`,
  `correlation_id`, `published_at`, `attempts`, `last_error`, `available_at`
  (по умолчанию `now()`), `created_at`.
- Ограничения: `outbox_messages_message_id_unique` —
  `UNIQUE (message_id)`; `outbox_messages_attempts_check` (`attempts >= 0`).
- Индексы: `outbox_messages_pending_index (available_at, created_at, id) WHERE published_at IS NULL`
  — частичный, только по неопубликованным.
- `last_error` — технический код или безопасный текст без персональных данных.

### `recipient_contacts` (00007)

Контакт получателя, одна строка на пользователя. Единственное место хранения
email получателя.

- Поля: `user_id bigint` (первичный ключ), `email varchar(320) NOT NULL`,
  `locale varchar(8) NOT NULL`, `source_event_id`, `created_at`, `updated_at`.
- Ограничения: первичный ключ `user_id`.
- Индексы: `recipient_contacts_updated_at_index (updated_at)`.
- Запись обновляется upsert-ом по `user_id`; `source_event_id` показывает
  последнее событие контакта.

### `channel_bindings` (00008)

Привязки каналов: одна действующая привязка на пару «пользователь — канал».

- Поля: `user_id`, `channel`, `address varchar(512) NOT NULL`, `verified_at`,
  `revoked_at`, `created_at`, `updated_at`.
- Ограничения: `channel_bindings_channel_check` (`email`, `push`, `telegram`);
  `channel_bindings_address_check` (`address <> ''`); частичный уникальный
  индекс `channel_bindings_active_unique (user_id, channel) WHERE revoked_at IS NULL`.
- Индексы: `channel_bindings_user_id_index (user_id)`.
- `address` — персональные данные, включая `chat_id` Telegram; в логи и
  ответы API не выводится.

### `push_messages` (00009)

Журнал отправок тестового push: отправленное сообщение не переписывается.

- Поля: `notification_id`, `recipient_id bigint NOT NULL`, `template`,
  `body text NOT NULL`, `sent_at`, `created_at`.
- Ограничения: внешний ключ `notification_id → notifications (id)` с
  обнулением при удалении (`ON DELETE SET NULL`).
- Индексы: `push_messages_recipient_created_index (recipient_id, created_at DESC)`.

### `dlq_entries` (00010)

Рабочая запись разбора отказа: снимок отказа без тела сообщения и
персональных данных. Одна запись на пару «уведомление — канал».

- Поля: `notification_id bigint NOT NULL`, `channel`, `state` (по умолчанию
  `open`), `event_id`, `event_type`, `order_id`, `recipient_id`,
  `recipient_role`, `error_class`, `error_code`, `attempts`, `correlation_id`,
  `failed_at timestamptz NOT NULL`, `replay_count`, `last_replayed_at`,
  `resolved_at`, `created_at`, `updated_at`.
- Ограничения: `dlq_entries_notification_channel_unique` —
  `UNIQUE (notification_id, channel)`; `dlq_entries_state_check` (`open`,
  `replayed`, `resolved`); `dlq_entries_channel_check` (`email`, `push`,
  `telegram`); `dlq_entries_attempts_check` и
  `dlq_entries_replay_count_check` (не меньше нуля).
- Индексы: `dlq_entries_state_failed_at_index (state, failed_at)`,
  `dlq_entries_resolved_at_index (resolved_at)`,
  `dlq_entries_channel_failed_at_index (channel, failed_at DESC)`.
- Внешнего ключа на `notifications` нет: запись разбора переживает очистку
  журнала.

### `notification_preferences` (00011)

Предпочтения получателя по типу события: состав каналов, окно тихих часов,
локаль, признак критичности.

- Поля: `user_id`, `event_type`, `channels jsonb NOT NULL`,
  `quiet_hours jsonb`, `locale varchar(8) NOT NULL`, `critical_override` (по
  умолчанию `false`), `created_at`, `updated_at`.
- Ограничения: `notification_preferences_user_event_unique` —
  `UNIQUE (user_id, event_type)`;
  `notification_preferences_channels_array_check` (`jsonb_typeof(channels) = 'array'`);
  `notification_preferences_quiet_hours_object_check` (`quiet_hours` пуст или
  объект).
- Индексы: `notification_preferences_user_id_index (user_id)`.
- Первичный ключ — суррогатный `id`, а не пара `(user_id, event_type)`;
  уникальность пары держит отдельное ограничение.

### `device_tokens` (00012)

Токены устройств для push. Полный токен нужен только отправке, в журнал
пишется `fingerprint`.

- Поля: `user_id`, `token varchar(512) NOT NULL`, `fingerprint`, `platform`,
  `locale`, `app_version`, `last_seen_at timestamptz NOT NULL`, `revoked_at`,
  `created_at`, `updated_at`.
- Ограничения: `device_tokens_token_unique` — `UNIQUE (token)`;
  `device_tokens_token_check` (`token <> ''`).
- Индексы: `device_tokens_user_id_active_index (user_id) WHERE revoked_at IS NULL`,
  `device_tokens_platform_index (platform)`.

### `telegram_link_tokens` (00013)

Одноразовые токены привязки Telegram: хранится SHA-256-хеш, открытого
значения в базе нет.

- Поля: `user_id`, `token_hash varchar(64) NOT NULL`,
  `expires_at timestamptz NOT NULL`, `used_at`, `created_at`.
- Ограничения: `telegram_link_tokens_token_hash_unique` —
  `UNIQUE (token_hash)`; `telegram_link_tokens_token_hash_check`
  (`token_hash <> ''`).
- Индексы: `telegram_link_tokens_user_created_index (user_id, created_at DESC)`,
  `telegram_link_tokens_expires_at_index (expires_at)`.

Таблицы `push_messages`, `notification_preferences`, `device_tokens` и
`telegram_link_tokens` используются реализованными репозиториями
`internal/infra/postgres/push.go`, `preferences.go`, `device_tokens.go` и
`telegram.go`; каналы push и Telegram и настройки получателя подключены к
сценариям приёма, отправки и служебного API.

## Инварианты и как их держит база

| Инвариант | Чем защищён |
|---|---|
| Один эффект на пару «событие — получатель — канал» | уникальные `notifications_event_recipient_channel_unique` и `notification_dedup_event_recipient_channel_unique`; проверок «есть ли уже» перед вставкой нет — конфликт разрешает база через `ON CONFLICT DO NOTHING` |
| Повторная доставка не даёт второго эффекта | `inbox_messages_message_consumer_unique` плюс ключ дедупликации в одной транзакции с эффектом |
| Состояние уведомления — из закрытого перечня | `notifications_status_check`; допустимость конкретного перехода проверяет домен |
| Попытка уникальна в пределах уведомления и не нулевая | `notification_attempts_notification_attempt_unique`, `notification_attempts_attempt_check` |
| `published_at` появляется только после подтверждения публикации | порядок в коде: `MarkPublished` вызывается после `Ack`; база хранит момент, но не запрещает выставить его раньше |
| Одна действующая привязка канала | частичный уникальный индекс `channel_bindings_active_unique` |
| Одна запись разбора на пару «уведомление — канал» | `dlq_entries_notification_channel_unique` |
| Токен устройства уникален | `device_tokens_token_unique` |
| Хеш токена привязки уникален | `telegram_link_tokens_token_hash_unique` |
| Форма гибких значений предпочтений | `notification_preferences_channels_array_check`, `notification_preferences_quiet_hours_object_check` |
| Счётчики не отрицательны | `notifications_attempts_check`, `outbox_messages_attempts_check`, `dlq_entries_attempts_check`, `dlq_entries_replay_count_check` |
| Внешних ключей на таблицы монолита нет | guard-тест сверяет полный список внешних ключей: их ровно два, оба внутри собственной схемы |

## Порядок «ключ дедупликации → эффект → подтверждение»

```
BEGIN
  INSERT inbox_messages (message_id, consumer)             -- занять ключ
  INSERT notification_dedup (event_id, recipient, channel) -- ключ дедупликации
  INSERT notifications (... status = 'created')            -- эффект
COMMIT
ACK
```

- Порядок обязателен: ключи занимаются до эффекта, иначе две доставки создадут
  две строки журнала.
- Все вставки — в одной транзакции; `inbox_messages` и `notification_dedup`
  вставляются через `ON CONFLICT DO NOTHING`, пустой результат — нормальный
  исход «пропущено», второго эффекта нет.
- Подтверждение входящего сообщения выполняется только после `COMMIT`:
  падение между `COMMIT` и `ACK` даёт повторную доставку, её отсекают Inbox и
  ключ дедупликации; падение до `COMMIT` возвращает сообщение брокеру.
- Синхронизация контакта устроена так же: Inbox и upsert `recipient_contacts`
  по `user_id` в одной транзакции, повтор не создаёт вторую строку.

## Правила пачек: `FOR UPDATE SKIP LOCKED` и «не раньше момента»

- Пачка уведомлений (`ClaimReady`): `SELECT` по `status IN ('created', 'error')`
  с условиями `next_attempt_at IS NULL OR next_attempt_at <= now()` и
  `deferred_until IS NULL OR deferred_until <= now()`, порядок
  `COALESCE(next_attempt_at, created_at), created_at, id`, `LIMIT` и
  `FOR UPDATE SKIP LOCKED`; в той же транзакции — `UPDATE` в
  `status = 'queued'` с увеличением `attempts` и сбросом `next_attempt_at`,
  затем `COMMIT`.
- Пачка Outbox (`ListPending`): `WHERE published_at IS NULL AND available_at <= now()`,
  порядок `available_at, created_at, id`, `FOR UPDATE SKIP LOCKED`; метод
  вызывается только внутри транзакции.
- Блокировка строк держится до `COMMIT`, поэтому два процесса забирают разные
  строки, а не одну и ту же.
- «Не раньше момента»: `next_attempt_at` — повтор по backoff или `retry_after`
  провайдера, `deferred_until` — отложенная отправка (тихие часы),
  `available_at` — готовность обратного события к повторной публикации. Пока
  момент в будущем, строку не выбирают; частичные индексы
  `notifications_next_attempt_at_index`, `notifications_deferred_until_index` и
  `outbox_messages_pending_index` держат выборку узкой.
- Сеть (SMTP, провайдер push, публикация в брокер) вызывается вне транзакции:
  долгий вызов не держит блокировку строки.

## Внешние ключи

- На таблицы монолита внешних ключей нет: `order_id`, `recipient_id` и
  `user_id` — идентификаторы из события или из данных получателя, а не ссылки
  на чужую схему.
- Внутри своей схемы внешних ключей ровно два:
  `notification_attempts.notification_id → notifications` с каскадным удалением
  и `push_messages.notification_id → notifications` с обнулением.
- Сознательно без внешнего ключа: `notification_dedup.notification_id`
  (логическая ссылка на журнал), `notifications.fallback_from_notification_id`
  (ссылка внутри цепочки замещения), `dlq_entries.notification_id` (запись
  разбора переживает очистку журнала).
- Guard-тест падает, если внешних ключей стало больше или меньше двух.

## Персональные данные

- Адреса и идентификаторы каналов — только в `recipient_contacts.email` и
  `channel_bindings.address` (включая `chat_id` Telegram); в журналах,
  метриках и текстах ошибок их нет.
- Полный push-токен — только `device_tokens.token`; в журнал пишется
  `fingerprint`.
- Токен привязки Telegram хранится только хешем — `telegram_link_tokens.token_hash`.
- Тексты причин (`notification_attempts.error_message`,
  `outbox_messages.last_error`) пишутся без email, телефонов и токенов.
- В `dlq_entries` лежит снимок отказа без тела сообщения и персональных данных.
- Тело отправленного тестового push остаётся в `push_messages.body`; строки
  этого журнала только добавляются.

## Сроки хранения

Сроки заданы в этом разделе; очистку выполняет подкоманда `purge`
по расписанию.

| Данные | Срок | Что происходит при очистке |
|---|---|---|
| `inbox_messages`, `notification_dedup` | 30 дней | удаляются записи старше срока |
| `notifications`, `notification_attempts` | 90 дней | попытки уходят каскадом вместе с уведомлением |
| `push_messages` | 30 дней | удаляются старые записи журнала push |
| `dlq_entries` | по конфигурации | срок задаётся настройкой, а не константой |

Сроки задаются переменными `NOTIFIER_RETENTION_*`; `notifier purge` удаляет
записи старше срока, `--dry-run` только показывает объём. Из `dlq_entries`
удаляются только разрешённые записи (`resolved`). Записи `dlq_entries`
переживают очистку журнала уведомлений: внешнего ключа нет.

## Что проверяет домен, а не база

Гибкие значения и часть бизнес-правил проверяются доменом; база держит только
форму. Это осознанное расхождение: возможности `CHECK` по `jsonb` ограничены, а
правила должны проверяться тестами без базы.

| Правило | Где проверяется |
|---|---|
| Состав каналов в `channels`: допустимые каналы, дубликаты, выключенные каналы | домен `NewPreference` и `Policy.ResolvePreference`; база — только `jsonb_typeof(channels) = 'array'` |
| Форма окна тихих часов: границы, окно через полночь, таймзона | домен `QuietHours`; база — только «объект или NULL» |
| Значение локали | домен `Locale.Valid` и умолчание `DefaultLocale`; база — только длина `varchar(8)` |
| Критичность события и обязательность email для критичного | домен `IsCriticalEvent` и `NewPreference`; колонка `critical_override` хранится, но правило в базе не выражено |
| Соответствие шаблона паре «тип события — канал» | домен `NewNotification`; база хранит `template` строкой |
| Переходы состояний уведомления | домен `Take`, `MarkSent`, `MarkError`, `Fail`, `RetryManually`; база проверяет только перечень состояний |
| Роль получателя в `dlq_entries` | домен `RecipientRole.Valid`; в `dlq_entries` проверки роли нет, в `notifications` она есть |

## Проверка схемы

- `tests/integration/guard_test.go` проверяет по именам 29 индексов (уникальность
  и частичность), 28 ограничений (по типу) и полный список внешних ключей;
  удаление индекса или проверки из миграции делает тест красным.
- Интеграционные тесты на PostgreSQL 18 покрывают применение и откат миграций,
  работу репозиториев, транзакции и выборку пачек без пересечений.
- Команды: `make migrate`, `make migrate-status`, `make test-integration`.
