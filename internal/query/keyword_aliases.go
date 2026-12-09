package query

import (
	"sort"
	"strconv"

	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
)

// Псевдонимы, совпадающие с ключевыми словами языка запросов.
//
// Однобуквенный псевдоним по первой букве объекта («Выпуск КАК В») совпадает с
// ключевым словом: «В» — это IN, «И» — AND, «ПО» — ON. Каждый проход
// компилятора узнаёт ключевое слово по написанию (sqlKW), поэтому
// «В.Наименование» уходило в СУБД как «IN.наименование» и запрос падал
// синтаксической ошибкой SQL.
//
// Псевдоним источника однозначен по месту: он объявлен после КАК в разделе ИЗ
// (в том числе у соединения и вложенного запроса) и упоминается только перед
// точкой. Такие вхождения до всех проходов получают служебное имя, которое не
// совпадает ни с ключевым словом, ни с другим именем запроса, — дальше запрос
// компилируется так же, как с обычным псевдонимом. Видно это имя только в
// тексте SQL: источник не даёт имени ни одной колонке результата.
//
// Псевдоним колонки результата упоминается и без точки: «УПОРЯДОЧИТЬ ПО Конец»,
// где КОНЕЦ закрывает и ВЫБОР, «ИМЕЯ И > 0», где И соединяет условия. Там имя
// от оператора по месту не отличить, а служебное имя ему не дать: это имя
// колонки, его читают Выборка.<Имя>, отчёты и полевые маски. Поэтому русское
// ключевое слово псевдонимом колонки отклоняется при разборе с объяснением,
// как и русское ключевое слово перед точкой, не объявленное псевдонимом
// источника. Английское ключевое слово уходит в SQL тем же словом: где СУБД
// принимает его именем («… КАК Desc»), запрос работал и раньше и работает.

// renameKeywordSourceAliases переименовывает псевдонимы источников, совпавшие с
// ключевыми словами, и отклоняет те вхождения ключевых слов в роли имени,
// которые от оператора не отличить. Исходный срез не меняется.
func renameKeywordSourceAliases(tokens []tok) ([]tok, error) {
	words, declarations, err := keywordSourceAliases(tokens)
	if err != nil {
		return nil, err
	}
	if len(words) > 0 {
		names := keywordAliasNames(tokens, words)
		renamed := append([]tok(nil), tokens...)
		for i, t := range renamed {
			if t.kind != tIdent {
				continue
			}
			name, ok := names[upperFast(t.val)]
			if ok && (declarations[i] || qualifierTokenAt(renamed, i)) {
				renamed[i].val = name
			}
		}
		tokens = renamed
	}
	for i, t := range tokens {
		if t.kind != tIdent || !qualifierTokenAt(tokens, i) {
			continue
		}
		if translatedKeyword(t.val) {
			// Ключ — одним литералом: i18ncheck собирает ключи из исходника.
			return nil, i18nerr.Errorf(
				"«%s» перед точкой — ключевое слово языка запросов, а псевдонимом источника («… КАК %s») оно в запросе не объявлено",
				t.val, t.val)
		}
	}
	return tokens, nil
}

// keywordSourceAliases находит объявления «КАК <ключевое слово>» и возвращает
// ключевые слова, объявленные псевдонимами источников (в верхнем регистре), и
// позиции этих объявлений. Раздел запроса отслеживается по каждому уровню
// скобок: подзапрос открывает свой ВЫБРАТЬ, а КАК внутри вызова функции
// (ВЫРАЗИТЬ(… КАК Число)) не относится ни к источнику, ни к колонке.
func keywordSourceAliases(tokens []tok) (map[string]bool, map[int]bool, error) {
	sections := []querySection{sectionOther}
	words := map[string]bool{}
	declarations := map[int]bool{}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch t.kind {
		case tLParen:
			sections = append(sections, sectionOther)
			continue
		case tRParen:
			if len(sections) > 1 {
				sections = sections[:len(sections)-1]
			}
			continue
		case tIdent:
		default:
			continue
		}
		// Имя после точки — поле, перед точкой — источник: ни то ни другое
		// раздел запроса не открывает.
		if (i > 0 && tokens[i-1].kind == tDot) || (i+1 < len(tokens) && tokens[i+1].kind == tDot) {
			continue
		}
		kw, keyword := sqlKW(t.val)
		if !keyword {
			continue
		}
		section := &sections[len(sections)-1]
		if kw == "AS" {
			if i+1 >= len(tokens) || tokens[i+1].kind != tIdent {
				continue
			}
			alias := tokens[i+1].val
			if _, aliasKeyword := sqlKW(alias); aliasKeyword {
				switch *section {
				case sectionFrom:
					words[upperFast(alias)] = true
					declarations[i+1] = true
				case sectionSelect:
					if translatedKeyword(alias) {
						// Ключ — одним литералом: i18ncheck собирает ключи из исходника.
						return nil, nil, i18nerr.Errorf(
							"«%s» — ключевое слово языка запросов, псевдонимом колонки результата («… КАК %s») оно быть не может: выберите другое имя",
							alias, alias)
					}
				}
			}
			i++ // псевдоним — имя, а не граница раздела
			continue
		}
		switch kw {
		case "SELECT":
			*section = sectionSelect
		case "FROM":
			*section = sectionFrom
		case "WHERE":
			*section = sectionWhere
		case "GROUP":
			*section = sectionGroupBy
		case "HAVING":
			*section = sectionHaving
		case "ORDER":
			*section = sectionOrderBy
		case "UNION":
			*section = sectionOther
		}
	}
	return words, declarations, nil
}

// keywordAliasNames подбирает служебные имена: слово в нижнем регистре с
// подчёркиванием («в_»), а при совпадении с другим именем запроса — с номером.
// Порядок обхода фиксирован, чтобы SQL одного запроса не зависел от обхода карты.
func keywordAliasNames(tokens []tok, words map[string]bool) map[string]string {
	used := make(map[string]bool, len(tokens))
	for _, t := range tokens {
		if t.kind == tIdent {
			used[lowerFast(t.val)] = true
		}
	}
	sorted := make([]string, 0, len(words))
	for word := range words {
		sorted = append(sorted, word)
	}
	sort.Strings(sorted)
	names := make(map[string]string, len(sorted))
	for _, word := range sorted {
		base := lowerFast(word) + "_"
		name := base
		for n := 2; used[name]; n++ {
			name = base + strconv.Itoa(n)
		}
		used[name] = true
		names[word] = name
	}
	return names
}

// translatedKeyword — ключевое слово, которое уходит в SQL другим словом:
// русское (В → IN, Конец → END). Английское уходит тем же словом.
func translatedKeyword(word string) bool {
	kw, keyword := sqlKW(word)
	return keyword && kw != upperFast(word)
}

// qualifierTokenAt сообщает, что токен i стоит перед точкой как имя источника:
// за ним точка и поле (или «*»), а перед ним точки нет — иначе это середина
// пути через ссылку.
func qualifierTokenAt(tokens []tok, i int) bool {
	if i+2 >= len(tokens) || tokens[i+1].kind != tDot {
		return false
	}
	if next := tokens[i+2].kind; next != tIdent && next != tStar {
		return false
	}
	return i == 0 || tokens[i-1].kind != tDot
}
