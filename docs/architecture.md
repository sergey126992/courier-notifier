# Архитектура сервиса оповещений

Документ описывает фактическое устройство `courier-notifier`: слои и правило
зависимостей, путь события от брокера до канала и обратного события,
транзакции приёма и итога попытки, состояния уведомления и записи отказа.
Диаграммы даны в Mermaid и читаются прямо в репозитории.

Границы сервиса — в [ADR-0001](adr/ADR-0001-архитектура.md), выбор
библиотек — в [ADR-0002](adr/ADR-0002-стек-сервиса.md). Модель таблиц — в
[модели данных](data-model.md).

## Слои и правило зависимостей

| Каталог | Ответственность |
|---|---|
| `cmd/notifier` | сборка зависимостей, разбор подкоманды, запуск роли |
| `internal/config` | чтение окружения, значения по умолчанию, проверка совместимости настроек |
| `internal/domain` | состояния и переходы, матрица каналов, backoff, коды ошибок, шаблоны |
| `internal/app` | сценарии: приём события, отправка, Outbox, DLQ, сравнение, очистка |
| `internal/ports` | интерфейсы репозиториев, брокера, отправки, часов, транзакций |
| `internal/infra` | `postgres`, `amqp`, `mail`, `push`, `fcm`, `telegram`, `contracts` |
| `internal/transport/http` | роутер Gin, DTO, `problem+json`, авторизация, пагинация |
| `internal/worker` | потребитель с ручным подтверждением и корректной остановкой |
| `internal/observability` | журнал по белому списку, метрики, проверки состояния |

Правило зависимостей:

```mermaid
flowchart LR
  cmd["cmd/notifier"] --> app["internal/app"]
  cmd --> infra["internal/infra"]
  cmd --> transport["internal/transport/http"]
  transport --> app
  app --> domain["internal/domain"]
  app --> ports["internal/ports"]
  infra --> ports
  infra --> domain
  worker["internal/worker"] --> app
  worker --> ports
  observability["internal/observability"] --> ports
```

- `domain` не импортирует `net/http`, `database/sql`, gin, pgx, amqp и другие
  слои;
- `app` не импортирует `infra`, `transport`, `worker` и драйверы;
- `ports` не зависит от реализаций;
- `infra` не импортирует транспорт, `transport` — инфраструктуру.

Правило проверяет тест `tests/arch`, который разбирает импорты через
`go/parser`; отдельная проверка подтверждает, что детектор ловит нарушение.

Роли запускаются из одного статического бинарника: `serve`, `consume`,
`send`, `outbox`, `scheduler`, `dlq`, `telegram`, `purge`, `check`,
`compare`, `emit`, `migrate`, `version`, `help`. Зависимости создаются в
`cmd/notifier` и передаются конструкторами; глобального состояния нет.

`emit` — утилита проверок и нагрузочных прогонов: собирает конверт по общей
схеме в `internal/app/emit` и публикует его существующим публикатором. В базу
сервиса она ничего не пишет. Поддерживаются только типы, для которых есть
общая JSON Schema; `order.cancelled` схемой не описан, поэтому `emit`
завершается кодом `2`.

## Поток события

```mermaid
flowchart TD
  mono["Монолит"] -->|"order.* / user.contact_changed"| ex["exchange events"]
  ex -->|"orders.#"| qo["events.orders.notifier"]
  ex -->|"contacts.#"| qc["events.contacts.notifier"]
  qo --> consumer["Потребитель"]
  qc --> consumer
  consumer -->|"tx: inbox + dedup + журнал"| db[("PostgreSQL")]
  consumer -->|"ACK после COMMIT"| qo
  consumer -->|"ACK после COMMIT"| qc
  db --> scheduler["Планировщик"]
  scheduler -->|"пачка готовых строк"| sender["Сценарий отправки"]
  sender -->|"email / push / telegram"| provider["Канал и провайдер"]
  sender -->|"tx: статус + попытка + DLQ + Outbox"| db
  db --> publisher["Публикатор Outbox"]
  publisher -->|"notification.sent / notification.failed"| exout["exchange events"]
  exout -->|"notifications.#"| mono
  qo -.->|"TTL или исчерпаны попытки"| dlx["exchange events.dlx"]
  qc -.->|"TTL или исчерпаны попытки"| dlx
  dlx --> dlq["notifications.dlq"]
  dlq -.->|"notifier dlq redrive"| ex
```

Ключ публикации строится как «домен и полный тип события»: `order.delivered`
→ `orders.order.delivered`, `user.contact_changed` →
`contacts.user.contact_changed`. Соответствие префикса и домена задаётся
`NOTIFIER_RABBITMQ_ROUTING` и по умолчанию совпадает с топологией монолита.

## Транзакция приёма: Inbox → дедупликация → журнал

```mermaid
sequenceDiagram
  autonumber
  participant B as Брокер
  participant C as Потребитель
  participant V as Проверка контракта
  participant DB as PostgreSQL
  participant P as Сценарий события
  B->>C: сообщение
  C->>V: разобрать конверт
  alt контракт неизвестен или невалиден
    V-->>C: invalid
    C->>DB: tx: inbox invalid
    C->>B: ACK
  else контракт валиден
    V-->>C: типизированное событие
    C->>P: Process
    P->>DB: BEGIN
    P->>DB: INSERT inbox_messages (message_id, consumer)
    alt сообщение уже обработано
      P->>DB: запись Inbox уже есть, эффекта нет
      P->>DB: COMMIT
      C->>B: ACK
    else новое сообщение
      loop роль получателя и канал
        P->>DB: INSERT notification_dedup (event_id, recipient_id, channel)
        P->>DB: INSERT notifications
      end
      P->>DB: UPDATE inbox processed
      P->>DB: COMMIT
      C->>B: ACK
    end
  end
```

Свойства транзакции:

- ключ дедупликации захватывается **до** вставки строки журнала, поэтому
  повтор и параллельная обработка не создают второй строки;
- уникальные индексы `inbox_messages`, `notification_dedup` и `notifications`
  — последняя линия защиты, а не единственная;
- подтверждение брокеру идёт после `COMMIT`; падение между `COMMIT` и `ACK`
  приводит к повторной доставке, которую отсекает Inbox;
- невалидное событие не роняет потребителя: оно подтверждается и получает
  статус `invalid` с кодом причины.

## Итог попытки отправки

```mermaid
sequenceDiagram
  autonumber
  participant S as Планировщик
  participant P as Поллер
  participant DB as PostgreSQL
  participant CH as Канал
  participant H as Побочные эффекты
  S->>P: RunOnce
  P->>DB: ClaimReady: пачка готовых строк
  loop каждая строка отдельно
    P->>DB: created/error → queued
    P->>CH: отправка вне транзакции
    alt успех
      CH-->>P: nil
    else инфраструктурный сбой
      CH-->>P: ошибка
    else бизнес-отказ или ошибка программы
      CH-->>P: ошибка
    end
    P->>DB: BEGIN
    P->>DB: статус + notification_attempts
    P->>H: dlq_entries и outbox_messages
    H->>DB: запись в той же транзакции
    P->>DB: COMMIT
  end
```

Важно:

- сеть вызывается **вне** транзакции, чтобы не держать блокировки на время
  ответа провайдера;
- каждая строка пачки фиксируется отдельной транзакцией: сбой одной не
  прерывает проход, паника ограничена рамками строки;
- `dlq_entries` и `outbox_messages` пишутся в той же транзакции, что и
  итоговый статус, — «отказ без записи» и «статус без обратного события»
  невозможны.

## Состояния уведомления

```mermaid
stateDiagram-v2
  [*] --> created: событие и канал
  created --> queued: поллер взял строку
  created --> failed: каналы недоступны сразу
  queued --> sent: канал принял сообщение
  queued --> error: инфраструктурный сбой
  queued --> failed: бизнес-отказ, ошибка программы или контракта
  error --> queued: повтор по next_attempt_at
  error --> failed: попытки исчерпаны
  failed --> error: ручной повтор через API или DLQ
  sent --> [*]
```

- `created` — строка создана и ещё не бралась в работу; при тихих часах
  заполняется `deferred_until`;
- `queued` — попытка началась; параллельная отправка той же строки
  исключается сменой статуса;
- `error` — назначен момент следующего повтора, строка снова готова;
- `failed` — терминальное состояние до ручного повтора;
- `sent` — терминальное состояние, повтор отклоняется.

Замещение канала создаёт **новую** строку следующего канала в транзакции
отказа и ссылается на неудачную через `fallback_from_notification_id`.
Замещение запускают только коды из `NOTIFIER_FALLBACK_ERROR_CODES`; глубина
ограничена `NOTIFIER_MAX_FALLBACK_DEPTH`.

## Запись отказа

```mermaid
stateDiagram-v2
  [*] --> open: failed в транзакции итога
  open --> replayed: POST /api/v1/dlq/:id/replay
  replayed --> open: повторный терминальный отказ
  open --> resolved: канал успешно отправил
  replayed --> resolved: канал успешно отправил
  resolved --> [*]
```

- запись одна на пару «уведомление — канал» (уникальный индекс);
- снимок отказа не содержит тела сообщения и персональных данных;
- Open запись — рабочая единица разбора, а не второй журнал: повтор
  возвращает **ту же** строку `notifications` в `error`;
- отсутствие действующего токена устройства (`NOTIFICATION_PUSH_TOKEN_MISSING`)
  не создаёт запись очереди; заменяется ли канал следующим, решает
  `NOTIFIER_FALLBACK_ERROR_CODES`;
- запись переживает очистку журнала по сроку, но ручной повтор тогда
  отклоняется как «не найдено».

Аварийная очередь **брокера** (`notifications.dlq`) — отдельный механизм:
туда попадают сообщения, истёкшие по `x-message-ttl` или исчерпавшие
`x-attempt`, а возвращает их `notifier dlq redrive`.

## Outbox обратных событий

```mermaid
flowchart LR
  fin["Транзакция итога попытки"] -->|"INSERT outbox_messages, published_at = NULL"| out[("outbox_messages")]
  out -->|"аренда пачки на время прохода"| pub["Публикатор"]
  pub -->|"Publish без подтверждения"| br["Брокер"]
  br -->|"confirm"| pub
  pub -->|"UPDATE published_at"| out
  pub -->|"сбой публикации"| retry["attempts + 1, available_at по backoff"]
  retry --> out
```

- строка Outbox пишется вместе со статусом; недоступный брокер не отменяет
  отправку уведомления;
- `published_at` выставляется только после подтверждения брокером; падение до
  подтверждения оставляет строку в очереди;
- пачка арендуется на время прохода, поэтому два публикатора не берут одну
  строку;
- неудачная публикация увеличивает `attempts` и переносит `available_at` по
  ряду пауз; непубликуемое событие (нарушение контракта) помечается без серии
  повторов;
- при `PUBLISH_REVERSE_EVENTS=false` писатель не создаёт строк вовсе.

## Почему так

| Вопрос | Ответ | Где видно |
|---|---|---|
| Почему один бинарник | одинаковый код и проверки у всех ролей, один образ | [ADR-0010](adr/ADR-0010-подкоманды-единого-бинарника.md) |
| Почему Inbox и уникальные индексы | повторная доставка не должна давать второй эффект | [ADR-0005](adr/ADR-0005-идемпотентность-через-ключи.md), миграции 00004–00005 |
| Почему ACK после COMMIT | потеря эффекта при падении между фиксацией и подтверждением | [ADR-0004](adr/ADR-0004-подтверждение-после-фиксации.md), `internal/worker/consumer.go` |
| Почему DLQ — таблица | причина отказа живёт рядом с журналом, тело сообщения не нужно | [ADR-0008](adr/ADR-0008-очередь-отказов-как-рабочий-список.md), миграция 00010 |
| Почему Outbox | публикация не должна зависеть от доступности брокера в момент отправки | [ADR-0007](adr/ADR-0007-outbox-обратных-событий.md), миграция 00006 |
| Почему явный SQL | нужны `SKIP LOCKED`, частичные индексы и предсказуемые планы | [ADR-0006](adr/ADR-0006-явный-sql-вместо-orm.md) |
| Почему брокер, а не второе хранилище | монолит уже публикует события в брокер; Redis не нужен | [ADR-0003](adr/ADR-0003-брокер-вместо-второго-хранилища.md) |
| Почему теневой режим зеркалит итог | сверка журналов до переключения без второго отправителя | `internal/app/sending/scenario.go` |
