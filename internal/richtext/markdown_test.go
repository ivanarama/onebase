package richtext

import (
	"strings"
	"testing"
)

func TestRenderMarkdown_FormatsNotes(t *testing.T) {
	src := "### 02.12.2026 13:28 — Иван (через API)\n\n" +
		"**Что сделано:** добавил колонки\n**Проверка:** загрузка за 08.2026\n\n" +
		"- пункт `Код()`\n- [MR](https://gitlab.example/mr/1)\n\n" +
		"```\nПроцедура А()\nКонецПроцедуры\n```\n\n" +
		"| Поле | Было |\n|---|---|\n| Сумма | 10 |\n\n" +
		"~~старое~~ см. https://youtrack.example/issue/1"
	got := RenderMarkdown(src)
	for _, want := range []string{
		"<h3>02.12.2026 13:28 — Иван (через API)</h3>",
		"<strong>Что сделано:</strong> добавил колонки<br",
		"<code>Код()</code>",
		`<a href="https://gitlab.example/mr/1" rel="nofollow noopener" target="_blank">MR</a>`,
		"<pre><code>Процедура А()\nКонецПроцедуры\n</code></pre>",
		"<table>", "<th>Поле</th>", "<td>Сумма</td>",
		"<del>старое</del>",
		`<a href="https://youtrack.example/issue/1" rel="nofollow noopener" target="_blank">`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("нет %q в\n%s", want, got)
		}
	}
}

func TestRenderMarkdown_StripsUnsafeContent(t *testing.T) {
	src := "<script>alert(1)</script>\n\n" +
		"<img src=x onerror=alert(1)>\n\n" +
		"[клик](javascript:alert(1))\n\n" +
		"![внешняя](https://tracker.example/pixel.png)\n\n" +
		"![своя](/hs/tasks/2288/images/1)\n\n" +
		`<a href="https://e.example" onclick="x()">raw</a>`
	got := RenderMarkdown(src)
	for _, bad := range []string{"<script", "alert(1)</script>", "onerror", "onclick", "javascript:", "tracker.example"} {
		if strings.Contains(got, bad) {
			t.Errorf("опасный фрагмент %q прошёл:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, `<img src="/hs/tasks/2288/images/1" alt="своя"`) {
		t.Errorf("картинка этого сервера пропала:\n%s", got)
	}
}

func TestRenderMarkdown_Empty(t *testing.T) {
	if got := RenderMarkdown(""); got != "" {
		t.Fatalf("пустой ввод дал %q", got)
	}
}
