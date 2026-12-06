package storage_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestReindexEntityFullTextLoadsTablePartsByPage(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		e := &metadata.Entity{
			Name: "Абоненты", Kind: metadata.KindCatalog,
			Fields: []metadata.Field{
				{Name: "Наименование", Type: metadata.FieldTypeString},
				{Name: "Примечание", Type: metadata.FieldTypeString},
			},
			Presentation: []string{"Наименование"},
			TableParts: []metadata.TablePart{
				{Name: "Контакты", Fields: []metadata.Field{
					{Name: "Телефон", Type: metadata.FieldTypeString},
					{Name: "Пометка", Type: metadata.FieldTypeString},
				}},
				{Name: "Договоры", Fields: []metadata.Field{
					{Name: "Договор", Type: metadata.FieldTypeString},
				}},
			},
		}
		require.NoError(t, db.Migrate(ctx, []*metadata.Entity{e}))
		first, long, empty := uuid.New(), uuid.New(), uuid.New()
		require.NoError(t, db.Upsert(ctx, e.Name, first, map[string]any{
			"Наименование": "Основной абонент", "Примечание": "Шапка",
		}, e))
		require.NoError(t, db.Upsert(ctx, e.Name, long, map[string]any{"Наименование": "Длинный текст"}, e))
		require.NoError(t, db.Upsert(ctx, e.Name, empty, map[string]any{"Наименование": "Пустой абонент"}, e))
		contacts, contracts := e.TableParts[0], e.TableParts[1]
		require.NoError(t, db.UpsertTablePartRows(ctx, e.Name, contacts.Name, first, []map[string]any{
			{"Телефон": "Номер один", "Пометка": "Пометка первая"},
			{"Телефон": "Номер один", "Пометка": "Пометка вторая"},
			{"Телефон": "Номер три", "Пометка": "Пометка третья"},
		}, contacts))
		require.NoError(t, db.UpsertTablePartRows(ctx, e.Name, contracts.Name, first,
			[]map[string]any{{"Договор": "Договор Альфа"}}, contracts))
		longText := strings.TrimSpace(strings.Repeat("текст ", 11000))
		require.NoError(t, db.UpsertTablePartRows(ctx, e.Name, contacts.Name, long,
			[]map[string]any{{"Телефон": longText}}, contacts))

		// Срез 175B принимает типизированные метаданные внутри storage.
		// Пользовательский YAML с таким fulltext откроется после среза C.
		e.FullTextSet = true
		e.FullText = []string{"Контакты.Телефон", "Примечание", "Договоры.Договор", "Контакты.Пометка"}
		capture := storage.InstallListSQLCaptureForTest(t, db)
		read := func() map[string]string {
			t.Helper()
			rows, err := db.Query(ctx, "SELECT title, body FROM _fts")
			require.NoError(t, err)
			defer rows.Close()
			docs := make(map[string]string)
			for rows.Next() {
				var title, body string
				require.NoError(t, rows.Scan(&title, &body))
				require.NotContains(t, docs, title, "повтор строки владельца")
				docs[title] = body
			}
			require.NoError(t, rows.Err())
			return docs
		}

		n, err := db.ReindexEntityFullText(ctx, e, 2)
		require.NoError(t, err)
		require.Equal(t, 3, n)
		var reads []int
		for _, query := range capture.Queries() {
			if strings.HasPrefix(query.SQL, "SELECT parent_id,") {
				require.Contains(t, query.SQL, "ORDER BY parent_id, строка, id")
				reads = append(reads, len(query.Args))
			}
		}
		require.Equal(t, []int{2, 2, 1, 1}, reads, "один запрос на ТЧ каждой непустой страницы")

		docs := read()
		require.Len(t, docs, 2)
		require.Equal(t, "Номер один Номер один Номер три Шапка Договор Альфа Пометка первая Пометка вторая Пометка третья",
			docs["Основной абонент"])
		require.Equal(t, 64*1024, utf8.RuneCountInString(docs["Длинный текст"]))
		require.True(t, strings.HasPrefix(longText, docs["Длинный текст"]))
		matches, err := db.SearchFullText(ctx, storage.FTSQuery{Text: "альфа"})
		require.NoError(t, err)
		require.Len(t, matches, 1)
		require.Equal(t, first, matches[0].ID)
		require.Equal(t, "Основной абонент", matches[0].Title)

		require.NoError(t, db.UpsertTablePartRows(ctx, e.Name, contacts.Name, first, nil, contacts))
		_, err = db.ReindexEntityFullText(ctx, e, 2)
		require.NoError(t, err)
		want := read()
		require.Equal(t, "Шапка Договор Альфа", want["Основной абонент"])

		_, err = db.Exec(ctx, "DROP TABLE "+metadata.TablePartTableName(e.Name, contracts.Name))
		require.NoError(t, err)
		n, err = db.ReindexEntityFullText(ctx, e, 2)
		require.Error(t, err)
		require.Zero(t, n)
		require.Equal(t, want, read(), "ошибка чтения ТЧ откатывает очистку прежнего индекса")
	})
}
