# Демонстрация сервиса оповещений для PowerShell: девять шагов без правок «на ходу».
#
# Требуется поднятый стенд (make up) и применённые миграции (make migrate).
param(
    [string]$Api = "http://127.0.0.1:8082",
    [string]$Mailpit = "http://127.0.0.1:8026",
    [string]$RabbitApi = "http://127.0.0.1:15673/api",
    [string]$Token = "local-service-token",
    [long]$OrderId = 910001,
    [long]$SenderId = 900000,
    [long]$CourierId = 900001
)

$ErrorActionPreference = "Stop"
$compose = @("compose", "-f", "deploy/docker-compose.yml", "--env-file", "deploy/.env.example", "--profile", "standalone")

function Step([string]$Title) { Write-Host "`n== $Title" }

# RequireActive проверяет режим сервиса: демонстрация и проверка имеют смысл
# только при включённой отправке и публикации обратных событий.
function RequireActive {
    $health = curl.exe -s "$Api/health"
    if ($health -notmatch '"sender_enabled":true') {
        Write-Host "отправка выключена: задайте NOTIFIER_SENDER_ENABLED=true и NOTIFIER_PUBLISH_REVERSE_EVENTS=true"
        exit 1
    }
    if ($health -notmatch '"publish_reverse_events":true') {
        Write-Host "публикация обратных событий выключена: задайте NOTIFIER_PUBLISH_REVERSE_EVENTS=true"
        exit 1
    }
}

function Notifier {
    param([Parameter(ValueFromRemainingArguments = $true)][string[]]$Arguments)
    & docker @compose exec -T notifier-api /notifier @Arguments
}

# StandReverseQueue заводит на стенде очередь для обратных событий: сервис их
# публикует, но подписчика в стенде нет, и без привязки брокер вернул бы no-route.
function StandReverseQueue {
    $auth = "notifier:notifier"
    curl.exe -s -o NUL -u $auth -X PUT -H "Content-Type: application/json" `
        -d '{\"durable\":true}' "$RabbitApi/queues/%2F/stand.reverse-events" | Out-Null
    curl.exe -s -o NUL -u $auth -X POST -H "Content-Type: application/json" `
        -d '{\"routing_key\":\"notifications.#\",\"arguments\":{}}' `
        "$RabbitApi/bindings/%2F/e/events/q/stand.reverse-events" | Out-Null
}

function Sql([string]$Query) {
    (& docker @compose exec -T postgres psql -U notifier -d notifier -tAc $Query) -join ""
}

Step "1. Стенд и миграции"
RequireActive
$health = Invoke-RestMethod "$Api/health"
$health | ConvertTo-Json -Compress

Step "2. Демо-данные: контакты, токены устройств, настройки"
StandReverseQueue
Get-Content scripts/seed.sql -Raw | & docker @compose exec -T postgres psql -U notifier -d notifier -q
"контактов: $(Sql 'SELECT count(*) FROM recipient_contacts')"

Step "3. Событие доставки заказа"
Notifier emit --event order.delivered --order-id $OrderId --sender-id $SenderId --courier-id $CourierId
Start-Sleep -Seconds 3
"строк журнала: $(Sql "SELECT count(*) FROM notifications WHERE order_id = $OrderId")"

Step "4. Письмо в локальном ящике"
$total = 0
for ($attempt = 1; $attempt -le 10; $attempt++) {
    $messages = Invoke-RestMethod "$Mailpit/api/v1/messages"
    $total = $messages.total
    if ($total -gt 0) { break }
    Start-Sleep -Seconds 1
}
"писем в Mailpit: $total"

Step "5. Обратное событие в Outbox"
"опубликовано: $(Sql "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$OrderId' AND published_at IS NOT NULL")"

Step "6. Повтор того же события не даёт дубля"
$eventId = Sql "SELECT event_id FROM notifications WHERE order_id = $OrderId ORDER BY id LIMIT 1"
Notifier emit --event order.delivered --order-id $OrderId --sender-id $SenderId --courier-id $CourierId --event-id $eventId.Trim()
Start-Sleep -Seconds 2
"строк журнала после повтора: $(Sql "SELECT count(*) FROM notifications WHERE order_id = $OrderId")"

Step "7. Терминальный отказ и очередь отказов"
Notifier emit --event order.delivered --order-id ($OrderId + 1) --sender-id 900050 --courier-id 900050
Start-Sleep -Seconds 3
"записей отказов: $(Sql "SELECT count(*) FROM dlq_entries WHERE state = 'open'")"

Step "8. Остановка брокера и восстановление"
& docker @compose stop rabbitmq | Out-Null
"брокер остановлен; живость: $(curl.exe -s -o NUL -w "%{http_code}" "$Api/health")"
& docker @compose start rabbitmq | Out-Null
# Ждём именно готовности: сразу после старта брокера сервис ещё переподключается.
for ($attempt = 1; $attempt -le 60; $attempt++) {
    if ((curl.exe -s -o NUL -w "%{http_code}" "$Api/health") -eq "200") { break }
    Start-Sleep -Seconds 1
}
"брокер поднят; живость: $(curl.exe -s -o NUL -w "%{http_code}" "$Api/health")"

Step "9. Метрики и состояние"
"метрики: $(curl.exe -s -o NUL -w "%{http_code}" -H "Authorization: Bearer $Token" "$Api/metrics") (включаются NOTIFIER_METRICS_ENABLED=true)"
curl.exe -s -H "Authorization: Bearer $Token" "$Api/metrics" | Select-String -Pattern '^notifications_(sent_total|failed_total)\{' 
curl.exe -s "$Api/ready"
""
