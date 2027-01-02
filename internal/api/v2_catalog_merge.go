package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

func (h *handler) previewCatalogMerge(w http.ResponseWriter, r *http.Request) {
	e, name, ok := h.entityFromV2Route(w, r, metadata.KindCatalog)
	if !ok || !requireRESTPerm(w, r, e.Kind, name, "merge") || !requireRESTPerm(w, r, e.Kind, name, "read") {
		return
	}
	limitRESTBody(w, r)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	dec.UseNumber()
	var req storage.CatalogMergeRequest
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid catalog merge request", "", 0)
		return
	}
	decisions := h.fieldDecisions(r.Context(), e)
	for field := range req.Resolution {
		if infoRegFieldMasked(decisions, field) {
			writeError(w, 403, "forbidden", "", 0)
			return
		}
	}
	access, err := h.rowDecision(r.Context(), e, "read")
	if err != nil || !access.Allowed {
		writeError(w, 403, "forbidden", "", 0)
		return
	}
	p, err := h.store.PreviewCatalogMerge(r.Context(), h.reg, name, req, func(ctx context.Context, row map[string]any) bool {
		return access.Unrestricted || h.matchRowPredicate(ctx, row, access.Predicate)
	})
	if err != nil {
		switch {
		case errors.Is(err, storage.ErrMergeDenied):
			writeError(w, 403, "forbidden", "", 0)
		case errors.Is(err, storage.ErrMergeRequest):
			writeError(w, 400, "invalid catalog merge request", "", 0)
		case errors.Is(err, storage.ErrMergeMissing):
			writeError(w, 404, "not found", "", 0)
		case errors.Is(err, storage.ErrMergeConflict):
			writeError(w, 409, err.Error(), "", 0)
		default:
			writeError(w, 500, "catalog preview unavailable", "", 0)
		}
		return
	}
	for field := range p.Resolution {
		if infoRegFieldMasked(decisions, field) {
			delete(p.Resolution, field)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSONV2(w, http.StatusOK, restV2Envelope{Data: p})
}
