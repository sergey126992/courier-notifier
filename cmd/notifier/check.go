package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/sergey126992/courier-notifier/internal/app/selfcheck"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/infra/amqp"
	"github.com/sergey126992/courier-notifier/internal/infra/contracts"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
	"github.com/sergey126992/courier-notifier/internal/ports"
)

// errProfilingInProduction — подробный разбор включён в рабочем окружении.
var errProfilingInProduction = errors.New("подробный разбор включён в рабочем окружении")

// checkDefaultTimeout ограничивает шаг самопроверки, пока нет конфигурации.
const checkDefaultTimeout = 5 * time.Second

// configDependency — шаг проверки конфигурации.
type configDependency struct {
	err error
}

// Name возвращает техническое имя шага.
func (d configDependency) Name() string { return "config" }

// Check возвращает ошибку конфигурации, если она есть.
func (d configDependency) Check(context.Context) error { return d.err }

// envelopeDependency — шаг компиляции общих схем событий.
//
// Нечитаемый каталог схем — невалидность окружения, а не событий: без схем
// публикатор и потребитель не смогут проверить конверт.
type envelopeDependency struct {
	err error
}

// Name возвращает техническое имя шага.
func (d envelopeDependency) Name() string { return "contracts-validate" }

// Check возвращает ошибку компиляции схем, если она есть.
func (d envelopeDependency) Check(context.Context) error { return d.err }

// telegramDependency — шаг проверки доступа к Bot API по явному флагу.
//
// Токен бота и ответ Bot API в вывод не попадают: отдаётся только факт
// успеха или отказа.
type telegramDependency struct {
	bot ports.TelegramBot
}

// Name возвращает техническое имя шага.
func (d telegramDependency) Name() string { return "telegram" }

// Check запрашивает сведения о боте методом getMe.
func (d telegramDependency) Check(ctx context.Context) error {
	_, err := d.bot.GetMe(ctx)
	return err
}

// thresholdsDependency — шаг проверки порогов наблюдаемости.
//
// Порог «выключен» (ноль) означает отсутствие проверки; отрицательное или
// несогласованное значение — ошибка настроек, а не деградация.
type thresholdsDependency struct {
	err error
}

// Name возвращает техническое имя шага.
func (d thresholdsDependency) Name() string { return "thresholds" }

// Check возвращает ошибку порогов, если она есть.
func (d thresholdsDependency) Check(context.Context) error { return d.err }

// profilingDependency — шаг проверки режима профилирования.
//
// Подробный разбор в рабочем окружении — предупреждение, а не норма: он
// открывает лишнюю поверхность и потому останавливает проверку.
type profilingDependency struct {
	enabled    bool
	production bool
}

// Name возвращает техническое имя шага.
func (d profilingDependency) Name() string { return "profiling" }

// Check сообщает о включённом профилировании в рабочем окружении.
func (d profilingDependency) Check(context.Context) error {
	if d.enabled && d.production {
		return errProfilingInProduction
	}

	return nil
}

// thresholdProblem проверяет согласованность порогов наблюдаемости.
func thresholdProblem(cfg *config.Config) error {
	if cfg.Health.OutboxAgeThreshold < 0 {
		return errors.New("порог возраста Outbox не может быть отрицательным")
	}
	if cfg.Health.PendingThreshold < 0 {
		return errors.New("порог неподтверждённых сообщений не может быть отрицательным")
	}
	if cfg.Metrics.SnapshotTTL < cfg.Metrics.SnapshotInterval {
		return errors.New("срок жизни снимка метрик меньше интервала обновления")
	}
	if cfg.Scheduler.PurgeInterval <= 0 {
		return errors.New("интервал очистки должен быть положительным")
	}

	return nil
}

// runCheck выполняет самопроверку окружения перед запуском.
func runCheck(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	jsonOutput := flags.Bool("json", false, "машинно-читаемый вывод")
	profiling := flags.Bool("pprof", false, "подробный разбор включён явно")
	telegramCheck := flags.Bool("telegram", false, "проверить доступ к Bot API Telegram")

	if err := flags.Parse(args); err != nil {
		return exitUsage
	}

	cfg, configErr := config.LoadFromEnv()

	options := selfcheck.Options{
		Dependencies: []selfcheck.Dependency{configDependency{err: configErr}},
		Timeout:      checkDefaultTimeout,
	}

	if configErr == nil {
		options.Timeout = cfg.Health.CheckTimeout
		options.Dependencies = append(options.Dependencies,
			contracts.NewCheck(cfg.ContractsDir),
			postgres.NewCheck(cfg.DatabaseDSN),
			thresholdsDependency{err: thresholdProblem(cfg)},
			profilingDependency{enabled: *profiling, production: cfg.Environment == config.EnvironmentProduction},
		)

		logger := newLogger(stderr, cfg)
		supervisor := newBrokerSupervisor(cfg, logger)

		validator, validatorErr := contracts.NewValidator(cfg.ContractsDir)
		options.Dependencies = append(options.Dependencies, envelopeDependency{err: validatorErr})

		if validatorErr == nil {
			options.Dependencies = append(options.Dependencies, newPublisher(cfg, supervisor, validator, logger))
		}

		if *telegramCheck {
			options.Dependencies = append(options.Dependencies, telegramDependency{bot: newTelegramBot(cfg)})
		}

		// Самопроверка объявляет реальную топологию брокера.
		options.Topology = amqp.NewTopology(cfg.Broker)
		options.TopologySpec = amqp.BuildTopology(cfg.Broker)
	}

	result := selfcheck.Run(context.Background(), options)

	var writeErr error
	if *jsonOutput {
		writeErr = selfcheck.WriteJSON(stdout, result)
	} else {
		writeErr = selfcheck.WriteText(stdout, result)
	}
	if writeErr != nil {
		fmt.Fprintln(stderr, "не удалось вывести результат проверки")
		return exitFailure
	}

	return checkExitCode(result.ExitCode())
}

// checkExitCode переводит код самопроверки в код возврата процесса.
func checkExitCode(code int) int {
	switch code {
	case selfcheck.CodeOK:
		return exitOK
	case selfcheck.CodeInvalid:
		return exitUsage
	case selfcheck.CodeUnavailable:
		return exitUnavailable
	default:
		return exitFailure
	}
}
