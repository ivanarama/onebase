package storage

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/metadata"
)

type ftsReindexPart struct {
	name  string
	paths []metadata.EntityFieldPath
}

type ftsReindexFields struct {
	paths   []metadata.EntityFieldPath
	headers []metadata.Field
	titles  []metadata.Field
	parts   []ftsReindexPart
}

type ftsBatchRow struct {
	doc          FTSDoc
	header       map[string]string
	titleIndexed bool
	parts        map[string]*ftsText
}

func reindexFTSLayout(e *metadata.Entity) (ftsReindexFields, error) {
	paths, err := metadata.FullTextFieldPaths(e)
	if err != nil {
		return ftsReindexFields{}, fmt.Errorf("полнотекстовый индекс %s: %w", e.Name, err)
	}
	layout := ftsReindexFields{paths: paths}
	parts := make(map[string]int)
	headers := make(map[string]bool)
	for _, path := range paths {
		if path.TablePart == nil {
			layout.headers = append(layout.headers, path.Field)
			headers[path.Field.Name] = true
			continue
		}
		name := path.TablePart.Name
		index, found := parts[name]
		if !found {
			index = len(layout.parts)
			parts[name] = index
			layout.parts = append(layout.parts, ftsReindexPart{name: name})
		}
		layout.parts[index].paths = append(layout.parts[index].paths, path)
	}
	if len(layout.parts) > 0 {
		layout.titles = metadata.LabelFields(e)
		for _, field := range layout.titles {
			if !headers[field.Name] {
				layout.headers = append(layout.headers, field)
			}
		}
	}
	return layout, nil
}

func (db *DB) readFTSParts(ctx context.Context, entity string, parts []ftsReindexPart, batch []ftsBatchRow) error {
	if len(parts) == 0 {
		return nil
	}
	byID := make(map[uuid.UUID]*ftsBatchRow, len(batch))
	args := make([]any, len(batch))
	placeholders := make([]string, len(batch))
	for i := range batch {
		row := &batch[i]
		byID[row.doc.ID] = row
		args[i] = idArg(db.dialect, row.doc.ID)
		placeholders[i] = db.dialect.Placeholder(i + 1)
	}
	owners := strings.Join(placeholders, ", ")
	for _, part := range parts {
		if err := db.readFTSPart(ctx, entity, part, byID, owners, args); err != nil {
			return fmt.Errorf("полнотекстовый индекс %s.%s: чтение: %w", entity, part.name, err)
		}
	}
	return nil
}

func (db *DB) readFTSPart(ctx context.Context, entity string, part ftsReindexPart, byID map[uuid.UUID]*ftsBatchRow, owners string, args []any) error {
	cols := []string{"parent_id"}
	for _, path := range part.paths {
		cols = append(cols, metadata.ColumnName(path.Field))
	}
	table := metadata.TablePartTableName(entity, part.name)
	query := fmt.Sprintf("SELECT %s FROM %s WHERE parent_id IN (%s) ORDER BY parent_id, строка, id",
		strings.Join(cols, ", "), table, owners)
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	values := make([]any, len(cols))
	pointers := make([]any, len(cols))
	for i := range values {
		pointers[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return err
		}
		id, err := uuid.Parse(fmt.Sprintf("%v", normalizeValue(values[0])))
		if err != nil {
			return fmt.Errorf("parent_id %v: %w", values[0], err)
		}
		row := byID[id]
		if row == nil {
			return fmt.Errorf("parent_id %s отсутствует на странице", id)
		}
		if row.parts == nil {
			row.parts = make(map[string]*ftsText, len(part.paths))
		}
		for i, path := range part.paths {
			text := row.parts[path.Path]
			if text == nil {
				text = &ftsText{}
				row.parts[path.Path] = text
			}
			if text.runes < ftsMaxBody {
				text.add(ftsNormalize(ftsValueText(path.Field, values[i+1])))
			}
		}
	}
	return rows.Err()
}

func (layout ftsReindexFields) prepare(e *metadata.Entity, id uuid.UUID, values map[string]any) ftsBatchRow {
	if len(layout.parts) == 0 {
		return ftsBatchRow{doc: BuildFTSDoc(e, id, values)}
	}
	title, titleField := ftsHeaderTitle(e, id, layout.titles, values)
	row := ftsBatchRow{doc: newFTSDoc(e, id, title, ""), header: make(map[string]string)}
	for _, path := range layout.paths {
		if path.TablePart != nil {
			continue
		}
		if path.Field.Name == titleField {
			row.titleIndexed = true
			continue
		}
		value := ftsNormalize(fieldTextValue(path.Field, values))
		row.header[path.Path] = truncateRunes(value, ftsMaxBody)
	}
	return row
}

func (layout ftsReindexFields) document(row ftsBatchRow) FTSDoc {
	doc := row.doc
	if len(layout.parts) == 0 {
		return doc
	}
	var body ftsText
	for _, path := range layout.paths {
		if path.TablePart == nil {
			body.add(row.header[path.Path])
		} else if partText := row.parts[path.Path]; partText != nil {
			body.add(partText.text.String())
		}
	}
	switch {
	case body.runes == 0 && !row.titleIndexed:
		// Пустые индексируемые поля не создают строку только из подписи.
		doc.Title = ""
	case doc.Title == "":
		doc.Title = ftsNormalize(doc.ID.String())
	}
	doc.Body = body.text.String()
	return doc
}

type ftsText struct {
	text  strings.Builder
	runes int
}

func (b *ftsText) add(value string) {
	if value == "" || b.runes == ftsMaxBody {
		return
	}
	if b.runes > 0 {
		b.text.WriteByte(' ')
		b.runes++
	}
	value = truncateRunes(value, ftsMaxBody-b.runes)
	b.text.WriteString(value)
	b.runes += utf8.RuneCountInString(value)
}
