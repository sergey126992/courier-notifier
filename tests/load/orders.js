// Нагрузочный сценарий сервиса оповещений.
//
// Публикует поток событий заказов в общий обмен брокера и, если задан токен
// служебного API, параллельно читает журнал и метрики. Персональных данных
// сценарий не отправляет: в событиях только идентификаторы.
//
// Параметры (переменные окружения):
//   BROKER_URL   — адрес брокера (amqp://…);
//   EXCHANGE     — обмен событий (по умолчанию events);
//   ROUTING      — префикс домена маршрутизации (по умолчанию orders);
//   EVENT_MIX    — состав событий, например delivered:70,created:30;
//   RATE         — событий в секунду (по умолчанию 10);
//   DURATION     — длительность прогона (по умолчанию 60s);
//   PRE_VUS / MAX_VUS — предвыделенные и максимальные виртуальные пользователи;
//   ORDER_BASE   — первый номер заказа; каждый прогон использует свой диапазон;
//   SENDER_BASE  — первый идентификатор отправителя;
//   COURIER_BASE — первый идентификатор курьера;
//   API_BASE     — адрес служебного API (пусто отключает чтение);
//   API_TOKEN    — сервисный токен служебного API;
//   JOURNAL_RATE — обращений к журналу и метрикам в секунду (по умолчанию 1).
//
// Запуск в контейнере (сборка k6 с расширением AMQP описана в
// docs/performance/README.md):
//   docker run --rm --network host --add-host=host.docker.internal:host-gateway \
//     -v "$PWD/tests/load:/scripts" -v "$PWD/tests/load/bin:/bin-k6:ro" \
//     --entrypoint /bin-k6/k6v1 golang:1.27-alpine run /scripts/orders.js

import Amqp from "k6/x/amqp";
import http from "k6/http";
import { check } from "k6";
import { Counter, Trend } from "k6/metrics";

const brokerURL = __ENV.BROKER_URL || "amqp://notifier:notifier@host.docker.internal:5673/";
const exchange = __ENV.EXCHANGE || "events";
const routingPrefix = __ENV.ROUTING || "orders";
const duration = __ENV.DURATION || "60s";
const rate = Number(__ENV.RATE || 10);
const preVUs = Number(__ENV.PRE_VUS || 10);
const maxVUs = Number(__ENV.MAX_VUS || 30);
const orderBase = Number(__ENV.ORDER_BASE || 900000);
const senderBase = Number(__ENV.SENDER_BASE || 900000);
const courierBase = Number(__ENV.COURIER_BASE || 900000);
const apiBase = __ENV.API_BASE || "";
const apiToken = __ENV.API_TOKEN || "";
const journalRate = Number(__ENV.JOURNAL_RATE || 1);

// published считает опубликованные события; publishTime — время публикации.
const published = new Counter("notifier_events_published");
const publishTime = new Trend("notifier_publish_duration", true);

// eventMix разбирает состав событий вида «delivered:70,created:30».
function eventMix() {
  const raw = __ENV.EVENT_MIX || "delivered:70,created:30";
  const mix = [];

  for (const part of raw.split(",")) {
    const [name, weight] = part.split(":");
    const value = Number(weight || 1);
    if (!name || value <= 0) {
      continue;
    }
    for (let index = 0; index < value; index++) {
      mix.push(name.trim());
    }
  }

  if (mix.length === 0) {
    mix.push("delivered");
  }

  return mix;
}

const mix = eventMix();

// nextUUID собирает случайный идентификатор версии 4 без внешних библиотек.
function nextUUID() {
  const bytes = new Uint8Array(16);
  for (let index = 0; index < bytes.length; index++) {
    bytes[index] = Math.floor(Math.random() * 256);
  }
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;

  const hex = Array.from(bytes, (value) => value.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

// statusOf переводит имя события в состояние заказа контракта.
function statusOf(name) {
  return name === "picked_up" ? "picked_up" : name;
}

// envelope собирает конверт события заказа по общей схеме v1.
function envelope(name, eventID, orderID, senderID, courierID, occurredAt) {
  const payload = {
    event_id: eventID,
    order_id: orderID,
    tracking_code: `KRG-LOAD-${orderID}`,
    sender_id: senderID,
    status: statusOf(name),
    occurred_at: occurredAt,
    locale: "ru",
  };

  if (name !== "created") {
    payload.courier_id = courierID;
    payload.assignment_id = orderID + courierID;
  }

  return JSON.stringify({
    message_id: eventID,
    event_type: `order.${name}`,
    schema_version: "v1",
    aggregate_type: "order",
    aggregate_id: orderID,
    correlation_id: `load-${eventID}`,
    occurred_at: occurredAt,
    payload: payload,
  });
}

export function setup() {
  Amqp.start({ connection_url: brokerURL });
}

export default function () {
  const iteration = __ITER + (__VU - 1) * 100000;
  const name = mix[iteration % mix.length];
  const orderID = orderBase + iteration;
  const senderID = senderBase + (iteration % 50);
  const courierID = courierBase + (iteration % 20);
  const occurredAt = new Date().toISOString();

  const eventID = nextUUID();
  const routingKey = `${routingPrefix}.order.${name}`;

  const started = Date.now();
  // В API расширения xk6-amqp отдельного поля routing_key нет: ключ
  // маршрутизации передаётся в queue_name. Сообщение постоянное и несёт
  // идентификатор события, поэтому повторная публикация распознаётся сервисом.
  Amqp.publish({
    exchange: exchange,
    queue_name: routingKey,
    body: envelope(name, eventID, orderID, senderID, courierID, occurredAt),
    content_type: "application/json",
    persistent: true,
    message_id: eventID,
    correlation_id: `load-${eventID}`,
    timestamp: Math.round(Date.now() / 1000),
  });

  publishTime.add(Date.now() - started);
  published.add(1);
}

// journal читает журнал и метрики служебного API во время нагрузки.
export function journal() {
  if (!apiBase || !apiToken) {
    return;
  }

  const headers = { Authorization: `Bearer ${apiToken}` };

  const list = http.get(`${apiBase}/api/v1/notifications?limit=20`, { headers: headers });
  check(list, { "журнал отвечает 200": (response) => response.status === 200 });

  const metrics = http.get(`${apiBase}/metrics`, { headers: headers });
  check(metrics, { "метрики отвечают 200": (response) => response.status === 200 });
}

export const options = {
  discardResponseBodies: false,
  scenarios: {
    emit: {
      executor: "constant-arrival-rate",
      rate: rate,
      timeUnit: "1s",
      duration: duration,
      preAllocatedVUs: preVUs,
      maxVUs: maxVUs,
      exec: "default",
    },
    journal: {
      executor: "constant-arrival-rate",
      rate: journalRate,
      timeUnit: "1s",
      duration: duration,
      preAllocatedVUs: 1,
      maxVUs: 2,
      exec: "journal",
      startTime: "2s",
    },
  },
  thresholds: {
    notifier_events_published: [`count>0`],
  },
};
