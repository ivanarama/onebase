package configcheck

import (
	"context"
	"fmt"
	oblog "github.com/ivantit66/onebase/internal/logging"
	"os"
	"path/filepath"
	"strings"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/version"
)

// Options tunes the complete configuration validation.
type Options struct {
	// Lint enables advisory checks that report warnings only. These checks are
	// intentionally separate from the default validation path so `onebase check`
	// remains a strict correctness gate while `onebase check --lint` can surface
	// maintainability smells.
	Lint bool
}

// RunFull performs the complete configuration validation used by both
// `onebase check` and the web configurator "check all" endpoint.
func RunFull(dir string) Result {
	return RunFullWithOptions(dir, Options{})
}

// RunFullWithOptions is RunFull plus opt-in advisory lint warnings.
func RunFullWithOptions(dir string, opts Options) Result {
	dirIssues, dirWarnings := CheckDir(dir)
	issues := append(dirIssues, CheckFormChoiceFilterYAML(dir)...)
	issues = append(issues, CheckNumericTypeYAML(dir)...)
	warnings := dirWarnings
	if opts.Lint {
		warnings = append(warnings, CheckLintYAML(dir)...)
	}
	appCfg, appCfgErr := project.LoadConfig(dir)
	if appCfgErr != nil && !AlreadyReported(issues, appCfgErr.Error()) {
		issues = append(issues, Issue{Message: "config/app.yaml: " + appCfgErr.Error()})
	}
	if appCfgErr == nil {
		warnings = append(warnings, deprecatedAppConfigWarnings(appCfg)...)
		if warning := version.MinimumWarning(appCfg.MinEngineVersion); warning != nil {
			warnings = append(warnings, Issue{
				File: "config/app.yaml", Code: "config.min-engine-version",
				Message:      warning.Error(),
				SuggestedFix: "Проверьте min_engine_version и версию движка (onebase version).",
			})
		}
	}

	if proj, err := project.Load(dir); err == nil {
		strictLexicalScope := appCfgErr == nil && appCfg != nil && appCfg.DSL != nil && appCfg.DSL.StrictLexicalScope
		issues = append(issues, checkScheduledProcessors(proj)...)
		issues = append(issues, CheckQueries(proj)...)
		issues = append(issues, CheckWidgetRefreshOn(proj)...)
		issues = append(issues, CheckWidgetSource(proj)...)
		issues = append(issues, CheckWidgetFilters(proj)...)
		issues = append(issues, CheckReportComposition(proj)...)
		issues = append(issues, CheckJournalConditional(proj)...)
		issues = append(issues, CheckFormConditional(proj)...)
		issues = append(issues, CheckFormElementKind(proj)...)
		issues = append(issues, CheckFormConceal(proj)...)
		issues = append(issues, CheckFormChoiceFilter(proj)...)
		issues = append(issues, CheckFormChoiceContext(proj)...)
		issues = append(issues, CheckFormAdminOnly(proj)...)
		issues = append(issues, CheckFormChoiceFolders(proj)...)
		issues = append(issues, CheckFormVirtualColumns(proj)...)
		issues = append(issues, CheckFormTablePartColumns(proj)...)
		issues = append(issues, CheckFormListFilters(proj)...)
		issues = append(issues, CheckReportOutputFormat(proj)...)
		roles, rolesErr := auth.LoadRolesYAML(filepath.Join(dir, "roles"))
		if rolesErr != nil && !AlreadyReported(issues, rolesErr.Error()) {
			issues = append(issues, Issue{Message: "roles: " + rolesErr.Error()})
		}
		issues = append(issues, CheckCrossRefs(proj, roles)...)
		issues = append(issues, CheckUserCardPolicies(dir, proj, roles)...)
		warnings = append(warnings, CheckFieldTypes(proj)...)
		warnings = append(warnings, CheckLayoutWarnings(proj)...)
		warnings = append(warnings, CheckFormFieldFormat(proj)...)
		warnings = append(warnings, CheckFormEventDispatch(proj)...)
		warnings = append(warnings, CheckFormMask(proj)...)
		warnings = append(warnings, CheckFormLayout(proj)...)
		warnings = append(warnings, CheckFormKeyPlacement(proj)...)
		warnings = append(warnings, CheckFormProps(proj)...)
		warnings = append(warnings, CheckFormReadonlyConflict(proj)...)
		warnings = append(warnings, CheckFormBackground(proj)...)
		warnings = append(warnings, CheckFormOKPost(proj)...)
		warnings = append(warnings, CheckFormPlacement(dir, proj)...)
		warnings = append(warnings, CheckSecretHygiene(appCfg, proj)...)
		warnings = append(warnings, CheckStages(proj)...)
		warnings = append(warnings, CheckWidgetRefreshOnPublisherWarnings(proj)...)
		issues = append(issues, CheckHTTPServices(proj)...)
		warnings = append(warnings, CheckHTTPServiceAuthWarnings(proj)...)
		issues = append(issues, CheckExchangePlans(proj)...)
		issues = append(issues, CheckIntakes(proj)...)
		issues = append(issues, CheckPages(proj)...)
		issues = append(issues, CheckReferencePages(proj)...)
		issues = append(issues, CheckNameCollisions(proj)...)
		if strictLexicalScope {
			issues = append(issues, CheckStrictLexicalScope(dir, proj)...)
		}
		if opts.Lint {
			lintWarnings := CheckLintProject(dir, proj, roles)
			if strictLexicalScope {
				lintWarnings = excludeIssueCode(lintWarnings, "dsl.cross-scope-read")
			}
			warnings = append(warnings, lintWarnings...)
		}
		if db, closeDB, derr := BuildSchemaDB(proj); derr == nil {
			validate := func(sql string) error { return db.ValidateQuery(context.Background(), sql) }
			issues = append(issues, CheckQueriesExecutable(proj, validate)...)
			issues = append(issues, CheckModuleQueries(proj, validate)...)
			closeDB()
		} else {
			issues = append(issues, CheckModuleQueries(proj, nil)...)
		}
		proj.Close()
	} else if !AlreadyReported(issues, err.Error()) {
		issues = append(issues, Issue{Message: "Project.Load: " + err.Error()})
	}

	return NewResult(issues, warnings)
}

func deprecatedAppConfigWarnings(cfg *project.AppConfig) []Issue {
	if cfg == nil {
		return nil
	}
	warning := func(key, fix string) Issue {
		return Issue{
			File:         "config/app.yaml",
			Kind:         "Конфигурация приложения",
			Code:         "config.deprecated-key",
			Message:      "устаревшая настройка " + key + " принята для совместимости, но игнорируется",
			SuggestedFix: fix,
		}
	}
	var warnings []Issue
	if cfg.Attachments != nil {
		if cfg.Attachments.DeprecatedStorageType != "" {
			warnings = append(warnings, warning(
				"attachments.storage_type",
				"Удалите ключ; режим хранения файлов задаётся в настройках информационной базы.",
			))
		}
		if cfg.Attachments.DeprecatedStorageLocation != "" {
			warnings = append(warnings, warning(
				"attachments.storage_location",
				"Удалите ключ; расположением файлов управляет хранилище OneBase.",
			))
		}
		if len(cfg.Attachments.DeprecatedOfficeAllowedTypes) > 0 {
			warnings = append(warnings, warning(
				"attachments.office_allowed_types",
				"Перенесите нужные расширения в attachments.allowed_types и удалите ключ.",
			))
		}
	}
	if cfg.DeprecatedRussianPost != nil {
		warnings = append(warnings, warning(
			"russian_post",
			"Перенесите проектные настройки интеграции в собственные метаданные/константы конфигурации.",
		))
	}
	return warnings
}
func excludeIssueCode(in []Issue, code string) []Issue {
	if len(in) == 0 {
		return in
	}
	out := in[:0]
	for _, is := range in {
		if is.Code != code {
			out = append(out, is)
		}
	}
	return out
}

// BuildSchemaDB creates a temporary SQLite database with the schema described by
// project metadata so executable query validation can PREPARE generated SQL.
func BuildSchemaDB(proj *project.Project) (*storage.DB, func(), error) {
	ctx := context.Background()
	f, err := os.CreateTemp("", "onebase_check_*.db")
	if err != nil {
		return nil, nil, err
	}
	path := f.Name()
	oblog.CloseQuiet("configcheck", "заготовку временной БД", f)
	db, err := storage.ConnectSQLite(ctx, path)
	if err != nil {
		oblog.RemoveQuiet("configcheck", path)
		return nil, nil, err
	}
	closer := func() { db.Close(); oblog.RemoveQuiet("configcheck", path) }
	steps := []func() error{
		func() error {
			return db.CheckLongIdents(ctx, proj.Entities, proj.Registers, proj.InfoRegisters, proj.AccountRegisters)
		},
		// System user references need the same auth schema as a running base.
		// Create it before application tables, without seeding any user accounts.
		func() error { return auth.NewRepo(db).EnsureSchema(ctx) },
		func() error { return db.Migrate(ctx, proj.Entities) },
		func() error { return db.MigrateRegisters(ctx, proj.Registers) },
		func() error { return db.MigrateInfoRegisters(ctx, proj.InfoRegisters) },
		func() error { return db.MigrateConstants(ctx, proj.Constants) },
		func() error { return db.MigrateAccountRegisters(ctx, proj.AccountRegisters) },
		func() error { return db.EnsureAccountsTable(ctx) },
		func() error { return db.SyncAccounts(ctx, proj.ChartsOfAccounts) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			closer()
			return nil, nil, err
		}
	}
	return db, closer, nil
}

func checkScheduledProcessors(proj *project.Project) []Issue {
	known := make(map[string]bool, len(proj.Processors))
	for _, proc := range proj.Processors {
		known[strings.ToLower(proc.Name)] = true
	}
	var issues []Issue
	for _, job := range proj.ScheduledJobs {
		if !known[strings.ToLower(job.Processor)] {
			issues = append(issues, Issue{
				File: filepath.ToSlash(filepath.Join("scheduled", job.SourceFile)), Object: job.Name,
				Kind: "Регламентное задание", Code: "scheduled.processor-not-found",
				Message:      fmt.Sprintf("Задание %s ссылается на отсутствующую обработку %q", job.Name, job.Processor),
				SuggestedFix: "Проверьте processor в задании и имя обработки в processors/.",
			})
		}
	}
	return issues
}
