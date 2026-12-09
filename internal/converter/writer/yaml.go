package writer

import (
	"fmt"
	"github.com/ivantit66/onebase/internal/fsmode"
	oblog "github.com/ivantit66/onebase/internal/logging"
	"os"
	"path/filepath"
	"strings"

	"github.com/ivantit66/onebase/internal/converter/parser1c"
	"gopkg.in/yaml.v3"
)

type yamlField struct {
	Name string `yaml:"name"`
	Type string `yaml:"type"`
}

type yamlTablePart struct {
	Name   string      `yaml:"name"`
	Fields []yamlField `yaml:"fields"`
}

type yamlCatalog struct {
	Name         string `yaml:"name"`
	Title        string `yaml:"title,omitempty"`
	Hierarchical bool   `yaml:"hierarchical,omitempty"`
	// Owner — подчинённый справочник (1С «Владелец»): подбор такого справочника
	// сам отбирается по владельцу.
	Owner      string          `yaml:"owner,omitempty"`
	Numerator  *yamlNumerator  `yaml:"numerator,omitempty"`
	Fields     []yamlField     `yaml:"fields"`
	TableParts []yamlTablePart `yaml:"tableparts,omitempty"`
}

type yamlNumerator struct {
	Length int    `yaml:"length,omitempty"`
	Period string `yaml:"period,omitempty"`
	// Unique — контроль уникальности (план 117E). В 1С это CheckUnique у кода
	// справочника; терять его нельзя: он часть смысла кода, а не украшение.
	Unique bool `yaml:"unique,omitempty"`
}
type yamlDocument struct {
	Name       string          `yaml:"name"`
	Title      string          `yaml:"title,omitempty"`
	Posting    bool            `yaml:"posting,omitempty"`
	Numerator  *yamlNumerator  `yaml:"numerator,omitempty"`
	Fields     []yamlField     `yaml:"fields"`
	TableParts []yamlTablePart `yaml:"tableparts,omitempty"`
}

type yamlRegister struct {
	Kind       string      `yaml:"kind,omitempty"`
	Name       string      `yaml:"name"`
	Dimensions []yamlField `yaml:"dimensions"`
	Resources  []yamlField `yaml:"resources"`
	Attributes []yamlField `yaml:"attributes,omitempty"`
}

// WriteCatalogs записывает справочники в out/catalogs/*.yaml.
func WriteCatalogs(cats []*parser1c.CatalogMeta, outDir string, notes *ConversionReport) error {
	dir := filepath.Join(outDir, "catalogs")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	for _, cat := range cats {
		obj := yamlCatalog{
			Name:         cat.Name,
			Title:        synonymTitle(cat.Name, cat.Synonym),
			Hierarchical: cat.Hierarchical,
			Owner:        cat.Owner,
			Numerator:    catalogNumeratorFrom(cat.Code),
			Fields:       withStandardCatalogFields(convertFields(cat.Attributes, notes), cat.Code.Auto),
		}
		// Числовой код переносится строковым — как и числовой номер документа.
		// Об этом сказать надо: сортировка «10» < «9» удивляет тех, кто в 1С
		// пользовался числовым кодом.
		if cat.Code.Auto && strings.EqualFold(cat.Code.Type, "Number") {
			notes.TypeWarnings = append(notes.TypeWarnings,
				"справочник "+cat.Name+": числовой код перенесён строковым — платформа нумерует строками")
		}
		// Контроль уникальности НЕавтоматического кода платформа не выражает:
		// numerator.unique действует на автонумерацию, а тут её нет.
		if cat.Code.CheckUnique && !cat.Code.Auto {
			notes.TypeWarnings = append(notes.TypeWarnings,
				"справочник "+cat.Name+": контроль уникальности кода без автонумерации не перенесён — "+
					"задайте indexes: [{fields: [Код], unique: true}] вручную")
		}
		for _, ts := range cat.TabularSections {
			obj.TableParts = append(obj.TableParts, yamlTablePart{
				Name:   ts.Name,
				Fields: convertFields(ts.Attributes, notes),
			})
		}
		if err := writeYAML(filepath.Join(dir, fileName(cat.Name)+".yaml"), obj); err != nil {
			return err
		}
		notes.Catalogs++
	}
	return nil
}

// WriteDocuments записывает документы в out/documents/*.yaml.
// withStandardDocumentFields добавляет «Дату» и, без автонумерации, «Номер» — стандартные реквизиты
// документа в 1С, которых у импортированного объекта не было вовсе. Из-за этого
// документ приезжал без номера и даты, и жалоба «в документах нет НОМЕРА»
// (issue #658) относилась к конвертеру, а не к движку: автонумерацию платформа
// умеет (план 117, Д6).
//
// При автонумерации «Номер» синтезируется загрузчиком из numerator и не
// материализуется повторно. Порядок оставшихся полей: стандартные, затем пользовательские.
func withStandardDocumentFields(fields []yamlField, autoNumber bool) []yamlField {
	if autoNumber {
		filtered := fields[:0]
		for _, f := range fields {
			if !strings.EqualFold(f.Name, "Номер") {
				filtered = append(filtered, f)
			}
		}
		fields = filtered
	}
	has := func(name string) bool {
		for _, f := range fields {
			if strings.EqualFold(f.Name, name) {
				return true
			}
		}
		return false
	}
	var std []yamlField
	if !autoNumber && !has("Номер") {
		std = append(std, yamlField{Name: "Номер", Type: "string"})
	}
	if !has("Дата") {
		std = append(std, yamlField{Name: "Дата", Type: "date"})
	}
	return append(std, fields...)
}

// catalogNumeratorFrom переносит автонумерацию КОДА справочника (#872).
//
// До плана 117B блок numerator: у справочника разбирался и молча ничего не
// делал, поэтому конвертер его не писал и предупреждал, что автонумерация не
// перенесена. Начиная с 117B/117C код выдаётся той же единой точкой, что номер
// документа, а 117E добавил контроль уникальности — предупреждение стало
// ложным, а обход (проставлять код руками из модуля) лишним.
//
// Периодичности у кода справочника в 1С нет: код живёт с элементом всю жизнь,
// поэтому period не пишется — умолчание платформы для справочника как раз
// «без сброса» (Numerator.PeriodOrDefault).
func catalogNumeratorFrom(n parser1c.Numbering) *yamlNumerator {
	if !n.Auto {
		return nil
	}
	return &yamlNumerator{Length: n.Length, Unique: n.CheckUnique}
}

// numeratorFrom переносит автонумерацию документа. Период 1С «Year»/«Month»/
// «Day» соответствует period платформы; «Nonperiodical» — сквозная нумерация.
func numeratorFrom(n parser1c.Numbering) *yamlNumerator {
	if !n.Auto {
		return nil
	}
	out := &yamlNumerator{Length: n.Length}
	switch strings.ToLower(n.Periodicity) {
	case "year":
		out.Period = "year"
	case "month":
		out.Period = "month"
	case "day":
		out.Period = "day"
	case "nonperiodical", "":
		out.Period = "none"
	}
	return out
}

func WriteDocuments(docs []*parser1c.DocumentMeta, outDir string, notes *ConversionReport) error {
	dir := filepath.Join(outDir, "documents")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	for _, doc := range docs {
		obj := yamlDocument{
			Name:      doc.Name,
			Title:     synonymTitle(doc.Name, doc.Synonym),
			Posting:   doc.Posting,
			Numerator: numeratorFrom(doc.Number),
			Fields:    withStandardDocumentFields(convertFields(doc.Attributes, notes), doc.Number.Auto),
		}
		if doc.Number.Auto && strings.EqualFold(doc.Number.Type, "Number") {
			notes.TypeWarnings = append(notes.TypeWarnings,
				"документ "+doc.Name+": числовой номер перенесён строковым — платформа нумерует строками")
		}
		for _, ts := range doc.TabularSections {
			obj.TableParts = append(obj.TableParts, yamlTablePart{
				Name:   ts.Name,
				Fields: convertFields(ts.Attributes, notes),
			})
		}
		if err := writeYAML(filepath.Join(dir, fileName(doc.Name)+".yaml"), obj); err != nil {
			return err
		}
		notes.Documents++
	}
	return nil
}

// WriteRegisters записывает регистры накопления в out/registers/*.yaml.
func WriteRegisters(regs []*parser1c.RegisterMeta, outDir string, notes *ConversionReport) error {
	dir := filepath.Join(outDir, "registers")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	for _, reg := range regs {
		obj := yamlRegister{
			Name:       reg.Name,
			Dimensions: convertFields(reg.Dimensions, notes),
			Resources:  convertFields(reg.Resources, notes),
			Attributes: convertFields(reg.Attributes, notes),
		}
		switch strings.ToLower(reg.RegisterType) {
		case "", "balance":
		case "turnovers":
			obj.Kind = "turnover"
		default:
			notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("Регистр накопления %s: RegisterType=%q не распознан. Проверьте kind в YAML перед миграцией.", reg.Name, reg.RegisterType))
		}
		if err := writeYAML(filepath.Join(dir, fileName(reg.Name)+".yaml"), obj); err != nil {
			return err
		}
		notes.Registers++
	}
	return nil
}

type yamlEnum struct {
	Name   string   `yaml:"name"`
	Values []string `yaml:"values"`
}

type yamlConstant struct {
	Name  string `yaml:"name"`
	Type  string `yaml:"type"`
	Label string `yaml:"label,omitempty"`
}

type yamlConstants struct {
	Constants []yamlConstant `yaml:"constants"`
}

// yamlInfoReg повторяет ключи, которые знает загрузчик регистра сведений
// (metadata.LoadInfoRegisterFile). Раздела attributes у него нет: ключ,
// записанный сверх этого набора, при загрузке молча пропадал вместе с полями.
type yamlInfoReg struct {
	Name       string      `yaml:"name"`
	Periodic   bool        `yaml:"periodic,omitempty"`
	Recorder   bool        `yaml:"recorder,omitempty"`
	Dimensions []yamlField `yaml:"dimensions"`
	Resources  []yamlField `yaml:"resources"`
}

type yamlAccountReg struct {
	Name      string      `yaml:"name"`
	Resources []yamlField `yaml:"resources"`
}

type yamlAccountEntry struct {
	Code string `yaml:"code"`
	Name string `yaml:"name"`
	Kind string `yaml:"kind"`
}

type yamlChartOfAccounts struct {
	Name     string             `yaml:"name"`
	Accounts []yamlAccountEntry `yaml:"accounts"`
}

type yamlScheduledJob struct {
	Name      string `yaml:"name"`
	Schedule  string `yaml:"schedule"`
	Processor string `yaml:"processor"`
	Enabled   bool   `yaml:"enabled"`
}

// WriteEnums записывает перечисления в out/enums/*.yaml.
func WriteEnums(enums []*parser1c.EnumMeta, outDir string, notes *ConversionReport) error {
	dir := filepath.Join(outDir, "enums")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	for _, e := range enums {
		obj := yamlEnum{Name: e.Name, Values: e.Values}
		if len(obj.Values) == 0 {
			obj.Values = []string{"TODO"}
		}
		if err := writeYAML(filepath.Join(dir, fileName(e.Name)+".yaml"), obj); err != nil {
			return err
		}
		notes.Enums++
	}
	return nil
}

// WriteConstants записывает все константы в out/constants/constants.yaml.
func WriteConstants(consts []*parser1c.ConstantMeta, outDir string, notes *ConversionReport) error {
	if len(consts) == 0 {
		return nil
	}
	dir := filepath.Join(outDir, "constants")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	var items []yamlConstant
	for _, c := range consts {
		t, note := parser1c.MapType(c.Type)
		if note != "" {
			notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("constant %s: %s", c.Name, note))
		}
		items = append(items, yamlConstant{Name: c.Name, Type: t, Label: c.Synonym})
		notes.Constants++
	}
	obj := yamlConstants{Constants: items}
	return writeYAML(filepath.Join(dir, "constants.yaml"), obj)
}

// WriteInfoRegisters записывает регистры сведений в out/inforegs/*.yaml.
func WriteInfoRegisters(regs []*parser1c.InfoRegMeta, outDir string, notes *ConversionReport) error {
	dir := filepath.Join(outDir, "inforegs")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	for _, reg := range regs {
		obj := yamlInfoReg{
			Name:       reg.Name,
			Dimensions: convertFields(reg.Dimensions, notes),
			Resources:  convertFields(reg.Resources, notes),
		}
		// Реквизит регистра сведений 1С, как и ресурс, — неключевое значение
		// записи: хранится по ключу измерений (и периода) и читается срезом.
		// Отдельного раздела реквизитов у регистра сведений платформы нет,
		// поэтому они продолжают список ресурсов, а не теряются.
		if attrs := convertFields(reg.Attributes, notes); len(attrs) > 0 {
			obj.Resources = append(obj.Resources, attrs...)
			names := make([]string, len(attrs))
			for i, a := range attrs {
				names[i] = a.Name
			}
			notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("Регистр сведений %s: реквизиты %s перенесены в resources. Отдельного раздела реквизитов у регистра сведений нет; значения хранятся по ключу измерений так же, как ресурсы.", reg.Name, strings.Join(names, ", ")))
		}
		switch strings.ToLower(reg.Periodicity) {
		case "", "nonperiodical":
		case "second", "day", "month", "quarter", "year", "recorderposition":
			obj.Periodic = true
			notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("Регистр сведений %s: InformationRegisterPeriodicity=%q перенесено как periodic: true. Проверьте заполнение периода в обработчиках: точность периода и его привязка к позиции регистратора в YAML не задаются.", reg.Name, reg.Periodicity))
		default:
			notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("Регистр сведений %s: InformationRegisterPeriodicity=%q не распознано. Уточните periodic в YAML перед миграцией.", reg.Name, reg.Periodicity))
		}
		switch strings.ToLower(reg.WriteMode) {
		case "independent":
		case "recordersubordinate":
			obj.Recorder = true
			notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("Регистр сведений %s: WriteMode=%q перенесено как recorder: true. Записи формирует проведение документа (Движения.%s.Добавить()), программная запись регистра отклоняется.", reg.Name, reg.WriteMode, reg.Name))
		case "":
			// Периодичность «по позиции регистратора» 1С допускает только у
			// подчинённого регистра: независимым такой регистр быть не может,
			// даже если выгрузка не назвала режим записи явно.
			if strings.EqualFold(reg.Periodicity, "RecorderPosition") {
				obj.Recorder = true
				notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("Регистр сведений %s: режим записи не указан, но периодичность RecorderPosition бывает только у регистра, подчинённого регистратору, — перенесено как recorder: true.", reg.Name))
			}
		default:
			notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("Регистр сведений %s: WriteMode=%q не распознан. Уточните recorder в YAML перед миграцией.", reg.Name, reg.WriteMode))
		}
		if err := writeYAML(filepath.Join(dir, fileName(reg.Name)+".yaml"), obj); err != nil {
			return err
		}
		notes.InfoRegisters++
	}
	return nil
}

// WriteAccountRegisters записывает регистры бухгалтерии в out/accountregs/*.yaml.
func WriteAccountRegisters(regs []*parser1c.AccountRegMeta, outDir string, notes *ConversionReport) error {
	dir := filepath.Join(outDir, "accountregs")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	for _, reg := range regs {
		obj := yamlAccountReg{
			Name:      reg.Name,
			Resources: convertFields(reg.Resources, notes),
		}
		if len(obj.Resources) == 0 {
			obj.Resources = []yamlField{{Name: "Сумма", Type: "number"}}
		}
		if err := writeYAML(filepath.Join(dir, fileName(reg.Name)+".yaml"), obj); err != nil {
			return err
		}
		notes.AccountRegisters++
	}
	return nil
}

// WriteChartsOfAccounts записывает планы счетов в out/accounts/*.yaml.
func WriteChartsOfAccounts(charts []*parser1c.ChartOfAccountsMeta, outDir string, notes *ConversionReport) error {
	dir := filepath.Join(outDir, "accounts")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	for _, chart := range charts {
		obj := yamlChartOfAccounts{
			Name: chart.Name,
			Accounts: []yamlAccountEntry{
				{Code: "TODO", Name: "Добавьте счета вручную", Kind: "active_passive"},
			},
		}
		if err := writeYAML(filepath.Join(dir, fileName(chart.Name)+".yaml"), obj); err != nil {
			return err
		}
		notes.ChartsOfAccounts++
	}
	return nil
}

// WriteScheduledJobs записывает регламентные задания в out/scheduled/*.yaml.
func WriteScheduledJobs(jobs []*parser1c.ScheduledJobMeta, outDir string, notes *ConversionReport) error {
	dir := filepath.Join(outDir, "scheduled")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	for _, job := range jobs {
		processor := job.Handler
		if processor == "" {
			processor = job.Name
		}
		schedule := job.Schedule
		if schedule == "" {
			schedule = "0 * * * *"
		}
		obj := yamlScheduledJob{
			Name:      job.Name,
			Schedule:  schedule,
			Processor: processor,
			Enabled:   false,
		}
		if err := writeYAML(filepath.Join(dir, fileName(job.Name)+".yaml"), obj); err != nil {
			return err
		}
		notes.ScheduledJobs++
	}
	return nil
}

// synonymTitle возвращает синоним 1С как title объекта. Пустой синоним и
// синоним, совпадающий с именем, отбрасываются — title не нужен.
func synonymTitle(name, synonym string) string {
	synonym = strings.TrimSpace(synonym)
	if synonym == "" || synonym == name {
		return ""
	}
	return synonym
}

// withStandardCatalogFields добавляет «Наименование» и, без автонумерации,
// «Код» в начало списка полей. В выгрузке 1С они хранятся вне
// секции <Attributes>, поэтому при конвертации терялись (issue #26 п.2).
// Если пользовательский реквизит уже носит такое имя — не дублируем.
func withStandardCatalogFields(fields []yamlField, autoCode bool) []yamlField {
	if autoCode {
		filtered := fields[:0]
		for _, f := range fields {
			if !strings.EqualFold(f.Name, "Код") {
				filtered = append(filtered, f)
			}
		}
		fields = filtered
	}
	has := func(name string) bool {
		for _, f := range fields {
			if strings.EqualFold(f.Name, name) {
				return true
			}
		}
		return false
	}
	var std []yamlField
	if !autoCode && !has("Код") {
		std = append(std, yamlField{Name: "Код", Type: "string"})
	}
	if !has("Наименование") {
		std = append(std, yamlField{Name: "Наименование", Type: "string"})
	}
	return append(std, fields...)
}

func convertFields(attrs []parser1c.Attribute, notes *ConversionReport) []yamlField {
	var fields []yamlField
	for _, a := range attrs {
		t, note := parser1c.MapType(a.Type)
		f := yamlField{Name: a.Name, Type: t}
		fields = append(fields, f)
		if note != "" {
			notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("%s.%s: %s", "field", a.Name, note))
		}
	}
	return fields
}

func writeYAML(path string, v any) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer oblog.CloseQuiet("converter", "файл", f)
	enc := yaml.NewEncoder(f)
	enc.SetIndent(2)
	return enc.Encode(v)
}

// fileName преобразует имя объекта 1С в имя файла (lowercase, без пробелов).
func fileName(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, " ", "_"))
}

// WriteProcessors записывает обработки в out/processors/*.yaml.
func WriteProcessors(procs []*parser1c.ProcessorMeta, outDir string, notes *ConversionReport) error {
	dir := filepath.Join(outDir, "processors")
	if err := os.MkdirAll(dir, fsmode.Dir); err != nil {
		return err
	}
	srcDir := filepath.Join(outDir, "src")
	if err := os.MkdirAll(srcDir, fsmode.Dir); err != nil {
		return err
	}
	for _, proc := range procs {
		var fields []yamlField
		for _, a := range proc.Attributes {
			t, note := parser1c.MapType(a.Type)
			fields = append(fields, yamlField{Name: a.Name, Type: t})
			if note != "" {
				notes.TypeWarnings = append(notes.TypeWarnings, fmt.Sprintf("processor %s.%s: %s", proc.Name, a.Name, note))
			}
		}
		obj := map[string]any{
			"name":   proc.Name,
			"title":  synonymTitle(proc.Name, proc.Synonym),
			"params": fields,
		}
		if err := writeYAML(filepath.Join(dir, fileName(proc.Name)+".yaml"), obj); err != nil {
			return err
		}
		source := sanitizeBSL(proc.Source)
		if source == "" {
			source = fmt.Sprintf("// %s\n// Обработка\n\nПроцедура Главная()\nКонецПроцедуры\n", proc.Name)
		}
		srcPath := filepath.Join(srcDir, fileName(proc.Name)+".proc.os")
		if err := os.WriteFile(srcPath, []byte(source), fsmode.File); err != nil {
			return err
		}
		notes.Processors++
	}
	return nil
}
