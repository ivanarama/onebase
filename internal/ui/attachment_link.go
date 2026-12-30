package ui

import (
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/storage"
)

func (s *Server) currentLinkSession(r *http.Request) (storage.LinkSession, bool) {
	u := auth.UserFromContext(r.Context())
	if s.linkSession != nil && r.TLS != nil && u != nil && u.ID != "" {
		sess, ok := s.linkSession(r)
		if ok && sess.User == u.ID && sess.Session != "" && sess.Origin == "https://"+r.Host {
			base, err := s.store.LinkBaseID(r.Context())
			if err == nil && base == sess.Base {
				return sess, true
			}
		}
	}
	return storage.LinkSession{}, false
}

func (s *Server) linkRequest(w http.ResponseWriter, r *http.Request, dst any) (storage.LinkSession, bool) {
	sess, ok := s.currentLinkSession(r)
	if !ok || r.Header.Get("Origin") != sess.Origin {
		http.Error(w, "forbidden", http.StatusForbidden)
		return storage.LinkSession{}, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return storage.LinkSession{}, false
	}
	return sess, true
}

// The one-time code is issued outside the WebView by the database administrator.
func (s *Server) linkControl(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code      string
		PublicKey ed25519.PublicKey
	}
	sess, ok := s.linkRequest(w, r, &req)
	if !ok {
		return
	}
	ctx := r.Context()
	var result any
	var err error
	switch chi.URLParam(r, "operation") {
	case "register":
		result, err = s.store.RegisterLinkKey(ctx, sess.User, req.Code, req.PublicKey)
	case "revoke":
		err = s.store.RevokeLinkKey(ctx, sess.User, sess.Key)
	case "window":
		result, err = s.store.BeginLinkWindow(ctx, sess.User, sess.Key, sess.Window)
	case "challenge":
		result, err = s.store.NewLinkChallenge(ctx, sess)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	respondJSONTo(w, result)
}

type linkSubmission struct {
	Receipt   storage.LinkReceipt
	Signature []byte
}

func (s *Server) attachmentLink(w http.ResponseWriter, r *http.Request) {
	var req linkSubmission
	sess, ok := s.linkRequest(w, r, &req)
	if !ok {
		return
	}
	entity := s.getEntity(w, r)
	if entity == nil {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", 400)
		return
	}
	owner := storage.LinkOwner{Kind: string(entity.Kind), Name: entity.Name, ID: id}
	if !s.requireOwnerRow(w, r, owner.Kind, owner.Name, "write", id) {
		return
	}
	if !storage.AttachmentExtAllowed(s.allowedAttachmentTypes, storage.SanitizeAttachmentName(req.Receipt.Path)) {
		http.Error(w, s.tr(s.resolveLang(r), "Недопустимый тип файла"), http.StatusUnsupportedMediaType)
		return
	}
	a, err := s.store.SaveAttachmentLink(r.Context(), sess, owner, req.Receipt, req.Signature)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	respondJSONTo(w, a)
}
