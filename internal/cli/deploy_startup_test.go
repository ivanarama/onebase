package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/configcheck"
	"github.com/ivantit66/onebase/internal/configdb"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/storage"
)

// Конфигурация, с которой `onebase run` не стартует, не проходит ни deploy, ни
// check (#2874). Сервер при старте читает не только метаданные: роли
// (auth.LoadRolesYAML) и регламентные задания (планировщик отвергает задание
// без имени и одинаковые имена без учёта регистра). Deploy проверял одни
// метаданные и публиковал такую конфигурацию, а check говорил «OK».

// startupFixture — рабочая конфигурация: справочник, роль и регламентное
// задание.
func startupFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeProcrunFixture(t, dir, "config/app.yaml", "name: deploy-startup\n")
	writeProcrunFixture(t, dir, "catalogs/Товар.yaml", "name: Товар\nfields:\n  - name: Наименование\n    type: string\n")
	writeProcrunFixture(t, dir, "roles/Кладовщик.yaml", "name: Кладовщик\ncatalogs:\n  Товар: [read]\n")
	writeProcrunFixture(t, dir, "scheduled/обмен.yaml", "name: Обмен\nschedule: \"@every 1h\"\nprocessor: Обмен\nenabled: false\n")
	return dir
}

// startupBreakage — правка, после которой сервер с конфигурацией не стартует:
// file — какой файл она добавляет, want — что обязана назвать причина.
type startupBreakage struct {
	name, file, body, want string
}

var startupBreakages = []startupBreakage{
	// Опечатка в квадратной скобке: сервер падает на «load roles».
	{"broken role", "roles/Оператор.yaml", "name: Оператор\ncatalogs:\n  Товар: [read\n", "Оператор.yaml"},
	// Имена заданий сравниваются без учёта регистра: «duplicate job name».
	{"duplicate job name", "scheduled/обмен2.yaml", "name: обмен\nschedule: \"@every 2h\"\nprocessor: Обмен\nenabled: false\n", "обмен"},
	// Задание без имени: «job name is required».
	{"job without name", "scheduled/безымянное.yaml", "schedule: \"@every 3h\"\nprocessor: Обмен\nenabled: false\n", "name is required"},
}

// check называет то же, на чём сервер не стартует, и выходит с ошибкой.
func TestCheckRejectsConfigurationThatStopsServerStartup(t *testing.T) {
	dir := startupFixture(t)
	if out, err := runCheckCmd(t, runCheck, dir, map[string]string{"json": "true"}); err != nil {
		t.Fatalf("check rejected the working configuration: %v\n%s", err, out)
	}
	for _, tc := range startupBreakages {
		t.Run(tc.name, func(t *testing.T) {
			dir := startupFixture(t)
			writeProcrunFixture(t, dir, tc.file, tc.body)
			out, err := runCheckCmd(t, runCheck, dir, map[string]string{"json": "true"})
			var result configcheck.Result
			if e := json.Unmarshal([]byte(out), &result); e != nil {
				t.Fatalf("check --json: %v\n%s", e, out)
			}
			if !errors.Is(err, errSilentExit) || result.OK {
				t.Fatalf("check passed a configuration the server refuses to start (%s): %v\n%s", tc.file, err, out)
			}
			found := false
			for _, issue := range result.Issues {
				if strings.Contains(issue.Message, tc.want) {
					found = true
				}
			}
			if !found {
				t.Errorf("check does not name the cause %q: %+v", tc.want, result.Issues)
			}
		})
	}
}

// Транзакция deploy (та, что runDeploy открывает в deployRelease) отказывает
// до публикации: прежние файлы и версия остаются, сломанный файл в базу не
// попадает. На обоих диалектах — сама транзакция от СУБД не зависит.
func TestDeployTransactionRejectsConfigurationThatStopsServerStartup(t *testing.T) {
	for _, tc := range startupBreakages {
		t.Run(tc.name, func(t *testing.T) {
			dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
				ctx := context.Background()
				dir := startupFixture(t)
				repo := configdb.New(db)
				if err := repo.EnsureSchema(ctx); err != nil {
					t.Fatal(err)
				}
				deploy := func(message string) error {
					return db.WithTx(ctx, func(txCtx context.Context) error {
						_, err := applyDeployment(txCtx, db, repo, dir, message)
						return err
					})
				}
				if err := deploy("working"); err != nil {
					t.Fatalf("deploy of the working configuration: %v", err)
				}
				writeProcrunFixture(t, dir, tc.file, tc.body)
				err := deploy("broken")
				if err == nil {
					t.Fatalf("deploy published %s that stops the server from starting", tc.file)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("deploy error does not name the cause %q: %v", tc.want, err)
				}
				if _, found, err := repo.ReadFile(ctx, tc.file); err != nil || found {
					t.Errorf("refused deploy left %s in the configuration: found=%v err=%v", tc.file, found, err)
				}
				versions, err := repo.ListVersions(ctx, 0)
				if err != nil || len(versions) != 1 {
					t.Errorf("refused deploy changed configuration versions: %d %v", len(versions), err)
				}
			})
		})
	}
}

// Публичная команда deploy (только PostgreSQL) не публикует конфигурацию, на
// которой следующий `run --config-source database` упал бы при старте.
func TestDeployRejectsConfigurationThatStopsServerStartup(t *testing.T) {
	for _, tc := range startupBreakages {
		t.Run(tc.name, func(t *testing.T) {
			dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
				if db.Dialect().Name() == "sqlite" {
					t.Skip("deploy supports PostgreSQL only")
				}
				ctx := context.Background()
				dir := startupFixture(t)
				args := append([]string{"deploy", "--project", dir}, longIdentDatabaseArgs(t, db)...)
				if err := executeLongIdentCommand(t, args); err != nil {
					t.Fatalf("first deploy: %v", err)
				}
				writeProcrunFixture(t, dir, tc.file, tc.body)
				err := executeLongIdentCommand(t, args)
				if err == nil {
					t.Fatalf("deploy published %s that stops the server from starting", tc.file)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("deploy error does not name the cause %q: %v", tc.want, err)
				}
				var published int
				if err := db.QueryRow(ctx, "SELECT count(*) FROM _onebase_config WHERE path = $1", tc.file).Scan(&published); err != nil {
					t.Fatal(err)
				}
				if published != 0 {
					t.Errorf("refused deploy left %s in the current configuration", tc.file)
				}
				versions, err := configdb.New(db).ListVersions(ctx, 0)
				if err != nil || len(versions) != 1 {
					t.Errorf("refused deploy changed configuration versions: %d %v", len(versions), err)
				}
			})
		})
	}
}
