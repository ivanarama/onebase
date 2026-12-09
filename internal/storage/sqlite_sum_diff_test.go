package storage

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"testing"
)

// Контракт ob_sum_diff(a, b) = Σa − Σb на SQLite: обе стороны копятся точно и
// вычитаются один раз. Им генератор запросов считает сальдо бухрегистра из
// итогов, где обороты Дт и Кт лежат REAL-ом.
func TestSQLiteSumDiff_ExactDifference(t *testing.T) {
	ctx := context.Background()
	db, err := ConnectSQLite(ctx, filepath.Join(t.TempDir(), "sumdiff.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)

	cases := []struct {
		name  string
		query string
		want  any
	}{
		// Строки итогов по месяцам: построчная разность в double давала −2.78e-17.
		{"закрытый копейками счёт — ровно ноль", `SELECT ob_sum_diff(a, b) FROM (SELECT 0.3 AS a, 0.1 AS b UNION ALL SELECT 0, 0.2)`, float64(0)},
		{"текстовые суммы", `SELECT ob_sum_diff(a, b) FROM (SELECT '0.30' AS a, '0.10' AS b UNION ALL SELECT '0', '0.20')`, float64(0)},
		// Одно округление точной разности: не 0.29999999999999993.
		{"открытый остаток без хвоста двоичной дроби", `SELECT ob_sum_diff(a, b) FROM (SELECT 0.7 AS a, 0.4 AS b)`, float64(0.3)},
		{"целые остаются INTEGER", `SELECT ob_sum_diff(a, b) FROM (SELECT 5 AS a, 2 AS b UNION ALL SELECT 1, '1')`, int64(3)},
		{"NULL одной стороны — нулевой вклад", `SELECT ob_sum_diff(a, b) FROM (SELECT NULL AS a, 5 AS b UNION ALL SELECT 2, NULL)`, int64(-3)},
		{"только NULL — NULL", `SELECT ob_sum_diff(a, b) FROM (SELECT NULL AS a, NULL AS b)`, nil},
		{"пустой набор — NULL", `SELECT ob_sum_diff(a, b) FROM (SELECT 1 AS a, 1 AS b) WHERE 0`, nil},
		{"бесконечность", `SELECT ob_sum_diff(a, b) FROM (SELECT 1e400 AS a, 1 AS b)`, math.Inf(1)},
		{"встречные бесконечности — NULL", `SELECT ob_sum_diff(a, b) FROM (SELECT 1e400 AS a, 1e400 AS b)`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got any
			if err := db.QueryRow(ctx, c.query).Scan(&got); err != nil {
				t.Fatalf("%s: %v", c.query, err)
			}
			if got != c.want {
				t.Fatalf("%s\n получили %#v (%T), ждали %#v (%T)", c.query, got, got, c.want, c.want)
			}
		})
	}

	t.Run("переполнение целой разности — ошибка, как у sum()", func(t *testing.T) {
		var got any
		err := db.QueryRow(ctx, `SELECT ob_sum_diff(a, b) FROM (SELECT 9223372036854775807 AS a, -1 AS b)`).Scan(&got)
		if err == nil || !strings.Contains(err.Error(), "integer overflow") {
			t.Fatalf("ждали ошибку integer overflow, получили %#v, %v", got, err)
		}
	})
}
