package launcher

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/ivantit66/onebase/internal/metadata"
)

type entityPanel struct {
	*configuratorData
	Item     cfgEntity
	Document bool
}

func panelNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h *handler) configuratorPanel(w http.ResponseWriter, r *http.Request) {
	nodes := r.URL.Query()["node"]
	if len(nodes) != 1 || !strings.HasPrefix(nodes[0], "e-") || !metadata.ValidIdent(nodes[0][2:]) {
		http.Error(w, http.StatusText(400), 400)
		return
	}
	b, err := h.store.Get(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	lang := resolveLang(r)
	data := h.loadCfgData(r.Context(), b, "tree", lang)
	data.Lang = lang
	if data.Error != "" {
		http.Error(w, http.StatusText(500), 500)
		return
	}
	var panel *entityPanel
	for kind, items := range [][]cfgEntity{data.Catalogs, data.Docs} {
		for _, item := range items {
			if item.Name != nodes[0][2:] {
				continue
			}
			if panel != nil {
				http.Error(w, http.StatusText(http.StatusConflict), http.StatusConflict)
				return
			}
			panel = &entityPanel{data, item, kind == 1}
		}
	}
	if panel == nil {
		http.NotFound(w, r)
		return
	}
	var buf bytes.Buffer
	if err := cfgTmpl.ExecuteTemplate(&buf, "entity-panel", panel); err != nil {
		http.Error(w, http.StatusText(500), 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}
