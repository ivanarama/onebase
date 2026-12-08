package intake

// Числа конверта без float64 (#2869). Раньше конверт разбирался json.Unmarshal
// в any, и каждое число проходило через float64: разные event_id больше 2^53
// сливались в один ключ идемпотентности, а отпечаток payload не различал цифр
// за пределами точности float64. Теперь числа остаются json.Number — литералом,
// как их прислал отправитель.
//
// Строки идемпотентности, принятые до перехода, записаны прежним способом, и
// они продолжают работать: ключ ищется и в прежней записи (findLegacyRow), а
// отпечаток сверяется и с прежним (payloadDigest.legacy).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/shopspring/decimal"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

// decodeExactJSON разбирает ровно одно JSON-значение в v: числа остаются
// json.Number, лишние данные после значения — ошибка, как и у json.Unmarshal.
func decodeExactJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF // пустой текст, а не конец потока
		}
		return err
	}
	if len(bytes.Trim(data[dec.InputOffset():], " \t\r\n")) != 0 {
		return errors.New("лишние данные после JSON-значения")
	}
	return nil
}

// DecodeBusinessResult разбирает бизнес-результат обработчика (JSON-объект) без
// float64: числа остаются json.Number и при повторной сериализации — в ответе
// транспорту, в строке идемпотентности, в ответе на повторную доставку —
// выходят теми же цифрами. Не объект — nil.
func DecodeBusinessResult(data []byte) map[string]any {
	var br map[string]any
	if err := decodeExactJSON(data, &br); err != nil {
		return nil
	}
	return br
}

// maxSafeInteger — граница, до которой float64 хранит каждое целое отдельно
// от соседей (2^53−1): прежняя запись такого числа однозначна.
const maxSafeInteger = 1<<53 - 1

// legacyField — запись поля конверта, которую до перехода давал Field: fmt %v
// от float64 (1234567 → "1.234567e+06"). exact=false — в эту запись сливались
// разные значения (целые за пределами ±(2^53−1), дроби), и строка, найденная
// по ней, может принадлежать другому событию.
func (e Envelope) legacyField(name string) (value string, exact bool) {
	n, ok := e.Top[name].(json.Number)
	if !ok {
		return e.Field(name), true
	}
	f, err := strconv.ParseFloat(n.String(), 64)
	if err != nil {
		// Число вне float64 прежний разбор отвергал вместе с конвертом —
		// строк с такой записью нет.
		return n.String(), true
	}
	i, err := n.Int64()
	return fmt.Sprintf("%v", f), err == nil && i >= -maxSafeInteger && i <= maxSafeInteger
}

// schemaVersionMatches сверяет schema_version конверта с объявленной. Число
// раньше сравнивалось в записи float64 (1.0 совпадало с "1"); точная запись
// это совпадение не отнимает, а добавляет своё (1.10 совпадает с "1.10").
func schemaVersionMatches(in *metadata.Intake, env Envelope) bool {
	if in.SchemaVersion == "" || env.Field("schema_version") == in.SchemaVersion {
		return true
	}
	legacy, _ := env.legacyField("schema_version")
	return legacy == in.SchemaVersion
}

// findLegacyRow ищет строку события, принятого до перехода: тогда числовой
// event_id и числовые поля scope записывались через float64. Без этой сверки
// повторная доставка такого события после обновления получила бы новый ключ и
// прошла бы обработку второй раз. Хранилище спрашивается, только если прежняя
// запись отличается от нынешней, то есть для числовых полей.
func (e *Engine) findLegacyRow(ctx context.Context, in *metadata.Intake, env Envelope,
	key, scope string, digest payloadDigest, now int64) (string, string, bool, error) {
	legacyKey, keyExact := env.legacyField(in.Idempotency.Key)
	legacyScope, scopeExact, err := scopeOf(in, env.legacyField)
	if err != nil {
		return "", "", false, err
	}
	if legacyKey == key && legacyScope == scope {
		return "", "", false, nil
	}
	row, found, err := e.Store.GetIntakeLog(ctx, in.Name, legacyScope, legacyKey)
	if err != nil || !found {
		return "", "", false, err
	}
	// Истёкшая обработанная строка ключ уже не держит (как в InsertIntakeLogIfNew).
	if row.Status == storage.IntakeStatusProcessed && row.TTLExpiresAt > 0 && row.TTLExpiresAt <= now {
		return "", "", false, nil
	}
	// Неоднозначная прежняя запись могла достаться соседнему значению,
	// округлённому в то же число. Своей строку признаём только при том же
	// теле; иначе это другое событие, и ему положен собственный точный ключ.
	unambiguous := keyExact && scopeExact
	if !unambiguous && !digest.matches(row.PayloadHash) {
		return "", "", false, nil
	}
	return legacyKey, legacyScope, true, nil
}

// payloadDigest — отпечаток payload для сверки «тот же ключ — то же тело».
//
// exact подписывает новые строки и различает точные числа. legacy повторяет
// прежний разбор через float64: им подписаны строки, принятые до перехода.
// Число, которое float64 передаёт без потерь, в обоих записано одинаково —
// прежним способом, поэтому для такого payload оба отпечатка совпадают с тем,
// что хранилось раньше. Расходятся они только на числах, которые float64
// искажал.
type payloadDigest struct {
	exact  string
	legacy string
}

// matches — строка подписана этим телом: точным отпечатком или прежним.
// Прежний различает тела не хуже, чем раньше, и совпадает с точным везде,
// кроме тел с числами, которых float64 не передаёт.
func (d payloadDigest) matches(stored string) bool {
	return stored == d.exact || stored == d.legacy
}

func digestPayload(payload map[string]any) (payloadDigest, error) {
	exact, lossy := canonicalNumbers(payload, false)
	exactHash, err := hashJSON(exact)
	if err != nil {
		return payloadDigest{}, err
	}
	if !lossy {
		return payloadDigest{exact: exactHash, legacy: exactHash}, nil
	}
	legacy, _ := canonicalNumbers(payload, true)
	legacyHash, err := hashJSON(legacy)
	if err != nil {
		return payloadDigest{}, err
	}
	return payloadDigest{exact: exactHash, legacy: legacyHash}, nil
}

// hashJSON канонизирует значение (encoding/json сортирует ключи map
// детерминированно) и берёт sha256.
func hashJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("intake: канонизация payload: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// canonicalNumbers копирует значение, записывая каждое число так, как его
// записал бы прежний разбор через float64, если тот передаёт число без потерь.
// Число, которое float64 искажает, остаётся литералом (lossy=true), а в режиме
// legacy получает прежнюю, искажённую запись.
func canonicalNumbers(v any, legacy bool) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		if x == nil {
			return x, false // json.Marshal: null, как и раньше
		}
		out := make(map[string]any, len(x))
		lossy := false
		for k, item := range x {
			c, l := canonicalNumbers(item, legacy)
			out[k], lossy = c, lossy || l
		}
		return out, lossy
	case []any:
		if x == nil {
			return x, false
		}
		out := make([]any, len(x))
		lossy := false
		for i, item := range x {
			c, l := canonicalNumbers(item, legacy)
			out[i], lossy = c, lossy || l
		}
		return out, lossy
	case json.Number:
		form, exact := floatForm(x)
		if exact || legacy {
			return form, !exact
		}
		return x, true
	}
	return v, false
}

// floatForm — запись числа после прежнего разбора (ParseFloat и json.Marshal
// обратно). exact — она равна литералу по значению: float64 передал число без
// потерь.
func floatForm(n json.Number) (json.Number, bool) {
	f, err := strconv.ParseFloat(n.String(), 64)
	if err != nil {
		return n, false // вне float64: прежний разбор такой конверт отвергал
	}
	b, err := json.Marshal(f)
	if err != nil {
		return n, false
	}
	form := json.Number(b)
	return form, form == n || sameDecimal(n.String(), form.String())
}

// sameDecimal сравнивает два литерала по значению. Литерал длиннее 1024 знаков
// или с порядком за ±1024 считается отличным без сравнения: выравнивание
// порядков раздуло бы число на враждебном вводе. Цена — такой литерал
// (скажем, единица с тысячей нулей после точки) остаётся в точном отпечатке
// как прислан, а строки до перехода по-прежнему узнаются прежним отпечатком.
func sameDecimal(literal, form string) bool {
	if len(literal) > 1024 {
		return false
	}
	a, err := decimal.NewFromString(literal)
	if err != nil || a.Exponent() < -1024 || a.Exponent() > 1024 {
		return false
	}
	b, err := decimal.NewFromString(form)
	return err == nil && a.Equal(b)
}
