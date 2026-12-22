package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
)

func TestSubordinationHTTP(t *testing.T) {
	for _, family := range []string{"header", "part", "register", "inforeg", "accountreg"} {
		t.Run(family, func(t *testing.T) {
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			owner := metadata.Field{Name: "Owner", Type: metadata.FieldTypeString}
			link := metadata.Field{Name: "Link", Type: "reference:Root", RefEntity: "Root"}
			root := &metadata.Entity{Name: "Root", Kind: metadata.KindCatalog, Fields: []metadata.Field{owner}}
			doc := &metadata.Entity{Name: "Invoice", Kind: metadata.KindDocument, Presentation: []string{"Description"}, Fields: []metadata.Field{owner, {Name: "Description", Type: metadata.FieldTypeString}}}
			if family == "header" || family == "part" {
				doc.Fields = append(doc.Fields, link)
			}
			if family == "part" {
				doc.TableParts = []metadata.TablePart{{Name: "Lines", Fields: []metadata.Field{link}}}
			}
			entities := []*metadata.Entity{root, doc}
			s, ctx := newSubmitTestServer(t, entities)
			id := uuid.New()
			must(s.store.Upsert(ctx, root.Name, id, map[string]any{"Owner": "alice"}, root))
			user := rowOwnerUser("alice", "Root", "read")
			p := &user.Roles[0].Permissions
			p.Documents = map[string][]string{"Invoice": {"read"}}
			p.Registers = map[string][]string{"Ledger": {"read"}}
			p.InfoRegs = map[string][]string{"Ledger": {"read"}}
			policy := p.RowAccess.Catalogs["Root"]
			p.RowAccess.Documents = map[string]auth.RowPolicies{"Invoice": policy}
			fields := auth.FieldPolicies{}
			p.FieldAccess.Documents = map[string]auth.FieldPolicies{"Invoice": {"Description": {Read: "hide"}}}
			reg := &metadata.Register{Name: "Ledger", Dimensions: []metadata.Field{link}, Attributes: []metadata.Field{owner}}
			info := &metadata.InfoRegister{Name: "Ledger", Recorder: true, Dimensions: []metadata.Field{link, {Name: "LineKey", Type: metadata.FieldTypeString}}, Resources: []metadata.Field{owner}}
			account := &metadata.AccountRegister{Name: "Ledger", Accounts: "Plan", Resources: []metadata.Field{link, owner}}
			opts := runtime.LoadOptions{Entities: entities}
			protected := []string{"Link", "recorder", "recorder_type"}
			table := metadata.RegisterTableName("Ledger")
			switch family {
			case "header", "part":
				fields = p.FieldAccess.Documents["Invoice"]
				protected = []string{"Link"}
			case "register":
				opts.Registers = []*metadata.Register{reg}
				must(s.store.MigrateRegisters(ctx, opts.Registers))
			case "inforeg":
				opts.InfoRegs = []*metadata.InfoRegister{info}
				must(s.store.MigrateInfoRegisters(ctx, opts.InfoRegs))
				table = metadata.InfoRegTableName("Ledger")
			case "accountreg":
				protected = []string{"Link", "регистратор", "регистратор_тип"}
				table = metadata.AccountRegTableName("Ledger")
				must(s.store.MigrateAccountRegisters(ctx, []*metadata.AccountRegister{account}))
				must(s.store.EnsureAccountsTable(ctx))
				must(s.store.SyncAccounts(ctx, []*metadata.ChartOfAccounts{{Name: "Plan", Accounts: []metadata.Account{{Code: "01"}}}}))
			}
			s.reg.Load(opts)
			if family == "accountreg" {
				s.reg.LoadAccountRegisters([]*metadata.AccountRegister{account}, nil)
			}
			p.FieldAccess.Registers = map[string]auth.FieldPolicies{"Ledger": fields}
			p.FieldAccess.InfoRegs = map[string]auth.FieldPolicies{"Ledger": fields}
			r := chi.NewRouter()
			s.Mount(r)
			path := "/ui/catalog/root/" + id.String() + "/subordination"
			get := func(path string, status int) string {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, path, nil)
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req.WithContext(auth.ContextWithUser(req.Context(), user)))
				if w.Code != status {
					t.Fatalf("status %d want %d: %.200s", w.Code, status, w.Body.String())
				}
				return w.Body.String()
			}
			childID := func(n int) uuid.UUID { return uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012d", n)) }
			add := func(n int, who string) {
				key := childID(n)
				values := map[string]any{"Owner": who, "Description": "secret"}
				if family == "header" {
					values["Link"] = id
				}
				must(s.store.Upsert(ctx, doc.Name, key, values, doc))
				rows := []map[string]any{{"Link": id, "Owner": "alice"}}
				switch family {
				case "part":
					must(s.store.UpsertTablePartRows(ctx, doc.Name, "Lines", key, []map[string]any{{"Link": id}, {"Link": id}}, doc.TableParts[0]))
				case "register":
					must(s.store.WriteMovements(ctx, reg.Name, doc.Name, key, rows, reg, nil))
				case "inforeg":
					rows[0]["LineKey"] = key.String()
					must(s.store.WriteInfoMovements(ctx, info.Name, doc.Name, key, rows, info, nil))
				case "accountreg":
					rows[0]["СчётДт"] = "01"
					rows[0]["СчётКт"] = "01"
					must(s.store.WriteAccountMovements(ctx, account.Name, doc.Name, key, rows, account, nil))
				}
			}
			add(1, "bob")
			add(200, "alice")
			check := func(count int, truncated bool) {
				t.Helper()
				body := get(path+"/children", 200)
				var level graphLevel
				must(json.Unmarshal([]byte(body), &level))
				if len(level.Children) != count || level.Limit != 100 || level.Node.ID != id || level.Truncated != truncated || strings.Contains(body, "secret") || strings.Contains(body, childID(1).String()) {
					t.Fatalf("unexpected level %.450s", body)
				}
				if count == 0 && (strings.Contains(body, "Invoice") || strings.Contains(body, childID(200).String()) || strings.Contains(body, "/ui/")) {
					t.Fatal(body)
				}
				if count > 0 && (level.Children[0].ID != childID(200) || level.Children[0].Posted == nil || level.Children[0].URL != "/ui/document/invoice/"+childID(200).String()) {
					t.Fatal(level.Children[0])
				}
			}
			check(1, false)
			p.FieldAccess.Documents["Invoice"]["Description"] = auth.FieldPolicy{Read: "mask_all"}
			check(1, false)
			get(path, 200)
			user.Login = "bob"
			get(path, 404)
			get(path+"/children", 404)
			user.Login = "alice"
			delete(p.Catalogs, "Root")
			get(path+"/children", 404)
			p.Catalogs["Root"] = []string{"read"}
			delete(p.Documents, "Invoice")
			check(0, false)
			p.Documents["Invoice"] = []string{"read"}
			if family == "part" {
				fields["Link"] = auth.FieldPolicy{Read: "hide"}
				check(1, false)
				doc.TableParts[0].Fields[0].PII = true
				if err := metadata.Validate(entities, nil); err == nil || !strings.Contains(err.Error(), "pii") {
					t.Fatalf("table part pii: %v", err)
				}
				return
			}
			for _, name := range protected {
				for _, strategy := range []string{"mask_all", "hide", "invalid"} {
					t.Run(name+"_"+strategy, func(t *testing.T) {
						fields[name] = auth.FieldPolicy{Read: strategy}
						defer delete(fields, name)
						if strategy == "invalid" {
							get(path+"/children", 500)
						} else {
							check(0, false)
						}
					})
				}
			}
			if family == "header" {
				for i := 201; i <= 300; i++ {
					add(i, "alice")
				}
				check(100, true)
				fields["Link"] = auth.FieldPolicy{Read: "mask_all"}
				check(0, false)
				return
			}
			deny := auth.RowPolicies{"read": {Field: "Owner", Op: "eq", Value: auth.RowValue{User: "login"}}}
			_, err := s.store.Exec(ctx, "UPDATE "+table+" SET owner='bob'")
			must(err)
			p.RowAccess.Registers = map[string]auth.RowPolicies{"Ledger": deny}
			p.RowAccess.InfoRegs = map[string]auth.RowPolicies{"Ledger": deny}
			check(0, false)
			p.RowAccess.Registers = nil
			p.RowAccess.InfoRegs = nil
			if family == "register" {
				for i := 2; i < 140; i++ {
					add(i, "bob")
				}
				for i := 201; i < 300; i++ {
					add(i, "alice")
				}
				check(100, false)
				add(300, "alice")
				check(100, true)
			}
			// A protected source must never execute SQL, even for the recorder type.
			_, err = s.store.Exec(ctx, "DROP TABLE "+table)
			must(err)
			for _, name := range protected {
				for _, strategy := range []string{"hide", "mask_all"} {
					fields[name] = auth.FieldPolicy{Read: strategy}
					check(0, false)
				}
				delete(fields, name)
			}
			get(path+"/children", 500)
		})
	}
}
