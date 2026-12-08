package ui

// Точные числа и порядок ключей JSON на путях, которые разбирают JSON для
// прикладного кода мимо ПрочитатьJSON: конверт входного шлюза (план 90) и
// Запрос.ТелоJSON() HTTP-сервиса (#2869, #2887). Проект собирается из YAML и
// грузится тем же project.Load, что и у onebase run; запросы идут настоящим
// диспетчером /hs/*.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
)

// Обработчик шлюза возвращает то, что увидел: event_id, payload целиком и
// ключи payload в порядке обхода Для Каждого.
var jsonExactProjectFiles = map[string]string{
	"intake/numprobe.yaml": `name: NumProbe
transport: http
endpoint: /hs/intake/num
handler: NumProbe
auth: none
idempotency:
  key: event_id
`,
	"src/NumProbe.module.os": `Функция Обработать(Конверт) Экспорт
    Данные = Конверт.Получить("payload");
    Ключи = "";
    Для Каждого КЗ Из Данные Цикл
        Ключи = Ключи + КЗ.Ключ + ",";
    КонецЦикла;
    Итог = Новый Соответствие;
    Итог.Вставить("event_id", Конверт.Получить("event_id"));
    Итог.Вставить("payload", Данные);
    Итог.Вставить("keys", Ключи);
    Возврат Итог;
КонецФункции
`,
	"services/probe.yaml": `name: Проба
root_url: probe
auth: none
templates:
  - template: /
    methods:
      POST: Эхо
`,
	"src/Проба.service.os": `Функция Эхо(Запрос) Экспорт
    Тело = Запрос.ТелоJSON();
    Ключи = "";
    Для Каждого КЗ Из Тело Цикл
        Ключи = Ключи + КЗ.Ключ + ",";
    КонецЦикла;
    Возврат ОтветТекст(200, Ключи + "|" + ЗаписатьJSON(Тело) + "|" + ЗаписатьJSON(ПрочитатьJSON(Запрос.ПолучитьТелоКакСтроку())));
КонецФункции
`,
}

func newJSONExactServer(t *testing.T) *Server {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	for name, text := range jsonExactProjectFiles {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	proj, err := project.Load(dir)
	if err != nil {
		t.Fatalf("загрузка проекта: %v", err)
	}
	t.Cleanup(proj.Close)

	db, err := storage.ConnectSQLite(ctx, filepath.Join(t.TempDir(), "json-exact.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := db.EnsureServiceSchema(ctx); err != nil {
		t.Fatalf("служебная схема: %v", err)
	}
	if err := db.Migrate(ctx, proj.Entities); err != nil {
		t.Fatalf("схема проекта: %v", err)
	}
	if err := db.SaveNetworkEnabled(ctx, true); err != nil {
		t.Fatalf("включение HTTP-сервисов: %v", err)
	}
	s, reg, err := NewOfflineServer(proj, db)
	if err != nil {
		t.Fatalf("runtime проекта: %v", err)
	}
	reg.LoadHTTPServices(proj.HTTPServices)
	reg.LoadIntakes(proj.Intakes)
	s.maxFileSizeBytes = 1 << 20
	return s
}

// postJSONExact шлёт тело настоящим диспетчером /hs/* и разбирает ответ без
// float64 — иначе тест сам округлил бы то, что проверяет.
func postJSONExact(t *testing.T, s *Server, path, body string) (int, map[string]any, string) {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	s.serviceDispatch(w, r)
	var got map[string]any
	dec := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	dec.UseNumber()
	_ = dec.Decode(&got)
	return w.Code, got, w.Body.String()
}

// intakeResultField — поле бизнес-результата из ответа приёмки как литерал.
func intakeResultField(got map[string]any, name string) string {
	result, _ := got["result"].(map[string]any)
	if result == nil || result[name] == nil {
		return ""
	}
	return fmt.Sprint(result[name])
}

// orderedProbeBody — объект, где числа не помещаются во float64, а ключи идут
// не по алфавиту; второй результат — ключи в порядке документа.
func orderedProbeBody() (string, string) {
	var body, keys strings.Builder
	body.WriteString(`{"id":9007199254740993,"big":9223372036854775807,"amount":999999999999999.99`)
	keys.WriteString("id,big,amount,")
	for i := 29; i >= 0; i-- {
		fmt.Fprintf(&body, `,"k%02d":%d`, i, i)
		fmt.Fprintf(&keys, "k%02d,", i)
	}
	body.WriteString("}")
	return body.String(), keys.String()
}

var exactProbeNumbers = map[string]string{
	"id":     "9007199254740993",
	"big":    "9223372036854775807",
	"amount": "999999999999999.99",
}

// Разные event_id больше 2^53 — разные события (#2869). Через float64 пары
// ниже давали один ключ идемпотентности: второе событие получало «Дубль» и не
// обрабатывалось, а при другом payload уходило в карантин schema_mismatch.
func TestIntakeKeepsLargeNumericEventIDsApart(t *testing.T) {
	s := newJSONExactServer(t)
	for _, tc := range []struct{ id, payload string }{
		{"9007199254740993", `{"id":1}`},
		{"9007199254740992", `{"id":1}`},
		{"1234567890123456789", `{"id":2}`},
		{"1234567890123456788", `{"id":3}`},
	} {
		code, got, raw := postJSONExact(t, s, "/hs/intake/num", `{"event_id":`+tc.id+`,"payload":`+tc.payload+`}`)
		if code != http.StatusOK || got["status"] != "Принято" {
			t.Fatalf("event_id %s: code=%d body=%s, ожидалось «Принято»", tc.id, code, raw)
		}
		if seen := intakeResultField(got, "event_id"); seen != tc.id {
			t.Fatalf("event_id %s: обработчик увидел %s", tc.id, seen)
		}
	}

	// Повторная доставка — по-прежнему «Дубль», и сохранённый для неё
	// результат отдаёт то же точное число.
	code, got, raw := postJSONExact(t, s, "/hs/intake/num", `{"event_id":9007199254740993,"payload":{"id":1}}`)
	if code != http.StatusOK || got["status"] != "Дубль" {
		t.Fatalf("повторная доставка: code=%d body=%s, ожидался «Дубль»", code, raw)
	}
	if seen := intakeResultField(got, "event_id"); seen != "9007199254740993" {
		t.Fatalf("сохранённый результат повторной доставки: event_id=%s, тело %s", seen, raw)
	}
}

// Обработчик шлюза видит в Конверте те же числа и тот же порядок ключей, что
// дал бы ПрочитатьJSON на том же тексте (#2869, #2887), и в ответ отправителю
// результат уходит без округления.
func TestIntakeHandlerSeesExactNumbersInDocumentOrder(t *testing.T) {
	s := newJSONExactServer(t)
	body, keys := orderedProbeBody()
	code, got, raw := postJSONExact(t, s, "/hs/intake/num", `{"event_id":"E1","payload":`+body+`}`)
	if code != http.StatusOK || got["status"] != "Принято" {
		t.Fatalf("code=%d body=%s, ожидалось «Принято»", code, raw)
	}
	if seen := intakeResultField(got, "keys"); seen != keys {
		t.Fatalf("порядок ключей payload в обработчике:\n  %s\nожидался порядок документа:\n  %s", seen, keys)
	}
	result, _ := got["result"].(map[string]any)
	payload, _ := result["payload"].(map[string]any)
	for name, want := range exactProbeNumbers {
		if seen := fmt.Sprint(payload[name]); seen != want {
			t.Errorf("payload.%s: обработчик увидел %s, прислано %s", name, seen, want)
		}
	}
}

// Запрос.ТелоJSON() разбирает тело тем же разбором, что ПрочитатьJSON: одно и
// то же тело даёт одни и те же числа и один порядок ключей (#2869, #2887).
func TestServiceBodyJSONMatchesReadJSON(t *testing.T) {
	s := newJSONExactServer(t)
	body, keys := orderedProbeBody()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/hs/probe", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	s.serviceDispatch(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
	parts := strings.Split(w.Body.String(), "|")
	if len(parts) != 3 {
		t.Fatalf("ответ сервиса не из трёх частей: %s", w.Body.String())
	}
	if parts[0] != keys {
		t.Errorf("порядок ключей ТелоJSON:\n  %s\nожидался порядок документа:\n  %s", parts[0], keys)
	}
	if parts[1] != parts[2] {
		t.Errorf("ТелоJSON и ПрочитатьJSON разошлись:\n  ТелоJSON:      %s\n  ПрочитатьJSON: %s", parts[1], parts[2])
	}
	for name, want := range exactProbeNumbers {
		if !strings.Contains(parts[1], `"`+name+`":`+want) {
			t.Errorf("ТелоJSON потерял %s=%s: %s", name, want, parts[1])
		}
	}
}

// Тот же event_id, payload отличается только цифрами, которых float64 не
// различает, — это другое тело: карантин schema_mismatch, а не «Дубль».
func TestIntakeDetectsPayloadDifferingBeyondFloatPrecision(t *testing.T) {
	s := newJSONExactServer(t)
	code, got, raw := postJSONExact(t, s, "/hs/intake/num", `{"event_id":"P1","payload":{"order":1234567890123456789}}`)
	if code != http.StatusOK || got["status"] != "Принято" {
		t.Fatalf("первое событие: code=%d body=%s", code, raw)
	}
	code, got, raw = postJSONExact(t, s, "/hs/intake/num", `{"event_id":"P1","payload":{"order":1234567890123456788}}`)
	if code != http.StatusAccepted || got["status"] != "Карантин" || got["reason"] != "schema_mismatch" {
		t.Fatalf("другое тело под тем же ключом: code=%d body=%s, ожидался карантин schema_mismatch", code, raw)
	}
}

// seedLegacyIntakeRow записывает строку идемпотентности так, как её записывала
// приёмка до точного разбора чисел: конверт через json.Unmarshal в float64,
// ключ — fmt %v, отпечаток — sha256 от json.Marshal того же payload.
func seedLegacyIntakeRow(t *testing.T, s *Server, envelope, status, ref string) (key, hash string) {
	t.Helper()
	var top map[string]any
	if err := json.Unmarshal([]byte(envelope), &top); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(top["payload"])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	key, hash = fmt.Sprintf("%v", top["event_id"]), hex.EncodeToString(sum[:])
	if _, err := s.store.InsertIntakeLogIfNew(context.Background(), storage.IntakeLogRow{
		Intake: "NumProbe", Key: key, PayloadHash: hash, Status: status, ResultRef: ref, ReceivedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	return key, hash
}

// События, принятые до точного разбора чисел, по-прежнему гасят повторные
// доставки. Тогда числовой event_id записывался в ключ через float64
// (1234567 → "1.234567e+06"), а отпечаток payload — по округлённым числам. Без
// сверки с прежней записью повторная доставка после обновления получила бы
// новый ключ и прошла обработку второй раз.
func TestIntakeRecognisesEventsAcceptedBeforeExactNumbers(t *testing.T) {
	s := newJSONExactServer(t)
	post := func(t *testing.T, envelope string) (int, map[string]any, string) {
		t.Helper()
		return postJSONExact(t, s, "/hs/intake/num", envelope)
	}
	// Предпосылка: прежняя запись ключа отличается от точной, иначе подтест
	// не доходит до сверки с прежней формой и проходит впустую.
	seed := func(t *testing.T, envelope, ref, wantLegacyKey string) {
		t.Helper()
		if key, _ := seedLegacyIntakeRow(t, s, envelope, storage.IntakeStatusProcessed, ref); key != wantLegacyKey {
			t.Fatalf("прежний ключ %q, ожидался %q", key, wantLegacyKey)
		}
	}

	t.Run("целый event_id", func(t *testing.T) {
		const envelope = `{"event_id":1234567,"payload":{"id":1}}`
		seed(t, envelope, "old-1", "1.234567e+06")
		code, got, raw := post(t, envelope)
		if code != http.StatusOK || got["status"] != "Дубль" || got["ref"] != "old-1" {
			t.Fatalf("code=%d body=%s, ожидался «Дубль» прежнего события old-1", code, raw)
		}
	})

	t.Run("целый event_id с другим телом — конфликт, как и раньше", func(t *testing.T) {
		seed(t, `{"event_id":7654321,"payload":{"id":1}}`, "old-2", "7.654321e+06")
		code, got, raw := post(t, `{"event_id":7654321,"payload":{"id":2}}`)
		if code != http.StatusAccepted || got["status"] != "Карантин" || got["reason"] != "schema_mismatch" {
			t.Fatalf("code=%d body=%s, ожидался карантин schema_mismatch", code, raw)
		}
	})

	t.Run("event_id за пределом 2^53", func(t *testing.T) {
		const envelope = `{"event_id":1234567890123456789,"payload":{"id":3}}`
		seed(t, envelope, "old-3", "1.2345678901234568e+18")
		code, got, raw := post(t, envelope)
		if code != http.StatusOK || got["status"] != "Дубль" || got["ref"] != "old-3" {
			t.Fatalf("code=%d body=%s, ожидался «Дубль» прежнего события old-3", code, raw)
		}
		// Соседний идентификатор float64 округлял в тот же ключ. Прежняя
		// запись неоднозначна, поэтому чужое тело — не конфликт, а новое
		// событие.
		code, got, raw = post(t, `{"event_id":1234567890123456788,"payload":{"id":4}}`)
		if code != http.StatusOK || got["status"] != "Принято" {
			t.Fatalf("соседний event_id: code=%d body=%s, ожидалось «Принято»", code, raw)
		}
	})

	t.Run("строковый ключ, в payload число за пределом float64", func(t *testing.T) {
		const envelope = `{"event_id":"L1","payload":{"order":1234567890123456789,"amount":999999999999999.99}}`
		seed(t, envelope, "old-4", "L1")
		code, got, raw := post(t, envelope)
		if code != http.StatusOK || got["status"] != "Дубль" || got["ref"] != "old-4" {
			t.Fatalf("code=%d body=%s, ожидался «Дубль» прежнего события old-4", code, raw)
		}
	})
}

// Карантин, записанный до перехода на точные числа, повторяется из монитора
// приёмки: отпечаток его строки посчитан по округлённым числам, и replay обязан
// его узнать. Сам обработчик при повторе видит точные числа.
func TestIntakeReplaysQuarantineRecordedBeforeExactNumbers(t *testing.T) {
	s := newJSONExactServer(t)
	ctx := context.Background()
	const envelope = `{"event_id":"Q1","payload":{"order":1234567890123456789}}`
	key, _ := seedLegacyIntakeRow(t, s, envelope, storage.IntakeStatusQuarantined, "")
	dlqID, err := s.store.InsertIntakeDLQ(ctx, storage.IntakeDLQEntry{
		Intake: "NumProbe", Key: key, Payload: envelope,
		Reason: "handler_error", Error: "boom", QuarantinedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	form := url.Values{"intake": {"NumProbe"}, "dlq_id": {dlqID}}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/ui/admin/intake/replay", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.intakeMonitorReplay(w, r)
	if w.Code != http.StatusFound || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("replay: code=%d location=%s", w.Code, w.Header().Get("Location"))
	}
	row, found, err := s.store.GetIntakeLog(ctx, "NumProbe", "", key)
	if err != nil || !found || row.Status != storage.IntakeStatusProcessed {
		t.Fatalf("после replay строка %+v (found=%v, err=%v), ожидался processed", row, found, err)
	}
	if !strings.Contains(row.BusinessResult, `"order":1234567890123456789`) {
		t.Fatalf("результат повтора сохранён с округлением: %s", row.BusinessResult)
	}
}
