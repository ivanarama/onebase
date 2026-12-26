package richtext

import (
	"bytes"
	stdhtml "html"
	"regexp"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
)

// markdownRenderer — Markdown строкового поля формы (элемент с markdown: true)
// в HTML для просмотра. Сырой HTML в исходнике не исполняется: goldmark без
// WithUnsafe заменяет его комментарием, а результат дополнительно проходит
// через markdownPolicy. Перевод строки внутри абзаца — <br> (WithHardWraps):
// так пишут заметки люди и агенты, а склейка строк в один абзац, как в
// строгом CommonMark, превращала «**Что сделано:** …» и «**Проверка:** …»
// в одну строку.
var markdownRenderer = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.Linkify),
	goldmark.WithRendererOptions(html.WithHardWraps()),
)

// markdownImageSrc — картинка в просмотре Markdown: только путь этого же
// сервера (/hs/…, /ui/_image/…) или base64 data-URI. Внешний адрес не
// загружается, чтобы открытие карточки не сообщало стороннему серверу, кто и
// когда её смотрит.
var markdownImageSrc = regexp.MustCompile(`^(?:/[^/\\]|data:image/(?:png|jpeg|gif|webp);base64,)`)

var markdownPolicy = buildMarkdownPolicy()

func buildMarkdownPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements(
		"p", "br", "hr",
		"b", "strong", "i", "em", "del", "s",
		"code", "pre", "blockquote",
		"ul", "ol", "li",
		"h1", "h2", "h3", "h4", "h5", "h6",
		"table", "thead", "tbody", "tr", "th", "td",
	)
	p.AllowAttrs("start").Matching(regexp.MustCompile(`^[0-9]{1,9}$`)).OnElements("ol")
	p.AllowAttrs("align").Matching(regexp.MustCompile(`^(?:left|center|right)$`)).OnElements("th", "td")

	p.AllowAttrs("href").OnElements("a")
	p.AllowURLSchemes("http", "https", "mailto")
	p.AllowRelativeURLs(true)
	p.RequireParseableURLs(true)
	p.RequireNoFollowOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)

	p.AllowAttrs("src").Matching(markdownImageSrc).OnElements("img")
	p.AllowAttrs("alt", "title").OnElements("img")
	p.AllowDataURIImages()
	return p
}

// RenderMarkdown возвращает безопасный HTML для показа Markdown-текста.
// Пустой вход — пустая строка. Ошибка разбора (на практике не возникает)
// даёт экранированный исходник в <pre>, а не пустой блок.
func RenderMarkdown(src string) string {
	if src == "" {
		return ""
	}
	var buf bytes.Buffer
	if err := markdownRenderer.Convert([]byte(src), &buf); err != nil {
		return "<pre>" + stdhtml.EscapeString(src) + "</pre>"
	}
	return markdownPolicy.Sanitize(buf.String())
}
