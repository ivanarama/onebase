package ui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

// Повторная запись формы с той же датой добавляла в историю строку о смене
// «Даты»: база отдаёт момент в UTC, форма — в местной зоне, а журнал сравнивал
// их тексты. Зону задаёт сам тест: на машине в UTC тексты совпадают.
// С флажком то же самое: SQLite отдаёт его числом 1, а форма — значением true.
func TestDocumentHistory_UnchangedFieldsAreNotLogged(t *testing.T) {
	saved := time.Local
	t.Cleanup(func() { time.Local = saved })
	for _, zone := range []*time.Location{
		time.FixedZone("UTC+5", 5*60*60), time.FixedZone("UTC-5", -5*60*60),
	} {
		t.Run(zone.String(), func(t *testing.T) {
			time.Local = zone
			dbtest.ForEachDialect(t, checkDocumentHistoryUnchanged)
		})
	}
}

func checkDocumentHistoryUnchanged(t *testing.T, db *storage.DB) {
	doc := &metadata.Entity{
		Name: "ДокументИстории", Kind: metadata.KindDocument,
		Fields: []metadata.Field{
			{Name: "Дата", Type: metadata.FieldTypeDate},
			{Name: "Оплачен", Type: metadata.FieldTypeBool},
			{Name: "Комментарий", Type: metadata.FieldTypeString},
		},
	}
	s := newSubmitTestServerOn(t, db, []*metadata.Entity{doc})
	router := chi.NewRouter()
	s.Mount(router)
	ctx := t.Context()

	base := "/ui/document/" + url.PathEscape(doc.Name)
	save := func(path, date, paid, comment string) {
		t.Helper()
		body := url.Values{"Дата": {date}, "Оплачен": {paid}, "Комментарий": {comment}}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST %s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}

	save(base+"/new", "2026-12-29T00:00:00", "true", "первый")
	rows, err := db.List(ctx, doc.Name, doc, storage.ListParams{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("документ не создан: строк %d, err=%v", len(rows), err)
	}
	id, err := uuid.Parse(rows[0]["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	record := base + "/" + id.String()

	// Строки об изменении реквизита, которые пользователь видит на странице истории.
	history := func() string {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, record+"/history", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("история: status=%d body=%s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	changes := func(field string) int {
		t.Helper()
		return strings.Count(history(), ">"+field+"</td>")
	}

	// Меняем только комментарий: дата и флажок уезжают в форме прежними.
	save(record, "2026-12-29T00:00:00", "true", "второй")
	if n := changes("Комментарий"); n != 1 {
		t.Fatalf("строк о «Комментарии»: %d, ожидалась 1", n)
	}
	if n := changes("Дата"); n != 0 {
		t.Errorf("дата не менялась, а строк о ней в истории: %d", n)
	}
	if n := changes("Оплачен"); n != 0 {
		t.Fatalf("флажок не менялся, а строк о нём в истории: %d", n)
	}

	// Перенос на час — тот же день, но другой момент.
	save(record, "2026-12-29T01:00:00", "true", "второй")
	if n := changes("Дата"); n != 1 {
		t.Fatalf("после смены времени строк о «Дате»: %d, ожидалась 1", n)
	}

	// Снятый флажок — изменение, и «было» читается одинаково на обеих СУБД.
	save(record, "2026-12-29T01:00:00", "false", "второй")
	if n := changes("Оплачен"); n != 1 {
		t.Fatalf("после снятия флажка строк об «Оплачен»: %d, ожидалась 1", n)
	}
	if page := history(); !strings.Contains(page, ">true</td>") || !strings.Contains(page, ">false</td>") {
		t.Fatal("снятие флажка записано не как «true → false»")
	}
}
