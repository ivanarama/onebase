// i18ncheck — проверка покрытия i18n: собирает все {{t $.Lang "..."}}
// из шаблонов в internal/ui и internal/launcher, а также Go-ключи
// i18nerr.New/Errorf/Wrapf и tr()/s.tr() в нескольких пакетах движка;
// сверяет с JSON-словарями в internal/i18n/locales и сообщает о ключах,
// которых нет ни в одной локали (кроме ru.json, который служит индексом
// языков — T() для ru возвращает ключ как есть).
//
// Запуск: go run ./tools/i18ncheck
// Exit 1 — если найдены непереведённые ключи (используется pre-commit-хуком).
package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ivantit66/onebase/internal/i18n"
)

// keyPatterns — список регулярных выражений для извлечения i18n-ключей.
//
// 1. Шаблонные ключи: {{t $.Lang "..."}} и {{t .Lang "..."}}
// 2. i18nerr.New("ключ") и i18nerr.Errorf("ключ", args...)
// 3. i18nerr.Wrapf(err, "ключ", args...)
// 4. tr(lang, "ключ") и s.tr(lang, "ключ") разбираются через Go AST ниже.
//
// Ключи i18nerr (2, 3) — тело Go-литерала, и перед сверкой со словарём оно
// раскодируется: Bundle.T ищет ключ таким, каким он стал после компиляции.
// Литерал "ДОМЕН\\пользователь" — это ключ с одной обратной косой чертой, а
// сырым он требовал от словаря ключ с двумя.
//
// Ограничение: в шаблонных ключах (1) Go-экранирование (например \n или \")
// не раскодируется — такие строки редки в UI-ключах.
var keyPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\{\{t\s+(?:\$[.\w]*|\.[.\w]*)\s+"((?:[^"\\]|\\.)*)"\s*\}\}`),
}

// errorKeyPatterns — ключи i18nerr: группа — тело интерпретируемого
// Go-литерала (см. keyPatterns).
var errorKeyPatterns = []*regexp.Regexp{
	regexp.MustCompile(`i18nerr\.(?:New|Errorf)\(\s*"((?:[^"\\]|\\.)*)"`),
	// (?s).*? вместо [^,]+: err-аргумент часто содержит запятые
	// (Wrapf(load(a, b), "ключ")) — жадность до первой запятой молча
	// теряла ключ из проверки.
	regexp.MustCompile(`(?s)i18nerr\.Wrapf\(.*?,\s*"((?:[^"\\]|\\.)*)"`),
}

// jsKeyPatterns — ключи из клиентских скриптов: там перевод берётся хелпером
// T("ключ") из словаря, отданного сервером (Bundle.Dict).
//
// Без этого обхода отчёт врал в самую опасную сторону: строки конструктора
// макетов в список ключей не попадали, и инструмент печатал «0 останется
// по-английски», хотя по-английски оставались десятки надписей. Контрибьютор,
// добавивший строку в скрипт, получал явное «всё в порядке».
var jsKeyPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\bT\(\s*"((?:[^"\\]|\\.)*)"\s*\)`),
}

// scannedDirs — каталоги, ключи которых сверяет гейт.
var scannedDirs = []string{
	"internal/ui",
	"internal/launcher",
	"internal/storage",
	"internal/dsl",
	"internal/query",
	"internal/entityservice",
	// internal/project — ошибки загрузки конфигурации: их читает пользователь
	// в окне «не удалось запустить базу», а гейт сюда не заглядывал, и
	// первый же i18nerr-ключ отсюда уехал бы в интерфейс по-русски на всех
	// языках.
	"internal/project",
	// internal/auth — отказы привязки учётной записи Windows: их показывают
	// Конфигуратор и карточка пользователя Предприятия.
	"internal/auth",
}

func main() {
	root, err := repoRoot()
	if err != nil {
		fail(err.Error())
	}
	keys, err := collectKeys(root, scannedDirs)
	if err != nil {
		fail(err.Error())
	}
	localesDir := filepath.Join(root, "internal", "i18n", "locales")
	human, err := loadDicts(localesDir)
	if err != nil {
		fail(err.Error())
	}
	machine, err := loadDicts(filepath.Join(localesDir, i18n.MachineDir))
	if err != nil {
		fail(err.Error())
	}
	delete(human, i18n.BaseLang) // ru.json — индекс, без значений

	// Гейт — только английский: он запасной вариант для всех прочих языков
	// (i18n.Bundle.T), поэтому дырка именно в en.json утекает в интерфейс
	// русской строкой. Раньше блокировал ключ, которого нет НИ В ОДНОЙ
	// локали: ключ, доехавший до одного лишь de, гейт проходил, а показывался
	// по-русски всем остальным.
	var missingEn []string
	for _, k := range keys {
		if _, ok := human[i18n.FallbackLang][k]; !ok {
			missingEn = append(missingEn, k)
		}
	}
	sort.Strings(missingEn)

	reportCoverage(os.Stdout, keys, human, machine)

	if len(missingEn) == 0 {
		fmt.Printf("OK — все ключи есть в %s.json (запасной язык интерфейса)\n", i18n.FallbackLang)
		return
	}
	fmt.Printf("\nFAIL — %d ключей нет в %s.json:\n", len(missingEn), i18n.FallbackLang)
	for _, k := range missingEn {
		fmt.Printf("  %q\n", k)
	}
	fmt.Printf("\nДобавьте переводы в internal/i18n/locales/%s.json — без них строка покажется по-русски во всех языках.\n", i18n.FallbackLang)
	os.Exit(1)
}

// reportCoverage печатает, сколько ключей в каждом языке ещё не переведено
// человеком и сколько из них закрывает машинный ярус.
//
// Язык считается заведённым, если есть хотя бы один его ярус. Список, собранный
// по одному человеческому, скрывал бы язык целиком: новый перевод приезжает
// машинным проходом (locales/machine/<lang>.json), а верхнего яруса до ревью
// носителем у него нет вовсе — в отчёте он не значился бы ни строкой, как будто
// его не добавляли.
func reportCoverage(w io.Writer, keys []string, human, machine map[string]map[string]string) {
	seen := map[string]bool{}
	for l := range human {
		seen[l] = true
	}
	for l := range machine {
		seen[l] = true
	}
	_, _ = fmt.Fprintf(w, "i18ncheck: %d keys in templates, %d locales\n", len(keys), len(seen))
	var langs []string
	for l := range seen {
		if l != i18n.FallbackLang {
			langs = append(langs, l)
		}
	}
	sort.Strings(langs)
	for _, l := range langs {
		var missing, byMachine int
		for _, k := range keys {
			if _, ok := human[l][k]; ok {
				continue
			}
			missing++
			if _, ok := machine[l][k]; ok {
				byMachine++
			}
		}
		if missing == 0 {
			continue
		}
		// Остаток после машинного яруса и есть то, что покажется
		// по-английски; это норма, принятая по #960, а не долг.
		_, _ = fmt.Fprintf(w, "  %s: %d не переведено человеком (%d закрыто машинным ярусом, %d останется по-английски)\n",
			l, missing, byMachine, missing-byMachine)
	}
}

func repoRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := cwd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", cwd)
		}
		dir = parent
	}
}

func collectKeys(root string, subdirs []string) ([]string, error) {
	seen := map[string]struct{}{}
	for _, sub := range subdirs {
		base := filepath.Join(root, filepath.FromSlash(sub))
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			isGo := strings.HasSuffix(path, ".go")
			// Клиентские скрипты переводятся тем же словарём, что и шаблоны, —
			// значит и в чек-лист ключей обязаны попадать. Минифицированный
			// вендоринг пропускаем: своих ключей там нет, а регулярка по
			// сжатому файлу даёт мусор.
			isJS := strings.HasSuffix(path, ".js") &&
				!strings.HasSuffix(path, ".min.js") &&
				!strings.HasSuffix(path, "_behavior_test.js")
			if !isGo && !isJS {
				return nil
			}
			// Пропускаем тестовые файлы: i18nerr-вызовы в *_test.go
			// не требуют переводов (тесты проверяют внутреннее поведение,
			// а не пользовательский интерфейс).
			if isGo && strings.HasSuffix(path, "_test.go") {
				return nil
			}
			data, err := os.ReadFile(path) //nolint:gosec // G122: обход идёт по каталогу проекта или по временному каталогу, который мы сами распаковали; переход на os.Root — отдельная задача, он меняет поведение
			if err != nil {
				return err
			}
			if isGo {
				fileKeys, err := extractGoKeys(data)
				if err != nil {
					return fmt.Errorf("parse %s: %w", path, err)
				}
				for _, key := range fileKeys {
					seen[key] = struct{}{}
				}
				return nil
			}
			for _, p := range jsKeyPatterns {
				for _, m := range p.FindAllSubmatch(data, -1) {
					seen[string(m[1])] = struct{}{}
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// extractGoKeys combines textual template extraction with syntax-aware Go-call
// extraction. The language argument to tr may be a selector or an arbitrary
// call expression (data.Lang, resolveLang(r), s.resolveLang(r), ...), so a
// regular expression over the first argument is necessarily incomplete.
func extractGoKeys(data []byte) ([]string, error) {
	seen := map[string]struct{}{}
	for _, p := range keyPatterns {
		for _, m := range p.FindAllSubmatch(data, -1) {
			seen[string(m[1])] = struct{}{}
		}
	}
	for _, p := range errorKeyPatterns {
		for _, m := range p.FindAllSubmatch(data, -1) {
			key := string(m[1])
			// Не раскодировалось — значит, регулярка поймала не литерал
			// (например, текст комментария); сверяем как есть, как раньше.
			if unquoted, err := strconv.Unquote(`"` + key + `"`); err == nil {
				key = unquoted
			}
			seen[key] = struct{}{}
		}
	}

	file, err := parser.ParseFile(token.NewFileSet(), "", data, 0)
	if err != nil {
		return nil, err
	}
	var unquoteErr error
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || !isTranslationCall(call.Fun) || len(call.Args) < 2 {
			return true
		}
		literal, ok := call.Args[1].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		key, err := strconv.Unquote(literal.Value)
		if err != nil {
			unquoteErr = err
			return false
		}
		seen[key] = struct{}{}
		return true
	})
	if unquoteErr != nil {
		return nil, unquoteErr
	}

	out := make([]string, 0, len(seen))
	for key := range seen {
		out = append(out, key)
	}
	sort.Strings(out)
	return out, nil
}

func isTranslationCall(fun ast.Expr) bool {
	switch fn := fun.(type) {
	case *ast.Ident:
		return fn.Name == "tr"
	case *ast.SelectorExpr:
		return fn.Sel.Name == "tr"
	default:
		return false
	}
}

func loadDicts(dir string) (map[string]map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var m map[string]string
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		lang := strings.TrimSuffix(e.Name(), ".json")
		out[lang] = m
	}
	return out, nil
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "i18ncheck:", msg)
	os.Exit(2)
}
