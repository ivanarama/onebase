package ui

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/access"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

const graphLimit = 100
const graphBatch = 64
const graphScanLimit = 100_000

type graphKey struct {
	Kind   metadata.Kind `json:"kind"`
	Entity string        `json:"entity"`
	ID     uuid.UUID     `json:"id"`
}

type graphChild struct {
	graphKey
	TypeLabel    string   `json:"type_label"`
	Label        string   `json:"label"`
	URL          string   `json:"url"`
	Relations    []string `json:"relations"`
	DeletionMark bool     `json:"deletion_mark"`
	Posted       *bool    `json:"posted,omitempty"`
	HasChildren  bool     `json:"has_children"`
}

type graphLevel struct {
	Node      graphKey     `json:"node"`
	Children  []graphChild `json:"children"`
	Truncated bool         `json:"truncated"`
	Limit     int          `json:"limit"`
}

// FieldDecisions merges votes without reporting malformed policies. Validate
// each reading role first, even when another role grants full access.
func graphValidateFields(ctx context.Context, meta *metadata.Entity, fields []string) error {
	user := auth.UserFromContext(ctx)
	if user == nil || (user.IsAdmin && !access.MaskAdmin()) {
		return nil
	}
	kind := string(meta.Kind)
	for _, role := range user.Roles {
		if role == nil || !auth.PermissionHas(role.Permissions, kind, meta.Name, "read") {
			continue
		}
		seen := map[string]bool{}
		for name, policy := range role.Permissions.FieldAccess.Policies(kind, meta.Name) {
			key := strings.ToLower(strings.TrimSpace(name))
			if fields != nil {
				match := false
				for _, f := range fields {
					if strings.EqualFold(key, f) {
						match = true
						break
					}
				}
				if !match {
					continue
				}
			}
			if seen[key] {
				return errors.New("ambiguous graph field policy")
			}
			seen[key] = true
			if err := access.ValidateFieldPolicy(key, policy, meta); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) graphSource(ctx context.Context, k storage.ReferenceSourceKey) (storage.ReferenceRead, bool, error) {
	var meta *metadata.Entity
	fields := []string{k.Field}
	switch k.Kind {
	case "catalog", "document":
		meta = s.reg.GetEntity(k.Name)
		// Only owner row access applies to a table part.
		if k.TablePart != "" {
			fields = nil
		}
	case "register", "inforeg":
		if k.Kind == "register" {
			meta = storage.RegisterPredicateEntity(s.reg.GetRegister(k.Name))
		} else {
			meta = storage.InfoRegisterPredicateEntity(s.reg.GetInfoRegister(k.Name))
		}
		fields = append(fields, "recorder", "recorder_type")
	case "accountreg":
		ar := s.reg.GetAccountRegister(k.Name)
		meta = storage.AccountRegisterPredicateEntity(ar)
		if ar != nil {
			for i, f := range ar.Subconto {
				if f.Name == k.Field {
					fields[0] = metadata.SubcontoColumn(i + 1)
				}
			}
		}
		fields = append(fields, "регистратор", "регистратор_тип")
	}
	read := storage.ReferenceRead{Source: k}
	if meta == nil {
		return read, false, errors.New("missing graph source")
	}
	d, err := s.rowDecision(ctx, meta, "read")
	if err != nil || !d.Allowed {
		return read, false, err
	}
	if len(fields) > 0 {
		if err := graphValidateFields(ctx, meta, fields); err != nil {
			return read, false, err
		}
		decisions := s.fieldDecisions(ctx, meta)
		for _, field := range fields {
			if registerFieldProtected(decisions, field) {
				return read, false, nil
			}
		}
	}
	read.RowFilterEvaluated = true
	if !d.Unrestricted {
		read.Predicate = d.Predicate
	}
	return read, true, nil
}

type graphRecord struct {
	label          string
	marked, posted bool
}

// Select only label fields and flags so system flags and presentation fields come
// from the same RLS-filtered SELECT. An object denial is an empty batch.
func (s *Server) graphRows(ctx context.Context, e *metadata.Entity, ids []uuid.UUID) (map[string]*graphRecord, error) {
	if e == nil {
		return nil, errors.New("missing graph target")
	}
	d, err := s.rowDecision(ctx, e, "read")
	if err != nil || !d.Allowed {
		return nil, err
	}
	if err := graphValidateFields(ctx, e, nil); err != nil {
		return nil, err
	}
	var predicate *storage.Predicate
	if !d.Unrestricted {
		predicate = d.Predicate
	}
	fields := append(metadata.LabelFields(e), metadata.Field{Name: "deletion_mark", Type: metadata.FieldTypeBool})
	if e.Kind == metadata.KindDocument {
		fields = append(fields, metadata.Field{Name: "posted", Type: metadata.FieldTypeBool})
	}
	rows, err := s.store.GetFieldsByIDsFiltered(ctx, e, ids, fields, predicate)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*graphRecord, len(rows))
	for id, row := range rows {
		out[id] = &graphRecord{
			label:  s.maskedRecordLabel(ctx, e, row),
			marked: asBool(row["deletion_mark"]),
			posted: asBool(row["posted"]),
		}
	}
	return out, nil
}

func (s *Server) graphChildren(ctx context.Context, root graphKey, lang string) (*graphLevel, error) {
	keys, err := storage.ReferenceSources(root.Entity, s.reg)
	if err != nil {
		return nil, err
	}
	var reads []storage.ReferenceRead
	for _, k := range keys {
		read, ok, err := s.graphSource(ctx, k)
		if err != nil {
			return nil, err
		}
		if ok {
			reads = append(reads, read)
		}
	}
	iter, err := s.store.NewReferenceIterator(root.Entity, root.ID, s.reg, reads, graphBatch)
	if err != nil {
		return nil, err
	}
	level := &graphLevel{Node: root, Limit: graphLimit, Children: []graphChild{}}
	for scanned := 0; ; {
		var batch []*storage.ReferenceCandidate
		groups := map[string][]uuid.UUID{}
		for len(batch) < graphBatch {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			c, err := iter.Next(ctx)
			if err != nil {
				return nil, err
			}
			if c == nil {
				break
			}
			scanned++
			if scanned > graphScanLimit {
				return nil, errors.New("graph traversal limit")
			}
			batch = append(batch, c)
			groups[c.Key.Entity] = append(groups[c.Key.Entity], c.Key.ID)
		}
		rows := map[string]map[string]*graphRecord{}
		for name, ids := range groups {
			rows[name], err = s.graphRows(ctx, s.reg.GetEntity(name), ids)
			if err != nil {
				return nil, err
			}
		}
		// Iterate in storage order, never map order. Hidden targets cost no slots.
		for _, c := range batch {
			k := c.Key
			row := rows[k.Entity][k.ID.String()]
			if row == nil {
				continue
			}
			if len(level.Children) == graphLimit {
				level.Truncated = true
				return level, nil
			}
			e := s.reg.GetEntity(k.Entity)
			child := graphChild{
				graphKey:     graphKey{k.Kind, k.Entity, k.ID},
				TypeLabel:    e.DisplayName(lang),
				Label:        row.label,
				URL:          "/ui/" + string(k.Kind) + "/" + strings.ToLower(k.Entity) + "/" + k.ID.String(),
				Relations:    c.Relations,
				DeletionMark: row.marked,
				HasChildren:  true, // Optimistic until the next level is expanded.
			}
			if k.Kind == metadata.KindDocument {
				child.Posted = &row.posted
			}
			level.Children = append(level.Children, child)
		}
		if len(batch) < graphBatch {
			return level, nil
		}
	}
}

var graphPage = template.Must(template.New("graph").Parse(`<!doctype html><meta charset="utf-8"><title>{{.}}</title><main><h1>{{.}}</h1></main>`))

func (s *Server) subordination(children bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fail := func(status int) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(status)})
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		e := s.reg.GetEntity(chi.URLParam(r, "entity"))
		if err != nil || id == uuid.Nil || e == nil || (e.Kind != metadata.KindDocument && e.Kind != metadata.KindCatalog) || !strings.EqualFold(string(e.Kind), chi.URLParam(r, "kind")) {
			fail(404)
			return
		}
		rows, err := s.graphRows(ctx, e, []uuid.UUID{id})
		if err != nil {
			fail(500)
			return
		}
		row := rows[id.String()]
		if row == nil {
			fail(404)
			return
		}
		if !children {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = graphPage.Execute(w, row.label)
			return
		}
		level, err := s.graphChildren(ctx, graphKey{e.Kind, e.Name, id}, s.resolveLang(r))
		if err != nil || ctx.Err() != nil {
			fail(500)
			return
		}
		_ = json.NewEncoder(w).Encode(level)
	}
}
