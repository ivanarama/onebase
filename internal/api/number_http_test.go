package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/ast"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/dsl/lexer"
	"github.com/ivantit66/onebase/internal/dsl/parser"
	"github.com/ivantit66/onebase/internal/entityservice"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestRESTNumberPrecision(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		amount := metadata.Field{Name: "Amount", Type: metadata.FieldTypeNumber, Length: 20, Scale: 2}
		part := metadata.TablePart{Name: "Lines", Fields: []metadata.Field{amount}}
		entity := &metadata.Entity{Name: "Ledger", Kind: metadata.KindCatalog, Fields: []metadata.Field{amount}, TableParts: []metadata.TablePart{part}}
		entities := []*metadata.Entity{entity}
		ctx := context.Background()
		if err := db.Migrate(ctx, entities); err != nil {
			t.Fatal(err)
		}
		reg := runtime.NewRegistry()
		prog, err := parser.New(lexer.New(`Процедура ПриСозданииНового(Объект)
    Если Объект.Amount <> Число("1234567890123456.78") Тогда
        ВызватьИсключение("amount changed before create hook");
    КонецЕсли;
КонецПроцедуры`, "Ledger.os")).ParseProgram()
		if err != nil {
			t.Fatal(err)
		}
		reg.Load(runtime.LoadOptions{Entities: entities, Programs: map[string]*ast.Program{entity.Name: prog}})
		interp := interpreter.New()
		h := &handler{reg: reg, store: db, interp: interp, entitySvc: &entityservice.Service{Store: db, Reg: reg, Interp: interp}}
		r := chi.NewRouter()
		r.Post("/catalogs/{entity}", h.createObject(metadata.KindCatalog))
		r.Get("/catalogs/{entity}/{id}", h.getObject(metadata.KindCatalog))
		r.Put("/catalogs/{entity}/{id}", h.updateObject(metadata.KindCatalog))
		h.mountV2(r)
		for _, base := range []string{"/catalogs/Ledger", "/api/v2/catalog/Ledger"} {
			t.Run(base, func(t *testing.T) {
				request := func(method, path, body, version string) *httptest.ResponseRecorder {
					req := httptest.NewRequest(method, path, strings.NewReader(body))
					if version != "" {
						req.Header.Set("If-Match", version)
					}
					req.Header.Set("Content-Type", "application/json")
					out := httptest.NewRecorder()
					r.ServeHTTP(out, req.WithContext(auth.ContextWithOpenAccess(req.Context())))
					return out
				}
				object := func(rec *httptest.ResponseRecorder) map[string]json.RawMessage {
					t.Helper()
					if rec.Code < 200 || rec.Code >= 300 {
						t.Fatalf("status %d: %s", rec.Code, rec.Body)
					}
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(rec.Body.Bytes(), &fields); err != nil {
						t.Fatal(err)
					}
					if data, ok := fields["data"]; ok {
						if err := json.Unmarshal(data, &fields); err != nil {
							t.Fatal(err)
						}
					}
					return fields
				}
				post := object(request("POST", base, `{"amount":1234567890123456.78,"__tableparts":{"lines":[{"amount":9007199254740993}]}}`, ""))
				var id uuid.UUID
				if err := json.Unmarshal(post["id"], &id); err != nil {
					t.Fatal(err)
				}
				path := base + "/" + id.String()
				check := func(header, line string) {
					t.Helper()
					fields := object(request("GET", path, "", ""))
					if got := strings.Trim(string(fields["Amount"]), "\""); got != header {
						t.Errorf("GET amount = %s, want %s", got, header)
					}
					stored, err := db.GetByID(ctx, entity.Name, id, entity)
					if err != nil || fmt.Sprint(stored["Amount"]) != header {
						t.Errorf("stored header = %v, err = %v", stored, err)
					}
					rows, err := db.GetTablePartRows(ctx, entity.Name, part.Name, id, part)
					if err != nil || len(rows) != 1 || fmt.Sprint(rows[0]["Amount"]) != line {
						t.Errorf("stored rows = %v, err = %v", rows, err)
					}
				}
				check("1234567890123456.78", "9007199254740993")
				_ = object(request(http.MethodPut, path, `{"Amount":-1234567890123456.789,"__tableparts":{"Lines":[{"Amount":9.007199254740993e15}]}}`, "1"))
				check("-1234567890123456.79", "9007199254740993")
				failed := request(http.MethodPut, path, `{"Amount":0,"__tableparts":{"Lines":[{"Amount":1e20}]}}`, "2")
				if failed.Code < 400 || failed.Code >= 500 {
					t.Fatalf("overflow status %d: %s", failed.Code, failed.Body)
				}
				check("-1234567890123456.79", "9007199254740993")
			})
		}
	})
}
