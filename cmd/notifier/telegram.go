package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/infra/telegram"
)

// runTelegram обслуживает подкоманды Telegram-бота.
func runTelegram(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "подкоманды telegram: poll")
		return exitUsage
	}

	switch args[0] {
	case "poll":
		return runTelegramPoll(args[1:], stdout, stderr)
	default:
		fmt.Fprintln(stderr, "неизвестная подкоманда telegram; ожидается poll")
		return exitUsage
	}
}

// runTelegramPoll запускает long polling апдейтов бота.
//
// Процесс отдельный: длинный опрос не задерживает отправку уведомлений.
// Токен бота и `chat_id` в вывод не попадают — печатаются только счётчики.
func runTelegramPoll(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("telegram poll", flag.ContinueOnError)
	flags.SetOutput(stderr)
	once := flags.Bool("once", false, "обработать одну пачку и завершиться")
	limit := flags.Int("limit", 0, "размер пачки апдейтов")

	if err := flags.Parse(args); err != nil {
		return exitUsage
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}

	if !cfg.TelegramEnabled() {
		fmt.Fprintln(stderr, "канал Telegram выключен в окружении (NOTIFIER_ENABLED_CHANNELS)")
		return exitUsage
	}

	if cfg.Telegram.UpdatesMode != config.TelegramUpdatesPolling {
		fmt.Fprintln(stderr, "режим получения апдейтов не polling (NOTIFIER_TELEGRAM_UPDATES_MODE)")
		return exitUsage
	}

	logger := newLogger(stderr, cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, poolErr := postgres.NewPool(ctx, cfg.DatabaseDSN, cfg.Database)
	if poolErr != nil {
		logger.ErrorContext(ctx, "База данных недоступна.", "error_code", "database")
		return exitUnavailable
	}
	defer pool.Close()

	bot := newTelegramBot(cfg)
	handler := telegram.NewUpdateHandler(telegram.UpdateOptions{
		Links:  newLinkService(cfg, pool),
		Bot:    bot,
		Logger: logger,
	})

	batch := cfg.Telegram.PollBatchSize
	if *limit > 0 {
		batch = *limit
	}

	poller := telegram.NewPoller(telegram.PollerOptions{
		Bot:            bot,
		Handler:        handler,
		Logger:         logger,
		BatchSize:      batch,
		TimeoutSeconds: int(cfg.Telegram.PollTimeout / time.Second),
		Interval:       cfg.Telegram.PollInterval,
	})

	if *once {
		stats := telegram.PollStats{}
		poller.Once(ctx, nil, &stats)
		writePollStats(stdout, stats)

		if stats.Errors > 0 {
			return exitFailure
		}

		return exitOK
	}

	stats := poller.Run(ctx)
	writePollStats(stdout, stats)

	if stats.Errors > 0 {
		return exitFailure
	}

	return exitOK
}

// writePollStats печатает счётчики прохода без данных апдейтов.
func writePollStats(w io.Writer, stats telegram.PollStats) {
	fmt.Fprintf(w, "telegram poll: обработано %d, привязано %d, подсказок %d, отклонено %d, пропущено %d, ошибок %d\n",
		stats.Processed, stats.Linked, stats.Prompted, stats.Rejected, stats.Ignored, stats.Errors)
}
