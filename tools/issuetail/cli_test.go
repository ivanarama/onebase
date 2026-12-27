package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestCLINegatedClosureIsOnlyAMention(t *testing.T) {
	dir := t.TempDir()
	issues := filepath.Join(dir, "issues.json")
	prs := filepath.Join(dir, "prs.json")
	if err := os.WriteFile(issues, []byte(`[{"number":41},{"number":42},{"number":43},{"number":44}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prs, []byte(`[{
		"number": 50, "title": "Изменение не закрывает #41.",
		"body": "Пока НЕ\u00a0исправляет #42. Закрывает #42. Вполне решает #43."
	}, {
		"number": 51, "title": "Документация про частицу не", "body": "Закрывает #44."
	}]`), 0600); err != nil {
		t.Fatal(err)
	}

	for _, all := range []bool{false, true} {
		args := []string{"run", ".", "-issues", issues, "-prs", prs}
		if all {
			args = append(args, "-all")
		}
		//nolint:gosec // Fixed Go command and fixture paths from t.TempDir.
		out, err := exec.Command("go", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("issuetail (-all=%t): %v\n%s", all, err, out)
		}
		declared, mentions, found := strings.Cut(string(out), "\nупоминания без заявки о закрытии")
		if strings.Contains(declared, "#41") || !strings.Contains(declared, "«Закрывает #42»") ||
			!strings.Contains(declared, "«решает #43»") || !strings.Contains(declared, "«Закрывает #44»") {
			t.Errorf("неверные заявления о закрытии (-all=%t):\n%s", all, out)
		}
		if found != all || (all && (!strings.HasPrefix(mentions, " — 1 ") || !strings.Contains(mentions, "#41"))) {
			t.Errorf("неверные упоминания (-all=%t):\n%s", all, out)
		}
	}
}

// Markdown-выделение вокруг фразы о закрытии не меняет её смысла: «_Закрывает
// #N_» — заявление, а «**не** закрывает #N» — только упоминание. Каждая строка
// таблицы — отдельный влитой PR со своей заявкой; весь набор проходит через
// один запуск инструмента, а корзины разбираются по его выводу.
func TestCLIEmphasisAroundClosure(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		phrase string // пусто — ожидается только упоминание
	}{
		{"курсив подчёркиванием вокруг фразы", "_Закрывает #201_", "Закрывает #201"},
		{"жирный подчёркиваниями вокруг фразы", "__Исправляет #202__", "Исправляет #202"},
		{"курсив звёздочкой вокруг фразы", "*Закрывает #203*", "Закрывает #203"},
		{"жирный звёздочками вокруг фразы", "**Решает #204**", "Решает #204"},
		{"жирное «не»", "Этот PR **не** закрывает #205, только упоминает.", ""},
		{"курсивное «не» подчёркиванием", "Этот PR _не_ закрывает #206.", ""},
		{"курсивное «не» звёздочкой", "Этот PR *не* чинит #207.", ""},
		{"отрицание внутри курсива", "_Не закрывает #208_", ""},
		{"обычная фраза", "Закрывает #209.", "Закрывает #209"},
		{"обычное отрицание", "Пока не исправляет #210.", ""},
		{"наречие на «-не»", "Вполне решает #211.", "решает #211"},
		{"глагол внутри другого слова", "Так разрешено #212.", ""},
		{"слитное «не»", "Пока незакрыто #213.", ""},
	}

	type issueJSON struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
	}
	type pullJSON struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
	}
	var issuesData []issueJSON
	var prsData []pullJSON
	for i, tc := range cases {
		issuesData = append(issuesData, issueJSON{Number: 201 + i, Title: tc.name})
		prsData = append(prsData, pullJSON{Number: 301 + i, Title: "Правка", Body: tc.body})
	}
	dir := t.TempDir()
	issues := filepath.Join(dir, "issues.json")
	prs := filepath.Join(dir, "prs.json")
	for path, data := range map[string]any{issues: issuesData, prs: prsData} {
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}

	//nolint:gosec // Fixed Go command and fixture paths from t.TempDir.
	out, err := exec.Command("go", "run", ".", "-issues", issues, "-prs", prs, "-all").CombinedOutput()
	if err != nil {
		t.Fatalf("issuetail: %v\n%s", err, out)
	}
	declared, mentions, found := strings.Cut(string(out), "\nупоминания без заявки о закрытии")
	if !found {
		t.Fatalf("в выводе нет раздела упоминаний:\n%s", out)
	}
	// Строка заявки в обеих корзинах начинается с «  #N».
	issueLine := regexp.MustCompile(`(?m)^  #(\d+)\s`)
	inBucket := func(bucket string) map[string]bool {
		set := map[string]bool{}
		for _, m := range issueLine.FindAllStringSubmatch(bucket, -1) {
			set[m[1]] = true
		}
		return set
	}
	declaredSet, mentionSet := inBucket(declared), inBucket(mentions)

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			num := fmt.Sprint(201 + i)
			switch {
			case tc.phrase != "" && !declaredSet[num]:
				t.Errorf("%q: заявление о закрытии #%s не распознано:\n%s", tc.body, num, out)
			case tc.phrase != "" && !strings.Contains(declared, "«"+tc.phrase+"»"):
				t.Errorf("%q: в отчёте нет фразы «%s»:\n%s", tc.body, tc.phrase, out)
			case tc.phrase == "" && declaredSet[num]:
				t.Errorf("%q: упоминание #%s посчитано заявлением о закрытии:\n%s", tc.body, num, out)
			case tc.phrase == "" && !mentionSet[num]:
				t.Errorf("%q: #%s пропала из упоминаний:\n%s", tc.body, num, out)
			}
		})
	}
}
