package ui

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestAttachmentLinkHTTP(t *testing.T) {
	s, e, router := newAttachmentHTTPServer(t)
	ctx := t.Context()
	user := rowOwnerUser("alice", e.Name, "read", "write")
	user.ID = uuid.NewString()
	id := seedOwnerRow(t, ctx, s, e, user.Login, nil)
	path := "/ui/catalog/" + e.Name + "/" + id.String() + "/attachments"
	const origin = "https://example.org"
	requestOrigin := origin
	request := func(method, path string, v any, want int) []byte {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, origin+path, bytes.NewReader(b))
		req.Header.Set("Origin", requestOrigin)
		req = req.WithContext(auth.ContextWithUser(ctx, user))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: %d want %d: %s", path, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	must(err)
	code, err := s.store.IssueLinkCode(ctx, user.ID)
	must(err)
	base, err := s.store.LinkBaseID(ctx)
	must(err)
	sess := storage.LinkSession{Origin: origin, Base: base, User: user.ID, Session: "session", Window: "window", Workstation: uuid.NewString()}
	request("POST", path+"/link?native=true", linkSubmission{}, 403)
	s.linkSession = func(*http.Request) (storage.LinkSession, bool) { return sess, true }
	control := func(op string, v, dst any) {
		t.Helper()
		must(json.Unmarshal(request("POST", "/ui/attachment-links/"+op, v, 200), dst))
	}
	control("register", map[string]any{"Code": code, "PublicKey": pub}, &sess.Key)
	control("window", struct{}{}, &sess.Native)
	r := storage.LinkReceipt{Version: 1, LinkSession: sess, LinkOwner: storage.LinkOwner{Kind: string(e.Kind), Name: e.Name, ID: id}, Grant: uuid.NewString(), Path: "/missing/a.ogg", Size: 25, MIME: "audio/ogg"}
	control("challenge", struct{}{}, &r.LinkChallenge)
	send := func(r storage.LinkReceipt, want int) []byte {
		t.Helper()
		return request("POST", path+"/link", linkSubmission{r, ed25519.Sign(priv, r.SigningBytes())}, want)
	}
	for _, change := range []func(*storage.LinkReceipt){
		func(r *storage.LinkReceipt) { r.Base = uuid.NewString() },
		func(r *storage.LinkReceipt) { r.Session += "x" },
		func(r *storage.LinkReceipt) { r.Native += "x" },
		func(r *storage.LinkReceipt) { r.User += "x" },
		func(r *storage.LinkReceipt) { r.Key = uuid.NewString() },
		func(r *storage.LinkReceipt) { r.Expires = 1 },
		func(r *storage.LinkReceipt) { r.ID = uuid.New() },
	} {
		bad := r
		change(&bad)
		send(bad, 403)
	}
	request("POST", path+"/link", linkSubmission{Receipt: r}, 403)
	bad := r
	bad.Path += "x"
	request("POST", path+"/link", linkSubmission{bad, ed25519.Sign(priv, r.SigningBytes())}, 403)
	requestOrigin = "https://other.invalid"
	send(r, 403)
	requestOrigin = origin
	writer := user
	user = rowOwnerUser("alice", e.Name, "read")
	user.ID = writer.ID
	send(r, 403)
	user = writer
	var a storage.Attachment
	must(json.Unmarshal(send(r, 200), &a))
	send(r, 403)
	sess.Workstation = uuid.NewString()
	list := string(request("GET", path, nil, 200))
	if !strings.Contains(list, r.Path) || !strings.Contains(list, `"other_workstation":true`) || strings.Contains(list, `"audio":`) {
		t.Fatal(list)
	}
	if w := downloadAttachmentHTTP(router, a, user, nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	vars := map[string]any{}
	s.registerAttachmentBuiltins(vars, func() context.Context { return auth.ContextWithUser(ctx, user) })
	_, err = vars["ПутьКВложению"].(interpreter.BuiltinFunc)([]any{a.ID.String()}, "", 0)
	if !errors.Is(err, storage.ErrAttachmentLink) {
		t.Fatal(err)
	}
	sess.Workstation = r.Workstation
	control("challenge", struct{}{}, &r.LinkChallenge)
	request("POST", "/ui/attachment-links/revoke", struct{}{}, 200)
	send(r, 403)
}

func TestPublicFileLink(t *testing.T) {
	_, r, db := newPublicFilesServer(t)
	db.SetFilesDir(t.TempDir())
	token := publishTestFile(t, db, "a.txt", "text/plain", "secret", storage.PublishOptions{})
	if _, err := db.Exec(t.Context(), "UPDATE _attachments SET loc='link'"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/pub/"+token, nil)
	req.Header.Set("If-None-Match", `W/"`+token+`"`)
	r.ServeHTTP(w, req)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
