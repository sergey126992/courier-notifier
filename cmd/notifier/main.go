// Command notifier — точка сборки сервиса оповещений.
//
// Один бинарник запускает любой процесс: служебный HTTP-сервер, обработчик,
// отправку и служебные операции. Все зависимости создаются здесь и передаются
// конструкторами; глобального состояния нет.
package main

import (
	"fmt"
	"io"
	"os"
)

// Коды возврата процесса.
const (
	// exitOK — успех.
	exitOK = 0
	// exitFailure — ошибка выполнения или нереализованная операция.
	exitFailure = 1
	// exitUsage — неверные аргументы или настройки.
	exitUsage = 2
	// exitUnavailable — недоступная зависимость.
	exitUnavailable = 3
)

// Версия сборки подставляется через -ldflags.
var (
	buildVersion = "dev"
	buildCommit  = "none"
	buildDate    = "unknown"
)

// commandFunc — обработчик подкоманды.
type commandFunc func(args []string, stdout, stderr io.Writer) int

// subcommands — закрытый перечень подкоманд.
var subcommands = map[string]commandFunc{
	"serve":     runServe,
	"consume":   runConsume,
	"send":      runSend,
	"outbox":    runOutbox,
	"purge":     runPurge,
	"scheduler": runScheduler,
	"dlq":       runDLQ,
	"telegram":  runTelegram,
	"check":     runCheck,
	"compare":   runCompare,
	"emit":      runEmit,
	"migrate":   runMigrate,
	"version":   runVersion,
	"help":      runHelp,
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run разбирает аргументы и запускает подкоманду.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		writeUsage(stderr)
		return exitUsage
	}

	name := args[0]

	switch name {
	case "-h", "--help":
		writeUsage(stdout)
		return exitOK
	}

	command, ok := subcommands[name]
	if !ok {
		fmt.Fprintln(stderr, "неизвестная подкоманда")
		fmt.Fprintln(stderr)
		writeUsage(stderr)
		return exitUsage
	}

	return command(args[1:], stdout, stderr)
}

// runHelp печатает справку.
func runHelp(_ []string, stdout, _ io.Writer) int {
	writeUsage(stdout)
	return exitOK
}

// runVersion печатает версию сборки без подключения к зависимостям.
func runVersion(_ []string, stdout, _ io.Writer) int {
	fmt.Fprintf(stdout, "notifier %s (commit %s, built %s)\n", buildVersion, buildCommit, buildDate)
	return exitOK
}

// writeUsage печатает справку по подкомандам.
func writeUsage(w io.Writer) {
	fmt.Fprint(w, `notifier — сервис оповещений courier-notifier.

Использование:
  notifier <подкоманда> [флаги]

Подкоманды:
  serve     служебный HTTP-сервер
  consume   подключение к брокеру и чтение очередей
  send      отправка уведомлений (--once, --id)
  outbox    публикация обратных событий (--once)
  purge     очистка данных по срокам хранения (--dry-run)
  scheduler регулярные задачи: отправка, Outbox, очистка, снимок метрик (--once)
  dlq       аварийная очередь брокера (dlq redrive)
  telegram  бот Telegram (telegram poll --once)
  check     самопроверка окружения перед запуском (--json)
  compare   сравнение журналов двух баз по одному набору событий
  emit      публикация события в общий обмен (проверки и нагрузка)
  migrate   управление миграциями базы (up|down|status, --allow-production)
  version   версия сборки

Флаги:
  -h, --help   эта справка

Коды возврата:
  0 — успех
  1 — ошибка выполнения или нереализованная операция
  2 — неверные аргументы или настройки
  3 — недоступная зависимость
`)
}
