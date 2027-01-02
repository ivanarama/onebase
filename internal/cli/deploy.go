package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/configdb"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/spf13/cobra"
)

var deployCmd = &cobra.Command{ //nolint:gosec // G101: это не секрет — имя переменной окружения либо строка-плейсхолдер, которую пользователь заменяет своим ключом
	Use:   "deploy",
	Short: "Deploy a project to a server database (imports config + runs migrations)",
	Long: `Deploy loads a local project folder into PostgreSQL so the server
can run in database mode without needing the project files on disk.

Set DATABASE_URL or pass --db to select the target database.

Steps performed:
  1. Create the database if it does not exist
  2. Create platform schema (_onebase_config, _users, _sessions, ...)
  3. Import YAML configuration files into _onebase_config
  4. Run DDL migrations (CREATE TABLE IF NOT EXISTS for all entities)
  5. Store one configuration version for this release

After deploy, start the server with:
  onebase run --config-source database --db <DSN> --port <PORT>`,
	Example: `  onebase deploy --project ./myapp --message "release 1.4.0"`,
	RunE:    runDeploy,
}

func init() {
	deployCmd.Flags().String("project", ".", "path to local project directory")
	deployCmd.Flags().String("db", "", "PostgreSQL connection string (overrides DATABASE_URL env)")
	deployCmd.Flags().String("message", "", "configuration version message for this release")
}

func runDeploy(cmd *cobra.Command, _ []string) error {
	dir, _ := cmd.Flags().GetString("project")
	messageFlag, _ := cmd.Flags().GetString("message")
	dsn := explicitDSN(cmd)
	if strings.TrimSpace(dsn) == "" {
		return fmt.Errorf("для deploy укажите --db или задайте переменную окружения DATABASE_URL")
	}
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

	version, err := deployRelease(ctx, db, cfgRepo, dir, deployVersionMessage(dir, messageFlag, appCfg))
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
	outf("  Версия конфигурации: %s (%s)\n", version.ID, version.Message)
	outln("")
	outln("Запустите сервер командой:")
	// Не выводим строку подключения: она может содержать пароль.
	if dbFlag, _ := cmd.Flags().GetString("db"); dbFlag != "" {
		outln("  onebase run --config-source database --db <DSN> --port 8080")
	} else {
		outln("  onebase run --config-source database --port 8080")
	}
	return nil
}

func deployRelease(ctx context.Context, db *storage.DB, cfgRepo *configdb.Repo, dir, versionMessage string) (*configdb.Version, error) {
	var version *configdb.Version
	err := db.WithTx(ctx, func(txCtx context.Context) error {
		// Serialize replacements even when the previous configuration is empty.
		// Ordinary readers continue to see the last committed release.
		if db.IsPostgres() {
			if _, lockErr := db.Exec(txCtx, "LOCK TABLE _onebase_config IN EXCLUSIVE MODE"); lockErr != nil {
				return lockErr
			}
		}
		var deployErr error
		version, deployErr = applyDeployment(txCtx, db, cfgRepo, dir, versionMessage)
		return deployErr
	})
	if err != nil {
		return nil, err
	}
	return version, nil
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
