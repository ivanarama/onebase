package ui

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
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
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/processor"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestAttachmentLinkHTTP(t *testing.T) {
	dbtest.ForEachDialect(t, testAttachmentLinkHTTP)
}

func testAttachmentLinkHTTP(t *testing.T, db *storage.DB) {
	e := ownerCatalog("Вложения")
	s := newSubmitTestServerOn(t, db, []*metadata.Entity{e})
	db.SetFilesDir(t.TempDir())
	if err := db.EnsureAttachmentTable(t.Context()); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	s.Mount(router)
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
	proc := &processor.Processor{Name: "ПроверкаСсылки", Params: []processor.Param{{Name: "ИдВложения", Type: "string"}}}
	const source = `Процедура Выполнить()
    Если Не ПустаяСтрока(Параметры.ИдВложения) Тогда
        Черновик.Письмо = Новый ПисьмоEmail();
        Черновик.Письмо.Кому = "test@example.invalid";
        Черновик.Письмо.Тема = "Проверка ссылки";
        Черновик.Письмо.ПрисоединитьФайл(ПутьКВложению(Параметры.ИдВложения));
    Иначе
        Черновик.Письмо.Отправить();
        Сообщить(Мок.Email.Количество());
        Сообщить(Мок.Email[0].Вложений);
    КонецЕсли;
КонецПроцедуры`
	s.reg.LoadProcessors([]*processor.Processor{proc})
	s.reg.Load(runtime.LoadOptions{Entities: []*metadata.Entity{e}, Programs: map[string]*ast.Program{proc.Name: mustParse(t, source)}})
	// Ошибка встроенной функции прерывает обработку. Сохраняем то же письмо
	// для отправки через тестовый транспорт во втором запуске.
	extra := interpreter.NewTestProfile().Vars()
	extra["Черновик"] = &interpreter.MapThis{M: map[string]any{}}
	run := func(id string) ([]string, error) {
		t.Helper()
		msgs, runErr, err := s.RunProcessor(auth.ContextWithUser(ctx, user), s.reg, proc.Name,
			map[string]string{"ИдВложения": id}, nil, extra)
		must(err)
		return msgs, runErr
	}
	if _, err := run(a.ID.String()); err == nil || err.Error() != "ПутьКВложению: "+storage.ErrAttachmentLink.Error() {
		t.Fatalf("ожидался отказ ПутьКВложению для локальной ссылки, получено %v", err)
	}
	msgs, err := run("")
	must(err)
	if len(msgs) != 2 || msgs[0] != "1" || msgs[1] != "0" {
		t.Fatalf("ожидалось одно письмо без вложений, получено %q", msgs)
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
