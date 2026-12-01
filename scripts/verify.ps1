# Проверка сквозного сценария для PowerShell: событие → строка журнала →
# письмо → обратное событие → отказ в очереди → повтор → брокер стоп/старт.
#
# Проверки считают приращения, поэтому повторный запуск на том же стенде даёт
# те же результаты. Код возврата 0 — сценарий прошёл, 1 — есть расхождение.
param(
    [string]$Api = "http://127.0.0.1:8082",
    [string]$Mailpit = "http://127.0.0.1:8026",
    [string]$RabbitApi = "http://127.0.0.1:15673/api",
    [string]$Token = "local-service-token",
    [long]$OrderId = 920001
)

$ErrorActionPreference = "Stop"
$compose = @("compose", "-f", "deploy/docker-compose.yml", "--env-file", "deploy/.env.example", "--profile", "standalone")
$failures = 0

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

function Sql([string]$Query) {
    ((& docker @compose exec -T postgres psql -U notifier -d notifier -tAc $Query) -join "").Trim()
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

function Check([string]$Name, [string]$Actual, [string]$Expected) {
    if ($Actual -eq $Expected) {
        Write-Host "ok   ${Name}: $Actual"
        return
    }

    Write-Host "FAIL ${Name}: получено «$Actual», ожидалось «$Expected»"
    $script:failures++
}

# WaitFor ждёт значение не дольше указанного числа секунд: без «сна вместо проверки».
function WaitFor([string]$Name, [string]$Query, [string]$Expected, [int]$Limit = 30) {
    $value = ""
    for ($attempt = 1; $attempt -le $Limit; $attempt++) {
        $value = Sql $Query
        if ($value -eq $Expected) { break }
        Start-Sleep -Seconds 1
    }
    Check $Name $value $Expected
}

function MailTotal {
    try { return [int](Invoke-RestMethod "$Mailpit/api/v1/messages").total } catch { return 0 }
}

RequireActive
StandReverseQueue

Write-Host "== событие и строка журнала"
# У получателя 900000 в демо-настройках выбран только email, поэтому у события
# доставки ровно одна новая строка журнала.
$mailBefore = MailTotal
$rowsBefore = [int](Sql "SELECT count(*) FROM notifications WHERE order_id = $OrderId")
$sentBefore = [int](Sql "SELECT count(*) FROM notifications WHERE order_id = $OrderId AND status = 'sent'")
$outboxBefore = [int](Sql "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$OrderId'")
$outboxPubBefore = [int](Sql "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$OrderId' AND published_at IS NOT NULL")
$dlqBefore = [int](Sql "SELECT count(*) FROM dlq_entries WHERE state = 'open'")

Notifier emit --event order.delivered --order-id $OrderId --sender-id 900000 --courier-id 900001
WaitFor "строка журнала создана" "SELECT count(*) FROM notifications WHERE order_id = $OrderId" "$($rowsBefore + 1)"
WaitFor "строка отправлена" "SELECT count(*) FROM notifications WHERE order_id = $OrderId AND status = 'sent'" "$($sentBefore + 1)"

Write-Host "== письмо и обратное событие"
$mailAfter = $mailBefore
for ($attempt = 1; $attempt -le 60 -and $mailAfter -le $mailBefore; $attempt++) {
    Start-Sleep -Seconds 1
    $mailAfter = MailTotal
}
Check "письмо в Mailpit" $(if ($mailAfter -gt $mailBefore) { "получено" } else { "нет" }) "получено"

WaitFor "обратное событие записано" "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$OrderId'" "$($outboxBefore + 1)"
# Публикация идёт пачками, поэтому ожидание дольше.
WaitFor "обратное событие опубликовано" "SELECT count(*) FROM outbox_messages WHERE payload->>'order_id' = '$OrderId' AND published_at IS NOT NULL" "$($outboxPubBefore + 1)" 120

Write-Host "== отказ канала и повтор записи очереди"
Notifier emit --event order.delivered --order-id ($OrderId + 1) --sender-id 900060 --courier-id 900060
WaitFor "запись очереди отказов" "SELECT count(*) FROM dlq_entries WHERE state = 'open'" "$($dlqBefore + 1)"
$dlqId = Sql "SELECT id FROM dlq_entries WHERE state = 'open' AND recipient_id = 900060 ORDER BY id DESC LIMIT 1"
Invoke-RestMethod -Method Post -Headers @{ Authorization = "Bearer $Token" } "$Api/api/v1/dlq/$dlqId/replay" | Out-Null
Check "повтор записи отказов" (Sql "SELECT state FROM dlq_entries WHERE id = $dlqId") "replayed"

Write-Host "== остановка и восстановление брокера"
& docker @compose stop rabbitmq | Out-Null
$status = (curl.exe -s -o NUL -w "%{http_code}" "$Api/health")
Check "живость при остановленном брокере" "$status" "503"
& docker @compose start rabbitmq | Out-Null
Start-Sleep -Seconds 10
$rowsRecover = [int](Sql "SELECT count(*) FROM notifications WHERE order_id = $($OrderId + 2)")
Notifier emit --event order.delivered --order-id ($OrderId + 2) --sender-id 900000 --courier-id 900001
WaitFor "событие после восстановления" "SELECT count(*) FROM notifications WHERE order_id = $($OrderId + 2)" "$($rowsRecover + 1)" 60

if ($failures -eq 0) {
    Write-Host "`nсценарий пройден"
    exit 0
}

Write-Host "`nрасхождений: $failures"
exit 1
