package configcheck

import (
	"path/filepath"
	"strings"
	"testing"
)

// `onebase check` на отчёте с двумя показателями по одному полю: адрес имени
// поля в sort, conditional и chart предупреждает о неоднозначности, адрес по
// заголовку (title) принимается без ошибок и без предупреждений.
func TestRunFullWarnsAboutAmbiguousMeasureAndAcceptsTitle(t *testing.T) {
	dir := t.TempDir()
	mkFile(t, filepath.Join(dir, "registers", "склад.yaml"), `name: Склад
dimensions:
  - name: Товар
    type: string
resources:
  - name: Количество
    type: number
`)
	mkFile(t, filepath.Join(dir, "reports", "двапоказателя.yaml"), `name: ДваПоказателя
query: |
  ВЫБРАТЬ Товар, Количество
  ИЗ РегистрНакопления.Склад
composition:
  groupings: [Товар]
  measures:
    - field: Количество
      agg: sum
      title: СуммаКол
    - field: Количество
      agg: avg
      title: СреднееКол
  sort:
    - field: Количество
      dir: desc
  conditional:
    - when: "Количество > 30"
      field: Количество
      style:
        background: "#ffff00"
  chart:
    type: bar
    category: Товар
    series: [Количество]
variants:
  - name: ПоСреднему
    composition:
      groupings: [Товар]
      measures:
        - field: Количество
          agg: sum
          title: СуммаКол
        - field: Количество
          agg: avg
          title: СреднееКол
      sort:
        - field: СреднееКол
          dir: desc
      conditional:
        - when: "СреднееКол > 22"
          field: СреднееКол
      chart:
        type: bar
        category: Товар
        series: [СуммаКол, СреднееКол]
`)

	res := RunFull(dir)
	if !res.OK {
		t.Errorf("адрес показателя по заголовку должен приниматься: %+v", res.Issues)
	}
	var ambiguous []Issue
	for _, w := range res.Warnings {
		if w.Code == "report.ambiguous-measure" {
			ambiguous = append(ambiguous, w)
		}
	}
	for _, where := range []string{"сортировка", "условное оформление", "условие оформления «Количество > 30»", "ряд графика"} {
		found := false
		for _, w := range ambiguous {
			if strings.HasPrefix(w.Message, where+": имя «Количество»") {
				found = true
				if !strings.Contains(w.Message, "используется «СуммаКол»") || w.SuggestedFix == "" {
					t.Errorf("предупреждение должно назвать выбранный показатель и способ исправления: %+v", w)
				}
			}
		}
		if !found {
			t.Errorf("нет предупреждения о неоднозначном «Количество» (%s); предупреждения: %+v", where, ambiguous)
		}
	}
	for _, w := range ambiguous {
		if strings.Contains(w.Message, "ПоСреднему") {
			t.Errorf("вариант с адресами по заголовкам не неоднозначен: %+v", w)
		}
	}
	if len(ambiguous) != 4 {
		t.Errorf("ждали 4 предупреждения о неоднозначности, получили %d: %+v", len(ambiguous), ambiguous)
	}
}
