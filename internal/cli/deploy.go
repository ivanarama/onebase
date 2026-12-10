package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/configdb"
	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/spf13/cobra"
)

var deployCmd = &cobra.Command{ //nolint:gosec // G101: это не секрет — имя переменной окружения либо строка-плейсхолдер, которую пользователь заменяет своим ключом
	Use:   "deploy",
	Short: "Deploy a project to a server database (imports config + runs migrations)",
	Long: `Deploy loads a local project folder into PostgreSQL so the server
can run in database mode without needing the project files on disk.

Steps performed:
  1. Create the database if it does not exist
  2. Create platform schema (_onebase_config, _users, _sessions, ...)
  3. Import YAML configuration files into _onebase_config
  4. Run DDL migrations (CREATE TABLE IF NOT EXISTS for all entities)
  5. Store one configuration version for this release

Steps 3-5 run in one transaction: on any error the previous configuration,
its version and the schema stay active. Tables that need no change are not
locked. A table that does change stays locked until the release commits; if
a running server keeps it busy longer than --lock-timeout, deploy gives up
and keeps the previous version (retry later or raise --lock-timeout).

After deploy, start the server with:
  onebase run --config-source database --db <DSN> --port <PORT>`,
	Example: `  onebase deploy --project ./myapp --db "postgres://user:pass@server/mydb?sslmode=disable" --message "release 1.4.0"`,
	RunE:    runDeploy,
}

// defaultDeployLockTimeout — сколько deploy ждёт блокировку таблицы, которую
// держит работающий сервер. Пока deploy ждёт, к этой таблице не проходят и
// запросы сервера (они встают в очередь за ним), поэтому ожидание короткое:
// обычное проведение укладывается, долгий отчёт — нет, и тогда deploy
// отказывает, сохраняя прежнюю версию, вместо того чтобы заморозить базу.
const defaultDeployLockTimeout = 5 * time.Second

func init() {
	deployCmd.Flags().String("project", ".", "path to local project directory")
	deployCmd.Flags().String("db", "", "PostgreSQL connection string (required)")
	deployCmd.Flags().String("message", "", "configuration version message for this release")
	deployCmd.Flags().Duration("lock-timeout", defaultDeployLockTimeout, "how long to wait for a table held by another transaction before giving up and keeping the previous version (0 = wait without limit)")
	_ = deployCmd.MarkFlagRequired("db")
}

func runDeploy(cmd *cobra.Command, _ []string) error {
	dir, _ := cmd.Flags().GetString("project")
	messageFlag, _ := cmd.Flags().GetString("message")
	lockTimeout, _ := cmd.Flags().GetDuration("lock-timeout")
	if lockTimeout < 0 {
		return i18nerr.Errorf("--lock-timeout не может быть отрицательным: %s", lockTimeout)
	}
	dsn := dsnFromFlags(cmd)
	ctx := context.Background()

	appCfg, err := project.LoadConfig(dir)
	if err != nil {
		return fmt.Errorf("load app config: %w", err)
	}

	outln("→ Проверка / создание базы данных...")
	if err := storage.EnsureDatabase(ctx, dsn); err != nil {
		return fmt.Errorf("создание БД: %w", err)
	}

	outln("→ Подключение к PostgreSQL...")
	db, err := openCLIStorage(ctx, "postgres", "", dsn)
	if err != nil {
		return fmt.Errorf("подключение к БД: %w", err)
	}
	defer db.Close()

	outln("→ Инициализация схемы платформы...")
	authRepo := auth.NewRepo(db)
	if err := authRepo.EnsureSchema(ctx); err != nil {
		return fmt.Errorf("auth schema: %w", err)
	}
	if err := db.EnsureAuditSchema(ctx); err != nil {
		return fmt.Errorf("audit schema: %w", err)
	}
	if err := db.EnsureStageHistorySchema(ctx); err != nil {
		return fmt.Errorf("stage history schema: %w", err)
	}
	if err := db.EnsureExchangeSchema(ctx); err != nil {
		return fmt.Errorf("exchange schema: %w", err)
	}
	if err := db.EnsureIntakeSchema(ctx); err != nil {
		return fmt.Errorf("intake schema: %w", err)
	}
	if err := db.EnsureScheduledRunsTable(ctx); err != nil {
		return fmt.Errorf("scheduled runs: %w", err)
	}
	if err := db.EnsureAttachmentTable(ctx); err != nil {
		return fmt.Errorf("attachments: %w", err)
	}
	if err := db.EnsurePublicFilesSchema(ctx); err != nil {
		return fmt.Errorf("public files: %w", err)
	}
	if err := db.EnsureBlobTable(ctx); err != nil {
		return fmt.Errorf("blobs: %w", err)
	}
	if err := db.EnsureAccountsTable(ctx); err != nil {
		return fmt.Errorf("accounts: %w", err)
	}

	cfgRepo := configdb.New(db)
	if err := cfgRepo.EnsureSchema(ctx); err != nil {
		return fmt.Errorf("configdb schema: %w", err)
	}

	version, err := deployRelease(ctx, db, cfgRepo, dir, deployVersionMessage(dir, messageFlag, appCfg), lockTimeout)
	if err != nil {
		return err
	}

	appName := "myapp"
	if appCfg != nil && appCfg.Name != "" {
		appName = appCfg.Name
	}

	outln("")
	outln("✓ Деплой завершён успешно!")
	outln("")
	outf("  Приложение: %s\n", appName)
	outf("  База данных: %s\n", dsn)
	outf("  Версия конфигурации: %s (%s)\n", version.ID, version.Message)
	outln("")
	outln("Запустите сервер командой:")
	outf("  onebase run --config-source database --db \"%s\" --port 8080\n", dsn)
	return nil
}

// deployRelease publishes the release in one transaction (#2859): any error
// keeps the previous configuration, its version and the schema. PostgreSQL
// holds every lock taken in it until COMMIT, so migrations lock only the
// tables they change (#2867), and lockTimeout bounds each wait for a table a
// running server keeps busy: a refused deploy is better than a frozen base.
func deployRelease(ctx context.Context, db *storage.DB, cfgRepo *configdb.Repo, dir, versionMessage string, lockTimeout time.Duration) (*configdb.Version, error) {
	var version *configdb.Version
	err := db.WithTx(ctx, func(txCtx context.Context) error {
		// Serialize replacements even when the previous configuration is empty.
		// Ordinary readers continue to see the last committed release. This
		// wait is not bounded: it only queues behind another deploy (or the
		// configurator), and readers of _onebase_config are not blocked by it.
		if db.IsPostgres() {
			if _, lockErr := db.Exec(txCtx, "LOCK TABLE _onebase_config IN EXCLUSIVE MODE"); lockErr != nil {
				return lockErr
			}
			if lockTimeout > 0 {
				if err := db.SetLockTimeout(txCtx, lockTimeout); err != nil {
					return err
				}
			}
		}
		var deployErr error
		version, deployErr = applyDeployment(txCtx, db, cfgRepo, dir, versionMessage)
		return deployErr
	})
	if err != nil {
		return nil, deployLockError(err, lockTimeout)
	}
	return version, nil
}

// deployLockError объясняет оператору отказ из-за блокировки: какая таблица
// занята, что изменения откатились и что делать дальше. Прочие ошибки — как
// есть.
func deployLockError(err error, lockTimeout time.Duration) error {
	limit := "lock_timeout"
	if lockTimeout > 0 {
		limit = lockTimeout.String()
	}
	var busy *storage.TableLockTimeoutError
	switch {
	case errors.As(err, &busy):
		return i18nerr.Wrapf(err, "deploy отменён: таблицу %s держит другая транзакция дольше %s. Конфигурация и схема не изменены — активна прежняя версия. Повторите deploy, когда таблица освободится, или увеличьте --lock-timeout", busy.Table, limit)
	case storage.IsLockTimeout(err):
		return i18nerr.Wrapf(err, "deploy отменён: блокировка не получена за %s — объект базы занят другой транзакцией. Конфигурация и схема не изменены — активна прежняя версия. Повторите deploy позже или увеличьте --lock-timeout", limit)
	case storage.IsDeadlock(err):
		return i18nerr.Wrapf(err, "deploy отменён: взаимоблокировка с транзакцией работающего сервера. Конфигурация и схема не изменены — активна прежняя версия. Повторите deploy")
	}
	return err
}

// applyDeployment imports, validates and migrates the same staged files in the caller's transaction.
func applyDeployment(ctx context.Context, db *storage.DB, cfgRepo *configdb.Repo, dir, versionMessage string) (*configdb.Version, error) {
	outf("→ Загрузка конфигурации из %s...\n", dir)
	if err := cfgRepo.ImportFromDir(ctx, dir); err != nil {
		return nil, fmt.Errorf("импорт конфигурации: %w", err)
	}

	outln("→ Загрузка метаданных...")
	if err := cfgRepo.MigrateContent(ctx); err != nil {
		return nil, fmt.Errorf("configdb migrate content: %w", err)
	}
	proj, err := project.LoadFromDB(ctx, cfgRepo)
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	defer proj.Close()

	outln("→ Применение DDL-миграций...")
	// Check all object kinds before the first application-table ALTER.
	if err := db.CheckLongIdents(ctx, proj.Entities, proj.Registers, proj.InfoRegisters, proj.AccountRegisters); err != nil {
		return nil, fmt.Errorf("long identifiers: %w", err)
	}

	if err := db.Migrate(ctx, proj.Entities); err != nil {
		return nil, fmt.Errorf("migrate entities: %w", err)
	}
	if err := db.MigrateRegisters(ctx, proj.Registers); err != nil {
		return nil, fmt.Errorf("migrate registers: %w", err)
	}
	if err := db.MigrateInfoRegisters(ctx, proj.InfoRegisters); err != nil {
		return nil, fmt.Errorf("migrate inforegs: %w", err)
	}
	if err := db.MigrateConstants(ctx, proj.Constants); err != nil {
		return nil, fmt.Errorf("migrate constants: %w", err)
	}
	if err := db.SyncAccounts(ctx, proj.ChartsOfAccounts); err != nil {
		return nil, fmt.Errorf("sync accounts: %w", err)
	}
	if err := db.MigrateAccountRegisters(ctx, proj.AccountRegisters); err != nil {
		return nil, fmt.Errorf("migrate account registers: %w", err)
	}
	if err := db.SyncAllPredefined(ctx, proj.Entities); err != nil {
		return nil, fmt.Errorf("sync predefined: %w", err)
	}
	version, err := cfgRepo.CreateVersion(ctx, configdb.VersionOptions{Message: versionMessage})
	if err != nil {
		return nil, fmt.Errorf("config version: %w", err)
	}
	return version, nil
}

func deployVersionMessage(dir, explicit string, cfg *project.AppConfig) string {
	if msg := strings.TrimSpace(explicit); msg != "" {
		return msg
	}
	if cfg != nil {
		name := strings.TrimSpace(cfg.Name)
		version := strings.TrimSpace(cfg.Version)
		switch {
		case name != "" && version != "":
			return "release " + name + " " + version
		case version != "":
			return "release " + version
		case name != "":
			return "release " + name
		}
	}
	base := filepath.Base(filepath.Clean(dir))
	if base == "." || base == string(filepath.Separator) || base == "" {
		return "release"
	}
	return "release " + base
}
