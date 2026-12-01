#!/usr/bin/env sh
# Демонстрация сервиса оповещений: девять шагов без правок «на ходу».
#
# Требуется поднятый стенд (make up) и применённые миграции (make migrate).
# Скрипт только вызывает существующие подкоманды и читает открытые адреса.
set -eu

# Git Bash (MSYS) иначе переписывает аргументы вида /notifier в путь Windows.
export MSYS_NO_PATHCONV=1

COMPOSE=${COMPOSE:-"docker compose -f deploy/docker-compose.yml --env-file deploy/.env.example --profile standalone"}
API=${API:-http://127.0.0.1:8082}
MAILPIT=${MAILPIT:-http://127.0.0.1:8026}
RABBITMQ_API=${RABBITMQ_API:-http://127.0.0.1:15673/api}
RABBITMQ_USER=${RABBITMQ_USER:-notifier}
RABBITMQ_PASSWORD=${RABBITMQ_PASSWORD:-notifier}
TOKEN=${TOKEN:-local-service-token}
ORDER_ID=${ORDER_ID:-910001}
SENDER_ID=${SENDER_ID:-900000}
COURIER_ID=${COURIER_ID:-900001}

step() {
    printf '\n== %s\n' "$1"
}

# require_active проверяет режим сервиса: демонстрация и проверка имеют смысл
# только при включённой отправке и публикации обратных событий.
require_active() {
    health=$(curl -fsS "$API/health")
    case "$health" in
        *'"sender_enabled":true'*) ;;
        *)
            echo "отправка выключена: задайте NOTIFIER_SENDER_ENABLED=true и NOTIFIER_PUBLISH_REVERSE_EVENTS=true"
            exit 1
            ;;
    esac
    case "$health" in
        *'"publish_reverse_events":true'*) ;;
        *)
            echo "публикация обратных событий выключена: задайте NOTIFIER_PUBLISH_REVERSE_EVENTS=true"
            exit 1
            ;;
    esac
}

notifier() {
    $COMPOSE exec -T notifier-api /notifier "$@"
}

sql() {
    $COMPOSE exec -T postgres psql -U notifier -d notifier -tAc "$1"
}

# reverse_queue заводит на стенде очередь для обратных событий: сервис их
# публикует, но подписчика в стенде нет, и без привязки брокер вернул бы no-route.
reverse_queue() {
    curl -fsS -u "$RABBITMQ_USER:$RABBITMQ_PASSWORD" -X PUT -H 'Content-Type: application/json' \
        -d '{"durable":true}' "$RABBITMQ_API/queues/%2F/stand.reverse-events" >/dev/null || true
    curl -fsS -u "$RABBITMQ_USER:$RABBITMQ_PASSWORD" -X POST -H 'Content-Type: application/json' \
        -d '{"routing_key":"notifications.#","arguments":{}}' \
        "$RABBITMQ_API/bindings/%2F/e/events/q/stand.reverse-events" >/dev/null || true
}

step "1. Стенд и миграции"
require_active
curl -fsS "$API/health" >/dev/null
echo "состояние: $(curl -fsS "$API/health")"

step "2. Демо-данные: контакты, токены устройств, настройки"
$COMPOSE exec -T postgres psql -U notifier -d notifier -q < scripts/seed.sql
reverse_queue
echo "контактов: $(sql 'SELECT count(*) FROM recipient_contacts')"

step "3. Событие доставки заказа"
notifier emit --event order.delivered --order-id "$ORDER_ID" --sender-id "$SENDER_ID" --courier-id "$COURIER_ID"
sleep 3
echo "строк журнала: $(sql "SELECT count(*) FROM notifications WHERE order_id = $ORDER_ID")"

step "4. Письмо в локальном ящике"
curl -fsS "$MAILPIT/api/v1/messages" | head -c 300
echo
echo "писем: $(curl -fsS "$MAILPIT/api/v1/messages" | grep -o '"total":[0-9]*' || true)"

step "5. Обратное событие в Outbox"
sleep 5
echo "записано: $(sql "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$ORDER_ID'")"
echo "опубликовано: $(sql "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$ORDER_ID' AND published_at IS NOT NULL")"

step "6. Повтор того же события не даёт дубля"
EVENT_ID=$(sql "SELECT event_id FROM notifications WHERE order_id = $ORDER_ID ORDER BY id LIMIT 1")
notifier emit --event order.delivered --order-id "$ORDER_ID" --sender-id "$SENDER_ID" --courier-id "$COURIER_ID" --event-id "$EVENT_ID"
sleep 2
echo "строк журнала после повтора: $(sql "SELECT count(*) FROM notifications WHERE order_id = $ORDER_ID")"

step "7. Терминальный отказ и очередь отказов"
notifier emit --event order.delivered --order-id "$((ORDER_ID + 1))" --sender-id 900050 --courier-id 900050
sleep 3
echo "записей отказов: $(sql "SELECT count(*) FROM dlq_entries WHERE state = 'open'")"

step "8. Остановка брокера и восстановление"
$COMPOSE stop rabbitmq >/dev/null
echo "брокер остановлен; состояние: $(curl -fsS "$API/health" || true)"
$COMPOSE start rabbitmq >/dev/null
# Ждём именно готовности: сразу после старта брокера сервис ещё переподключается.
attempt=1
while [ "$attempt" -le 60 ]; do
    if [ "$(curl -s -o /dev/null -w '%{http_code}' "$API/health")" = "200" ]; then
        break
    fi
    attempt=$((attempt + 1))
    sleep 1
done
echo "брокер поднят; состояние: $(curl -sS "$API/health" || true)"

step "9. Метрики и состояние"
echo "метрики: $(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOKEN" "$API/metrics") (включаются NOTIFIER_METRICS_ENABLED=true)"
curl -sS -H "Authorization: Bearer $TOKEN" "$API/metrics" | grep -E '^notifications_(sent_total|failed_total)' || true
curl -sS "$API/ready"
echo
