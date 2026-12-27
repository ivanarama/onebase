package ui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/ivantit66/onebase/internal/metadata"
	"golang.org/x/net/html"
)

func TestConstantsNavigationPreservesActiveSubsystem(t *testing.T) {
	s, _, _ := newConstantsServer(t)
	const sub = "РаботаСЗадачами"
	s.reg.LoadSubsystems([]*metadata.Subsystem{{Name: sub, Title: "Управление задачами", Contents: metadata.SubsystemContents{Catalogs: []string{"Организации"}}}})
	s.reg.LoadHomePage(&metadata.HomePage{Hidden: true})
	router := chi.NewRouter()
	s.Mount(router)
	request := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	findURL := func(body, tag, attr, path string) *url.URL {
		t.Helper()
		doc, err := html.Parse(strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var visit func(*html.Node) *url.URL
		visit = func(n *html.Node) *url.URL {
			if n.Type == html.ElementNode && n.Data == tag {
				for _, a := range n.Attr {
					if a.Key == attr {
						if u, e := url.Parse(a.Val); e == nil && strings.EqualFold(u.Path, path) {
							return u
						}
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if u := visit(c); u != nil {
					return u
				}
			}
			return nil
		}
		u := visit(doc)
		if u == nil {
			t.Fatalf("%s %s for %s not found", tag, attr, path)
		}
		return u
	}
	requireSub := func(u *url.URL, want string) {
		t.Helper()
		if got := u.Query().Get("subsystem"); got != want {
			t.Fatalf("%s: subsystem=%q, want %q", u, got, want)
		}
	}
	requireOK := func(r *httptest.ResponseRecorder) string {
		t.Helper()
		if r.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	requireSidebar := func(body string) {
		t.Helper()
		requireSub(findURL(body, "a", "href", "/ui/catalog/Организации"), sub)
	}

	home := requireOK(request(http.MethodGet, "/ui/?"+url.Values{"subsystem": {sub}}.Encode(), nil))
	allFunctions := findURL(home, "a", "href", "/ui/all-functions")
	requireSub(allFunctions, sub)
	functions := requireOK(request(http.MethodGet, allFunctions.String(), nil))
	constants := findURL(functions, "a", "href", "/ui/constants")
	requireSub(constants, sub)
	body := requireOK(request(http.MethodGet, constants.String(), nil))
	requireSidebar(body)
	action := findURL(body, "form", "action", "/ui/constants")
	requireSub(action, sub)

	// A validation error re-renders the same form and must not lose the menu.
	invalid := requireOK(request(http.MethodPost, action.String(), url.Values{"ТипКооператива": {"МУСОР"}}))
	if !strings.Contains(invalid, "недопустимое значение") {
		t.Fatal("missing validation error")
	}
	requireSidebar(invalid)
	requireSub(findURL(invalid, "form", "action", "/ui/constants"), sub)
	valid := url.Values{"ТипКооператива": {"СТ"}}
	saved := request(http.MethodPost, action.String(), valid)
	if saved.Code != http.StatusSeeOther {
		t.Fatalf("save HTTP %d", saved.Code)
	}
	redirect, err := url.Parse(saved.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if redirect.Path != "/ui/constants" || redirect.Query().Get("saved") != "1" {
		t.Fatalf("unexpected redirect %s", redirect)
	}
	requireSub(redirect, sub)
	requireSidebar(requireOK(request(http.MethodGet, redirect.String(), nil)))

	// Direct entry remains independent of the hidden global home page.
	for _, path := range []string{"/ui/constants", "/ui/constants?subsystem=Unknown"} {
		direct := requireOK(request(http.MethodGet, path, nil))
		directAction := findURL(direct, "form", "action", "/ui/constants")
		requireSub(directAction, "")
		directSave := request(http.MethodPost, path, valid)
		if directSave.Code != http.StatusSeeOther || directSave.Header().Get("Location") != "/ui/constants?saved=1" {
			t.Fatalf("direct save: %d %q", directSave.Code, directSave.Header().Get("Location"))
		}
	}
}
