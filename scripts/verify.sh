#!/usr/bin/env sh
# Проверка сквозного сценария: событие → строка журнала → письмо → обратное
# событие → отказ в очереди → повтор → остановка и восстановление брокера.
#
# Скрипт ничего не меняет в коде и базе, кроме собственных событий проверки.
# Проверки считают приращения, поэтому повторный запуск на том же стенде даёт
# те же результаты. Код возврата 0 — сценарий прошёл, 1 — есть расхождение.
set -eu

# Git Bash (MSYS) иначе переписывает аргументы вида /notifier в путь Windows.
export MSYS_NO_PATHCONV=1

COMPOSE=${COMPOSE:-"docker compose -f deploy/docker-compose.yml --env-file deploy/.env.example --profile standalone"}
API=${API:-http://127.0.0.1:8082}
MAILPIT=${MAILPIT:-http://127.0.0.1:8026}
TOKEN=${TOKEN:-local-service-token}
RABBITMQ_API=${RABBITMQ_API:-http://127.0.0.1:15673/api}
RABBITMQ_USER=${RABBITMQ_USER:-notifier}
RABBITMQ_PASSWORD=${RABBITMQ_PASSWORD:-notifier}
ORDER_ID=${ORDER_ID:-920001}

failures=0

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
    $COMPOSE exec -T postgres psql -U notifier -d notifier -tAc "$1" | tr -d ' '
}

check() {
    if [ "$2" = "$3" ]; then
        echo "ok   $1: $2"
    else
        echo "FAIL $1: получено «$2», ожидалось «$3»"
        failures=$((failures + 1))
    fi
}

# wait_for ждёт значение не дольше указанного числа секунд: без «сна вместо проверки».
wait_for() {
    description=$1
    query=$2
    expected=$3
    limit=${4:-30}
    attempt=1
    value=
    while [ "$attempt" -le "$limit" ]; do
        value=$(sql "$query")
        if [ "$value" = "$expected" ]; then
            check "$description" "$value" "$expected"
            return 0
        fi
        attempt=$((attempt + 1))
        sleep 1
    done
    check "$description" "$value" "$expected"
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

mail_total() {
    curl -fsS "$MAILPIT/api/v1/messages" | grep -o '"total":[0-9]*' | head -n 1 | cut -d: -f2 || echo 0
}

require_active
reverse_queue

echo "== событие и строка журнала"
# У получателя 900000 в демо-настройках выбран только email, поэтому у события
# доставки ровно одна новая строка журнала.
mail_before=$(mail_total)
rows_before=$(sql "SELECT count(*) FROM notifications WHERE order_id = $ORDER_ID")
sent_before=$(sql "SELECT count(*) FROM notifications WHERE order_id = $ORDER_ID AND status = 'sent'")
outbox_before=$(sql "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$ORDER_ID'")
outbox_pub_before=$(sql "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$ORDER_ID' AND published_at IS NOT NULL")
dlq_before=$(sql "SELECT count(*) FROM dlq_entries WHERE state = 'open'")

notifier emit --event order.delivered --order-id "$ORDER_ID" --sender-id 900000 --courier-id 900001
wait_for "строка журнала создана" "SELECT count(*) FROM notifications WHERE order_id = $ORDER_ID" "$((rows_before + 1))"
wait_for "строка отправлена" "SELECT count(*) FROM notifications WHERE order_id = $ORDER_ID AND status = 'sent'" "$((sent_before + 1))"

echo "== письмо и обратное событие"
mail_after=$mail_before
attempt=1
while [ "$attempt" -le 60 ] && [ "$mail_after" -le "$mail_before" ]; do
    mail_after=$(mail_total)
    attempt=$((attempt + 1))
    sleep 1
done
if [ "$mail_after" -gt "$mail_before" ]; then
    check "письмо в Mailpit" "получено" "получено"
else
    check "письмо в Mailpit" "нет" "получено"
fi

wait_for "обратное событие записано" "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$ORDER_ID'" "$((outbox_before + 1))"
# Публикация идёт пачками, поэтому ожидание дольше.
wait_for "обратное событие опубликовано" "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$ORDER_ID' AND published_at IS NOT NULL" "$((outbox_pub_before + 1))" 120

echo "== отказ канала и повтор записи очереди"
notifier emit --event order.delivered --order-id "$((ORDER_ID + 1))" --sender-id 900060 --courier-id 900060
wait_for "запись очереди отказов" "SELECT count(*) FROM dlq_entries WHERE state = 'open'" "$((dlq_before + 1))"
DLQ_ID=$(sql "SELECT id FROM dlq_entries WHERE state = 'open' AND recipient_id = 900060 ORDER BY id DESC LIMIT 1")
curl -fsS -X POST -H "Authorization: Bearer $TOKEN" "$API/api/v1/dlq/$DLQ_ID/replay" >/dev/null
check "повтор записи отказов" "$(sql "SELECT state FROM dlq_entries WHERE id = $DLQ_ID")" "replayed"

echo "== остановка и восстановление брокера"
$COMPOSE stop rabbitmq >/dev/null
health=$(curl -s -o /dev/null -w '%{http_code}' "$API/health" || true)
check "живость при остановленном брокере" "$health" "503"
$COMPOSE start rabbitmq >/dev/null
sleep 10
rows_recover=$(sql "SELECT count(*) FROM notifications WHERE order_id = $((ORDER_ID + 2))")
notifier emit --event order.delivered --order-id "$((ORDER_ID + 2))" --sender-id 900000 --courier-id 900001
wait_for "событие после восстановления" "SELECT count(*) FROM notifications WHERE order_id = $((ORDER_ID + 2))" "$((rows_recover + 1))" 60

echo
if [ "$failures" -eq 0 ]; then
    echo "сценарий пройден"
    exit 0
fi

echo "расхождений: $failures"
exit 1
