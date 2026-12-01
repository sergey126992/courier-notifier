# Эксплуатация сервиса оповещений

Документ описывает запуск, настройки, фазы перехода, восстановление после
сбоев, откат, очистку данных, метрики, профилирование и сравнение журналов.
Устройство потока — в [архитектуре](architecture.md), таблицы — в
[модели данных](data-model.md).

Все примеры рассчитаны на POSIX-оболочку (Git Bash на Windows) и выполняются
из каталога `courier-notifier`. Для краткости:

```sh
export DC="docker compose -f deploy/docker-compose.yml --env-file deploy/.env.example --profile standalone"
export API=http://127.0.0.1:8082
export TOKEN=local-service-token
```

`TOKEN` совпадает со значением по умолчанию из `deploy/docker-compose.yml`.
В рабочем окружении токен задаётся только переменной `NOTIFIER_API_TOKEN`.

## Запуск

```sh
make up             # образ, стенд, ожидание 200 на /health
make migrate        # миграции отдельной командой
make ps             # состояние контейнеров
make logs           # журналы
make down           # остановить стенд, тома сохраняются
make seed           # демо-данные из scripts/seed.sql
make demo           # девять шагов показа (scripts/demo.sh; Windows — demo.ps1)
make verify         # сквозная проверка (scripts/verify.sh; Windows — verify.ps1)
make bench          # микро-замеры пакетов
make load-tool      # собрать k6 с расширением AMQP
make load           # нагрузочный прогон tests/load/orders.js
```

Стенд поднимает три роли одного образа: `notifier-api` (`serve`),
`notifier-worker` (`consume`) и `notifier-scheduler` (`scheduler`), а также
`postgres`, `rabbitmq` и `mailpit`. Приложение не мигрирует базу на старте.

Самопроверка окружения:

```sh
$DC exec -T notifier-api /notifier check
$DC exec -T notifier-api /notifier check --json
$DC exec -T notifier-api /notifier version
```

`check` проверяет конфигурацию, схемы контрактов, базу и объявление
топологии; при явном `--telegram` — доступ к Bot API. Коды: `0` — успех,
`2` — настройки, `3` — зависимость.

### Публикация события для проверок

`notifier emit` собирает валидный конверт в `internal/app/emit` и публикует его
существующим публикатором. В базу сервиса утилита ничего не пишет.

```sh
# событие заказа с назначенным курьером
$DC exec -T notifier-api /notifier emit \
  --event order.delivered --order-id 910001 --sender-id 900000 --courier-id 900001

# событие контактов: адрес нужен схеме и в журнал не пишется
$DC exec -T notifier-api /notifier emit \
  --event user.contact_changed --user-id 900000 --email recipient@example.test
```

- `--event` — тип события; по умолчанию `order.delivered`;
- для событий заказа обязательны `--order-id` и `--sender-id`; для
  `order.assigned`, `order.picked_up`, `order.delivered`, `order.failed`
  обязателен `--courier-id`;
- для `user.contact_changed` обязательны `--user-id` и `--email`;
- `--event-id`, `--correlation-id`, `--tracking-code`, `--locale` задают
  служебные поля; пустые значения создаются автоматически;
- `order.cancelled` не поддерживается: общей JSON Schema для него нет, команда
  завершается кодом `2`;
- ошибка публикации (брокер или схемы) — код `3`.

Демонстрация и сквозная проверка используют ту же команду:
`make demo`, `make verify`.

## Переменные окружения

Все настройки читаются только из окружения и проверяются целиком до создания
зависимостей. В сообщении об ошибке печатается имя переменной и причина, но не
значение. Полный список — в [`.env.example`](../.env.example); ниже —
операционно значимые переменные и значения по умолчанию.

### Ядро и подключения

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `NOTIFIER_ENV` | `development` | окружение; `production` требует `--allow-production` для миграций |
| `NOTIFIER_HTTP_PORT` | `8082` | порт HTTP API |
| `NOTIFIER_DB_DSN` | — | строка подключения к PostgreSQL |
| `NOTIFIER_RABBITMQ_URL` | — | адрес AMQP-брокера |
| `NOTIFIER_CONTRACTS_DIR` | — | каталог общих схем, монтируется только для чтения |
| `NOTIFIER_LOG_LEVEL` | `info` | уровень журнала |
| `NOTIFIER_SHUTDOWN_TIMEOUT` | `10s` | ожидание начатых сообщений при остановке |
| `NOTIFIER_DB_MAX_CONNS` / `NOTIFIER_DB_MIN_CONNS` | `10` / `0` | размер пула |
| `NOTIFIER_DB_MAX_CONN_LIFETIME` / `NOTIFIER_DB_MAX_CONN_IDLE_TIME` | `30m` / `5m` | время жизни соединения |
| `NOTIFIER_DB_CONNECT_TIMEOUT` / `NOTIFIER_DB_QUERY_TIMEOUT` | `5s` / `10s` | таймауты |
| `NOTIFIER_DB_CONNECT_ATTEMPTS` / `NOTIFIER_DB_CONNECT_RETRY_DELAY` | `5` / `500ms` | повторы подключения |
| `NOTIFIER_DB_BATCH_SIZE` | `50` | размер пачки операций |

### Брокер

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `NOTIFIER_RABBITMQ_VHOST` | `/` или путь из URL | виртуальный хост |
| `NOTIFIER_RABBITMQ_HEARTBEAT` | `30s` | heartbeat соединения |
| `NOTIFIER_RABBITMQ_CONNECT_TIMEOUT` | `5s` | установка соединения |
| `NOTIFIER_RABBITMQ_PUBLISH_TIMEOUT` | `10s` | ожидание подтверждения публикации |
| `NOTIFIER_RABBITMQ_PREFETCH` | `50` | одновременно неподтверждённых сообщений |
| `NOTIFIER_RABBITMQ_MESSAGE_TTL` | `300s` | срок жизни сообщения в рабочей очереди |
| `NOTIFIER_RABBITMQ_MAX_ATTEMPTS` | `5` | предел попыток обработки до обмена отказов |
| `NOTIFIER_RABBITMQ_EXCHANGE` / `NOTIFIER_RABBITMQ_DLX_EXCHANGE` | `events` / `events.dlx` | обмен событий и отказов |
| `NOTIFIER_RABBITMQ_DLQ_QUEUE` | `notifications.dlq` | аварийная очередь |
| `NOTIFIER_RABBITMQ_ORDERS_STREAM` / `..._CONTACTS_STREAM` | `events.orders` / `events.contacts` | потоки |
| `NOTIFIER_RABBITMQ_ORDERS_GROUP` / `..._CONTACTS_GROUP` | `notifier` / `notifier-contacts` | группы потребителя |
| `NOTIFIER_RABBITMQ_ROUTING` | `order=orders,courier=orders,user=contacts,notification=notifications` | префикс типа события → домен |
| `NOTIFIER_RABBITMQ_RECONNECT_MIN` / `..._RECONNECT_MAX` | `500ms` / `30s` | паузы переподключения |

### Режим перехода

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `NOTIFIER_SENDER_ENABLED` | `false` | разрешает вызовы каналов; `false` — теневой режим |
| `NOTIFIER_PUBLISH_REVERSE_EVENTS` | `false` | разрешает запись и публикацию обратных событий |

`PUBLISH_REVERSE_EVENTS=true` при `SENDER_ENABLED=false` — ошибка конфигурации:
процесс не стартует.

### Отправка и каналы

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `NOTIFIER_SEND_INTERVAL` | `5s` | пауза поллера отправки |
| `NOTIFIER_SEND_BATCH_SIZE` | `50` | строк за проход |
| `NOTIFIER_SEND_MAX_ATTEMPTS` | `5` | предел попыток отправки |
| `NOTIFIER_SEND_BACKOFF` | `10s,30s,60s,120s,300s` | паузы между попытками |
| `NOTIFIER_SEND_JITTER` | `0.2` | доля разброса паузы |
| `NOTIFIER_ATTEMPT_MESSAGE_LIMIT` | `200` | предел безопасного текста причины |
| `NOTIFIER_TRACKING_URL` | `https://kargo.ru/track/{tracking_code}` | ссылка трекинга с обязательной подстановкой |
| `NOTIFIER_SMTP_HOST` / `NOTIFIER_SMTP_PORT` | `127.0.0.1` / `1027` | SMTP; в стенде — `mailpit:1025` |
| `NOTIFIER_SMTP_TLS` | `none` | `none`, `starttls` или `tls` |
| `NOTIFIER_SMTP_TIMEOUT` | `10s` | таймаут подключения и передачи |
| `NOTIFIER_SMTP_FROM` | `notifier@kargo.local` | отправитель письма |
| `NOTIFIER_ENABLED_CHANNELS` | `email,push` | включённые каналы |
| `NOTIFIER_PUSH_PROVIDER` | `fake` | `fake` или `fcm`; неизвестное значение останавливает старт |
| `NOTIFIER_PUSH_FAKE_FAIL_RECIPIENTS` | пусто | получатели с детерминированным отказом фейкового push |
| `NOTIFIER_FCM_PROJECT_ID` / `..._CREDENTIALS_PATH` | пусто | реальный FCM |
| `NOTIFIER_TELEGRAM_BOT_TOKEN` / `..._USERNAME` | пусто | Telegram включается вместе с каналом |
| `NOTIFIER_TELEGRAM_UPDATES_MODE` | `polling` | `polling` или `webhook` |

### Настройки получателя

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `NOTIFIER_CHANNEL_PRIORITY` | `push,telegram,email` | порядок цепочки; email последний |
| `NOTIFIER_MAX_FALLBACK_DEPTH` | `3` | предел глубины замещения |
| `NOTIFIER_FALLBACK_ERROR_CODES` | стенд: `NOTIFICATION_CHANNEL_UNAVAILABLE,NOTIFICATION_PROVIDER_REJECTED` | коды, запускающие замещение; встроенное значение шире |
| `NOTIFIER_QUIET_HOURS_CHANNELS` | `push,telegram` | каналы, откладываемые тихими часами |
| `NOTIFIER_CRITICAL_EVENT_TYPES` | `order.delivered,order.failed` | события, которые тихие часы не откладывают |
| `NOTIFIER_DEFAULT_QUIET_TIMEZONE` | `Europe/Moscow` | часовой пояс по умолчанию |
| `NOTIFIER_SENDER_EVENT_TYPES` и наборы ролей | см. `.env.example` | какие типы событий доступны роли на экране настроек |

### Служебный API и метрики

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `NOTIFIER_API_TOKEN` | обязательна | сервисный токен; без него API не поднимается |
| `NOTIFIER_API_PAGE_LIMIT` / `NOTIFIER_API_MAX_PAGE_LIMIT` | `50` / `200` | размер страницы |
| `NOTIFIER_API_REQUEST_TIMEOUT` | `5s` | таймаут запроса |
| `NOTIFIER_API_BODY_LIMIT_BYTES` | `1048576` | предел тела запроса |
| `NOTIFIER_API_PROBLEM_TYPE_BASE` | `https://notifier.local/problems` | база типов `problem+json` |
| `NOTIFIER_METRICS_ENABLED` | `true` в коде; в `.env.example` — `false` | маршрут `/metrics` |
| `NOTIFIER_METRICS_SEND_BUCKETS` | `0.05,0.1,0.25,0.5,1,2,5,10` | границы гистограммы |
| `NOTIFIER_METRICS_SNAPSHOT_INTERVAL` / `..._TTL` | `15s` / `60s` | снимок тяжёлых метрик |

### Расписание, хранение, проверки

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `NOTIFIER_SCHEDULER_SEND_INTERVAL` | интервал отправки | пауза прохода отправки |
| `NOTIFIER_SCHEDULER_OUTBOX_INTERVAL` | интервал Outbox | пауза публикации |
| `NOTIFIER_SCHEDULER_PURGE_INTERVAL` | `1h` | пауза очистки |
| `NOTIFIER_SCHEDULER_SNAPSHOT_INTERVAL` | `15s` | пауза снимка метрик |
| `NOTIFIER_OUTBOX_INTERVAL` / `..._BATCH_SIZE` | `5s` / `50` | публикатор Outbox |
| `NOTIFIER_OUTBOX_MAX_ATTEMPTS` / `..._BACKOFF` | `5` / `5s,15s,60s,300s,900s` | повторы публикации |
| `NOTIFIER_OUTBOX_LEASE` | `1m` | аренда строк на проход |
| `NOTIFIER_DLQ_REDRIVE_BATCH` | `50` | сообщений за один `dlq redrive` |
| `NOTIFIER_RETENTION_DLQ` | `2160h` (90 суток) | срок хранения записей отказов |
| `NOTIFIER_RETENTION_INBOX` | `720h` (30 суток) | срок хранения Inbox |
| `NOTIFIER_RETENTION_NOTIFICATIONS` | `2160h` (90 суток) | срок хранения журнала |
| `NOTIFIER_RETENTION_PUSH` | `720h` (30 суток) | срок хранения журнала push |
| `NOTIFIER_RETENTION_DEDUP` | `720h` (30 суток) | срок хранения ключей дедупликации |
| `NOTIFIER_HEALTH_TIMEOUT` / `..._CACHE_TTL` | `2s` / `5s` | проверки и их кеш |
| `NOTIFIER_HEALTH_OUTBOX_AGE_THRESHOLD` | `5m` | порог возраста неопубликованного события |
| `NOTIFIER_HEALTH_PENDING_THRESHOLD` | `100` | порог неподтверждённых сообщений |
| `NOTIFIER_PPROF_ADDR` | `127.0.0.1:6060` | адрес сервера профилирования |

## Режимы и фазы перехода

Флаги режима — единственный способ сообщить, что сервис активен. При
`SENDER_ENABLED=false` каналы не вызываются, журнал зеркалит ожидаемый итог,
обратные события не пишутся.

| Фаза | Настройка | Что наблюдаем |
|---|---|---|
| A. Тень | `SENDER_ENABLED=false`, `PUBLISH_REVERSE_EVENTS=false` | журнал заполняется, письма и push идут только от прежнего сервиса |
| B. Сверка | те же флаги; прогон одного набора событий | `notifier compare` по журналам обеих баз, расхождения объяснены |
| C. Переключение | `SENDER_ENABLED=true`, `PUBLISH_REVERSE_EVENTS=true`; прежний сервис остановлен | один активный отправитель; обратные события публикует только новый сервис |
| D. Вывод | прежний сервис удалён из окружения | единственная реализация — новый сервис |

Проверка активного режима — по ответу состояния, а не по памяти оператора:

```sh
curl -s $API/health
```

В теле есть `mode.sender_enabled`, `mode.publish_reverse_events` и `version`
(версия сборки). Значения `true/true` допустимы только в фазе C–D и только при
остановленном прежнем сервисе. Версия также печатается в журнале старта
процесса и доступна командой `notifier version`.

### Проверка единственного отправителя

1. Остановите прежний сервис и убедитесь, что его процессы не пишут в брокер и
   почту.
2. Запустите новый сервис с `SENDER_ENABLED=true` и
   `PUBLISH_REVERSE_EVENTS=true`.
3. Проверьте `/health`: оба флага `true`; `status` — `ok`.
4. Убедитесь, что `outbox_messages` не растёт бесконечно: публикатор
   разбирает очередь.
5. Не запускайте прежний и новый сервис с разными группами потребителя: каждый
   получит копию события и отправит своё уведомление.

Попытка включить публикацию обратных событий при выключенной отправке
останавливает процесс на старте с ошибкой конфигурации.

## Восстановление после типовых сбоев

### Брокер недоступен

Признаки: `/health` → `503`, проверка `broker` в состоянии `down`; потребитель
переподключается с нарастающей паузой; `outbox_messages` копит
неопубликованные строки.

```sh
$DC stop rabbitmq
# ... сбой ...
$DC start rabbitmq
$DC exec -T notifier-api /notifier check
```

Сообщения в рабочих очередях сохраняются. Строки Outbox публикуются после
восстановления; `published_at` до подтверждения брокера не выставляется.
Сообщения, истёкшие по TTL или исчерпавшие попытки обработки, попадают в
`notifications.dlq`; после восстановления верните их:

```sh
$DC exec -T notifier-api /notifier dlq redrive --limit 50
```

### База данных недоступна

Признаки: `/health` → `503`, проверка `database`; отправка и публикация
останавливаются, потребитель возвращает сообщения в очередь с увеличением
счётчика попыток.

```sh
$DC stop postgres
$DC start postgres
$DC exec -T notifier-api /notifier migrate status
```

Долгий простой базы может исчерпать попытки обработки: такие сообщения уходят
в аварийную очередь брокера и возвращаются `dlq redrive`. Журнал и Outbox не
теряются: транзакции не фиксируются без базы.

### SMTP недоступен

Признаки: строки email переходят в `error`, растёт `attempts`, назначается
`next_attempt_at`; после исчерпания попыток — `failed` и запись `dlq_entries`.

```sh
$DC stop mailpit
# ... сбой ...
$DC start mailpit
```

После восстановления строки в `error` отправятся по расписанию. Терминально
неудачные строки повторяют вручную:

```sh
curl -s -X POST -H "Authorization: Bearer $TOKEN" \
  "$API/api/v1/notifications/<id>/retry"
```

Счётчик попыток при ручном повторе не сбрасывается: история остаётся
правдивой. Если строка уже исчерпала предел, при повторном сбое она снова
станет `failed`.

### Провайдер push или Telegram отказывает

- детерминированный отказ push воспроизводится списком
  `NOTIFIER_PUSH_FAKE_FAIL_RECIPIENTS`;
- замену канала запускают только коды, перечисленные в
  `NOTIFIER_FALLBACK_ERROR_CODES`; в стенде это
  `NOTIFICATION_CHANNEL_UNAVAILABLE` и `NOTIFICATION_PROVIDER_REJECTED`.
  Встроенное значение по умолчанию шире: оно добавляет Telegram-коды,
  `NOTIFICATION_DEVICE_UNREGISTERED`, `NOTIFICATION_PUSH_TOKEN_MISSING` и
  `PUSH_PROVIDER_REJECTED`;
- отказ, которого нет в списке, не заменяется: строка получает `failed`,
  создаётся запись `dlq_entries`; повтор —
  `POST /api/v1/dlq/<id>/replay`;
- коды вне списка замещения не «теряют» событие: терминальный отказ виден в
  журнале и очереди отказов.

## Порядок отката

Автоматического возврата на прежний сервис нет: откат выполняет оператор.

1. Остановите все роли нового сервиса, чтобы он не отправлял и не публиковал:

   ```sh
   $DC stop notifier-api notifier-worker notifier-scheduler
   ```

2. Запустите прежний сервис с его прежней группой потребителя и прежней базой.
3. Проверьте, что прежний сервис получает события и отправляет сообщения, а
   новый остановлен.
4. Не сливайте базы: история нового сервиса остаётся в его базе и служит
   материалом разбора.
5. События, накопленные в Outbox нового сервиса, не публикуются, пока он
   остановлен; статус от неактивного сервиса не уходит.

## Очистка данных

Очистка — осознанное действие; фоновой автоочистки, кроме задачи расписания,
нет.

```sh
$DC exec -T notifier-api /notifier purge --dry-run
$DC exec -T notifier-api /notifier purge
```

`purge --dry-run` только считает объём. Обычный запуск удаляет строки старше
сроков хранения и печатает количество по таблицам: `dlq`, `inbox`,
`notifications`, `push`, `dedup`.

| Что удаляется | Срок | Особенность |
|---|---|---|
| `notifications` | `NOTIFIER_RETENTION_NOTIFICATIONS` | попытки удаляются каскадом |
| `notification_dedup` | `NOTIFIER_RETENTION_DEDUP` | ключи старше срока |
| `inbox_messages` | `NOTIFIER_RETENTION_INBOX` | обработанные сообщения |
| `push_messages` | `NOTIFIER_RETENTION_PUSH` | журнал фейкового/реального push |
| `dlq_entries` | `NOTIFIER_RETENTION_DLQ` | разрешённые записи; открытые сохраняются |

Записи `dlq_entries` не имеют внешнего ключа на журнал и переживают очистку
уведомлений; ручной повтор после очистки журнала отклоняется как «не
найдено». Настройки получателя, привязки каналов и токены устройств очисткой
`purge` не затрагиваются.

## Метрики и пороги

`GET /metrics` отдаётся в формате Prometheus 0.0.4 под сервисным токеном и
только при `NOTIFIER_METRICS_ENABLED=true`; в стенде маршрут включают явно:

```sh
NOTIFIER_METRICS_ENABLED=true make up
curl -s -H "Authorization: Bearer $TOKEN" $API/metrics | grep -E '^notifications_'
```

| Метрика | Тип | Метки |
|---|---|---|
| `notifications_sent_total` | counter | `channel` |
| `notifications_failed_total` | counter | `channel` |
| `notifications_retried_total` | counter | `channel` |
| `notifications_send_duration_seconds` | histogram | `channel` |
| `notifications_http_requests_total` | counter | `route`, `method`, `status` |
| `notifications_http_request_duration_seconds` | histogram | `route`, `method` |
| `notifications_dlq_depth` | gauge | `channel`, `state` |
| `notifications_consumer_pending` | gauge | `queue` |
| `notifications_consumer_lag_seconds` | gauge | `queue` |
| `notifications_outbox_oldest_unpublished_seconds` | gauge | — |

Идентификаторы получателей и заказов в метки не попадают. Дорогие значения
(глубина DLQ, возраст Outbox) считаются задачей расписания и кешируются.

Пороги состояния:

- `NOTIFIER_HEALTH_OUTBOX_AGE_THRESHOLD` (`5m`) — превышение переводит
  `/health` в `degraded` с проверкой `outbox_age`;
- `NOTIFIER_HEALTH_PENDING_THRESHOLD` (`100`) — превышение переводит `/health`
  в `degraded` с проверкой `unacked`;
- проверки `contracts`, `database`, `broker` отвечают за доступность
  зависимостей; `topology` участвует в `/ready`.

`/health` возвращает `200` при `status: ok` и `503` при `status: degraded`.
Персональных данных, адресов и токенов в ответе нет.

## Нагрузка и замеры

Стенд, сценарий и измеренные результаты описаны в
[документе о нагрузке](performance/README.md). Сценарий —
`tests/load/orders.js`: он публикует поток событий заказов в обмен `events` и
параллельно читает журнал и метрики API.

```sh
make load-tool     # один раз: k6 с расширением AMQP в tests/load/bin/k6v1
make load          # прогон с параметрами по умолчанию
make load LOAD_RATE=20 LOAD_DURATION=90s LOAD_EVENT_MIX=delivered:60,created:25,assigned:15
make bench         # микро-бенчмарки пакетов
```

Параметры `make load`: `LOAD_RATE` (по умолчанию `20`), `LOAD_DURATION`
(`60s`), `LOAD_PRE_VUS`, `LOAD_MAX_VUS`, `LOAD_EVENT_MIX`,
`LOAD_ORDER_BASE`, `LOAD_SENDER_BASE`, `LOAD_COURIER_BASE`. Сценарию нужны
поднятый стенд и демо-данные (`make seed`), а также включённые отправка и
публикация обратных событий.

## Профилирование

Сервер `net/http/pprof` не поднимается сам: его включает флаг `--pprof` у
команд `serve` и `scheduler`, адрес берётся из `NOTIFIER_PPROF_ADDR`.
В стенде порт профилирования контейнера не опубликован, поэтому профиль
снимают локальным запуском или публикацией порта:

```sh
NOTIFIER_PPROF_ADDR=127.0.0.1:6060 go run ./cmd/notifier serve --pprof
curl -s http://127.0.0.1:6060/debug/pprof/
```

`notifier check --pprof` учитывает флаг: включённое профилирование в
`production` считается проблемой и завершает проверку с ошибкой.

## Сравнение журналов

```sh
$DC exec -T notifier-api /notifier compare \
  --primary-dsn "postgres://<прежняя-база>" \
  --secondary-dsn "postgres://notifier:notifier@postgres:5432/notifier?sslmode=disable" \
  --limit 1000
```

- `--primary-dsn` — журнал прежнего сервиса, `--secondary-dsn` — нового;
- сравниваются первые `--limit` строк таблицы `notifications` по идентификатору;
- ключ сравнения — `event_id`, `recipient_id`, `channel`; `template` и
  `status` сравниваются как значения;
- `--json` даёт машинно-читаемый отчёт, `--output <файл>` сохраняет его;
- код возврата `0` — журналы совпали, `1` — есть расхождения;
- в отчёт попадают только идентификаторы и технические поля, без адресов и
  тел сообщений.

## Журналы и завершение

- журнал — `log/slog` JSON в stderr; разрешены только `correlation_id`,
  `event_id`, `notification_id`, `order_id`, `recipient_id`, `channel`,
  `status`, `attempt`, `error_code`, `duration_ms`;
- `SIGINT`/`SIGTERM`: HTTP-сервер вызывает `Shutdown`, потребитель перестаёт
  брать новые сообщения и ждёт начатые; по истечении
  `NOTIFIER_SHUTDOWN_TIMEOUT` процесс завершается, а неподтверждённые
  сообщения брокер доставляет повторно;
- `docker compose stop` использует `stop_grace_period: 15s`, поэтому
  потребитель успевает дождаться начатых сообщений.
