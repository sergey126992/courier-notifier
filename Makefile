# Команды разработки сервиса оповещений courier-notifier.
#
# Go может отсутствовать в PATH: путь передаётся переменной GO, например
#   make test GO="C:/Users/serg/AppData/Local/go-toolchain/go/bin/go.exe"
# На Windows локальный инструмент подхватывается автоматически, если найден.
#
# Рецепты написаны в POSIX-стиле: на Windows используется Git Bash (sh.exe).

ifeq ($(OS),Windows_NT)
SHELL := $(if $(wildcard C:/PROGRA~1/Git/bin/sh.exe),C:/PROGRA~1/Git/bin/sh.exe,sh.exe)
endif

GO ?= go
ifeq ($(OS),Windows_NT)
LOCAL_GO := $(subst \,/,$(LOCALAPPDATA))/go-toolchain/go/bin/go.exe
ifneq ($(wildcard $(LOCAL_GO)),)
ifeq ($(GO),go)
GO := $(LOCAL_GO)
endif
endif
endif

GOEXE :=
ifeq ($(OS),Windows_NT)
GOEXE := .exe
endif

GOFMT ?= $(if $(wildcard $(dir $(GO))gofmt$(GOEXE)),$(dir $(GO))gofmt$(GOEXE),gofmt)
GOLANGCI ?= golangci-lint

COMPOSE ?= docker compose
COMPOSE_FILE ?= deploy/docker-compose.yml
ENV_FILE ?= deploy/.env.example
PROFILE ?= --profile standalone
COMPOSE_CMD := $(COMPOSE) -f $(COMPOSE_FILE) --env-file $(ENV_FILE) $(PROFILE)

API_PORT ?= 8082
MAILPIT_PORT ?= 8026

# Параметры нагрузочного прогона: сценарий читает их из окружения.
LOAD_RATE ?= 20
LOAD_DURATION ?= 60s
LOAD_PRE_VUS ?= 5
LOAD_MAX_VUS ?= 40
LOAD_EVENT_MIX ?= delivered:60,created:25,assigned:15
LOAD_ORDER_BASE ?= 700000
LOAD_SENDER_BASE ?= 900000
LOAD_COURIER_BASE ?= 900001
LOAD_API_TOKEN ?= local-service-token
K6_IMAGE ?= golang:1.27-alpine
K6_BIN ?= tests/load/bin/k6v1

# Интеграционные проверки идут на поднятом стенде: база и брокер стенда.
NOTIFIER_TEST_DATABASE_DSN ?= postgres://notifier:notifier@127.0.0.1:5434/notifier_testing?sslmode=disable
NOTIFIER_TEST_RABBITMQ_URL ?= amqp://notifier:notifier@127.0.0.1:5673/

.DEFAULT_GOAL := help

.PHONY: help build vet test test-race test-integration lint fmt cover check \
        up down logs ps migrate migrate-down migrate-status shell \
        seed demo verify load load-tool bench

help:
	@echo "Цели сервиса оповещений:"
	@echo "  up                поднять стенд и собрать образ"
	@echo "  down              остановить стенд (тома сохраняются)"
	@echo "  logs              журналы контейнеров"
	@echo "  ps                состояние контейнеров"
	@echo "  migrate           применить миграции в контейнере api"
	@echo "  migrate-down      откатить последнюю миграцию"
	@echo "  migrate-status    состояние миграций"
	@echo "  build             собрать все пакеты"
	@echo "  vet               go vet"
	@echo "  fmt               форматирование gofmt"
	@echo "  lint              golangci-lint"
	@echo "  test              тесты"
	@echo "  test-race         тесты с поиском гонок"
	@echo "  test-integration  тесты с поднятыми базой и брокером"
	@echo "  cover             покрытие"
	@echo "  check             build + vet + lint + fmt + test"
	@echo "  shell             psql базы стенда (в образе приложения оболочки нет)"
	@echo "  seed              демо-данные: контакты, токены устройств, настройки"
	@echo "  demo              показ сервиса за девять шагов (sh scripts/demo.sh)"
	@echo "  verify            сквозная проверка сценария (sh scripts/verify.sh)"
	@echo "  bench             микро-замеры пакетов"
	@echo "  load-tool         собрать k6 с расширением AMQP"
	@echo "  load              нагрузочный прогон k6 (LOAD_RATE, LOAD_DURATION)"
	@echo ""
	@echo "Go вне PATH: make test GO=\"C:/path/to/go.exe\""

build:
	$(GO) build ./...

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

test-integration:
	NOTIFIER_TEST_DATABASE_DSN="$(NOTIFIER_TEST_DATABASE_DSN)" \
	NOTIFIER_TEST_RABBITMQ_URL="$(NOTIFIER_TEST_RABBITMQ_URL)" \
	$(GO) test -count=1 ./...

lint:
	$(GOLANGCI) run ./...

fmt:
	$(GO) fmt ./...
	@files="$$($(GOFMT) -l .)"; if [ -n "$$files" ]; then echo "не отформатировано:"; echo "$$files"; exit 1; fi

cover:
	$(GO) test -coverprofile=coverage.out ./...
	@$(GO) tool cover -func=coverage.out | tail -n 1

check: build vet lint fmt test

up:
	$(COMPOSE_CMD) up -d --build
	@attempt=1; while [ $$attempt -le 60 ]; do \
		code=$$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:$(API_PORT)/health || true); \
		if [ "$$code" = "200" ]; then echo "Стенд готов: http://127.0.0.1:$(API_PORT)/health"; exit 0; fi; \
		attempt=$$((attempt + 1)); sleep 2; \
	done; echo "Стенд не ответил 200: смотрите make logs"; exit 1

down:
	$(COMPOSE_CMD) down --remove-orphans

logs:
	$(COMPOSE_CMD) logs -f --tail=200

ps:
	$(COMPOSE_CMD) ps

migrate:
	$(COMPOSE_CMD) exec -T notifier-api /notifier migrate up

migrate-down:
	$(COMPOSE_CMD) exec -T notifier-api /notifier migrate down

migrate-status:
	$(COMPOSE_CMD) exec -T notifier-api /notifier migrate status

shell:
	@echo "В образе приложения нет оболочки (distroless): открывается psql базы."
	$(COMPOSE_CMD) exec postgres psql -U notifier -d notifier

seed:
	$(COMPOSE_CMD) exec -T postgres psql -U notifier -d notifier -q < scripts/seed.sql
	@echo "демо-данные загружены"

demo:
	sh scripts/demo.sh

verify:
	sh scripts/verify.sh

bench:
	$(GO) test -run '^$$' -bench . -benchmem ./...

# Сборка k6 с расширением AMQP: стандартный образ расширения не содержит.
load-tool:
	docker run --rm -v "$(CURDIR)/tests/load/bin:/out" $(K6_IMAGE) sh -c \
		'go install go.k6.io/xk6/cmd/xk6@latest && \
		 xk6 build v1.4.0 --with github.com/grafana/xk6-amqp@latest --output /out/k6v1'

load: $(K6_BIN)
	MSYS_NO_PATHCONV=1 docker run --rm --add-host=host.docker.internal:host-gateway \
		-v "$(CURDIR)/tests/load:/scripts" -v "$(CURDIR)/$(K6_BIN):/k6v1:ro" \
		-e BROKER_URL="amqp://notifier:notifier@host.docker.internal:5673/" \
		-e EXCHANGE="events" -e EVENT_MIX="$(LOAD_EVENT_MIX)" \
		-e RATE="$(LOAD_RATE)" -e DURATION="$(LOAD_DURATION)" \
		-e PRE_VUS="$(LOAD_PRE_VUS)" -e MAX_VUS="$(LOAD_MAX_VUS)" \
		-e ORDER_BASE="$(LOAD_ORDER_BASE)" -e SENDER_BASE="$(LOAD_SENDER_BASE)" \
		-e COURIER_BASE="$(LOAD_COURIER_BASE)" \
		-e API_BASE="http://host.docker.internal:$(API_PORT)" \
		-e API_TOKEN="$(LOAD_API_TOKEN)" \
		--entrypoint /k6v1 $(K6_IMAGE) run /scripts/orders.js
