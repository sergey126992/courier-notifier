package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/sergey126992/courier-notifier/internal/app/compare"
	"github.com/sergey126992/courier-notifier/internal/config"
	"github.com/sergey126992/courier-notifier/internal/infra/postgres"
)

// compareDefaultLimit ограничивает чтение журналов, если предел не задан.
const compareDefaultLimit = 1000

// runCompare сравнивает журналы двух баз по одному набору событий.
//
// В отчёт попадают только идентификаторы и технические поля: адресов,
// телефонов и тел сообщений в нём нет.
func runCompare(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("compare", flag.ContinueOnError)
	flags.SetOutput(stderr)
	primaryDSN := flags.String("primary-dsn", "", "строка подключения журнала прежнего сервиса")
	secondaryDSN := flags.String("secondary-dsn", "", "строка подключения журнала нового сервиса")
	limit := flags.Int("limit", compareDefaultLimit, "предел строк на базу")
	jsonOutput := flags.Bool("json", false, "машинно-читаемый отчёт")
	output := flags.String("output", "", "файл для сохранения отчёта")

	if err := flags.Parse(args); err != nil {
		return exitUsage
	}

	if strings.TrimSpace(*primaryDSN) == "" || strings.TrimSpace(*secondaryDSN) == "" {
		fmt.Fprintln(stderr, "нужны обе строки подключения: --primary-dsn и --secondary-dsn")
		return exitUsage
	}
	if *limit < 1 {
		fmt.Fprintln(stderr, "предел строк должен быть положительным")
		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	primaryPool, primaryErr := postgres.NewPool(ctx, *primaryDSN, config.DefaultDatabaseConfig())
	if primaryErr != nil {
		fmt.Fprintln(stderr, "журнал прежнего сервиса недоступен")
		return exitUnavailable
	}
	defer primaryPool.Close()

	secondaryPool, secondaryErr := postgres.NewPool(ctx, *secondaryDSN, config.DefaultDatabaseConfig())
	if secondaryErr != nil {
		fmt.Fprintln(stderr, "журнал нового сервиса недоступен")
		return exitUnavailable
	}
	defer secondaryPool.Close()

	report, compareErr := compare.Run(ctx, compare.Options{
		Primary:   postgres.NewCompareSource(primaryPool),
		Secondary: postgres.NewCompareSource(secondaryPool),
		Limit:     *limit,
	})
	if compareErr != nil {
		fmt.Fprintln(stderr, "сравнение журналов не выполнено")
		return exitFailure
	}

	if writeErr := writeReport(stdout, *output, report, *jsonOutput); writeErr != nil {
		fmt.Fprintln(stderr, "отчёт не сохранён")
		return exitFailure
	}

	if !report.Matched() {
		return exitFailure
	}

	return exitOK
}

// writeReport пишет отчёт в поток и, если задан, в файл.
func writeReport(stdout io.Writer, path string, report compare.Report, jsonOutput bool) error {
	render := func(w io.Writer) error {
		if jsonOutput {
			return compare.WriteJSON(w, report)
		}

		return compare.WriteText(w, report)
	}

	if err := render(stdout); err != nil {
		return err
	}
	if strings.TrimSpace(path) == "" {
		return nil
	}

	// Путь отчёта задаёт оператор флагом --output.
	file, err := os.Create(path) //nolint:gosec // путь из флага --output
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
	}()

	if err := render(file); err != nil {
		return err
	}

	return file.Sync()
}
