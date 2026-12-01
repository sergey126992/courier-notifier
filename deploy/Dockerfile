# Сборка образа сервиса оповещений.
#
# Один образ обслуживает все роли: роль выбирается аргументом запуска
# (serve, consume, outbox). Внутри нет компилятора и оболочки, процесс
# работает от непривилегированного пользователя.

# syntax=docker/dockerfile:1

# --- Ступень сборки -------------------------------------------------------
FROM golang:1.27-alpine AS build

WORKDIR /src

ENV CGO_ENABLED=0 \
    GOOS=linux

ARG VERSION=dev
ARG COMMIT=none
ARG BUILD_DATE=unknown

# Сначала зависимости: слой переиспользуется, пока не изменились go.mod и go.sum.
COPY go.mod go.sum ./
RUN go mod download

# Только то, что нужно для сборки: тесты и документация в образ не нужны.
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY templates ./templates
# Спецификация служебного интерфейса встроена в бинарник через go:embed.
COPY docs ./docs

RUN go build -trimpath -buildvcs=false \
    -ldflags "-s -w \
      -X main.buildVersion=${VERSION} \
      -X main.buildCommit=${COMMIT} \
      -X main.buildDate=${BUILD_DATE}" \
    -o /out/notifier ./cmd/notifier

# --- Финальная ступень ----------------------------------------------------
# Минимальный образ без оболочки и пакетного менеджера, пользователь nonroot.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/notifier /notifier

USER nonroot:nonroot

EXPOSE 8082

ENTRYPOINT ["/notifier"]
CMD ["serve"]
