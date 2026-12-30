package storage_test

import (
	"context"
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestAttachmentLinkMatrix(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := t.Context()
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		pub, priv, err := ed25519.GenerateKey(nil)
		must(err)
		code, err := db.IssueLinkCode(ctx, "alice")
		must(err)
		if _, err = db.RegisterLinkKey(ctx, "bob", code, pub); err == nil {
			t.Fatal("wrong user")
		}
		key, err := db.RegisterLinkKey(ctx, "alice", code, pub)
		must(err)
		if _, err = db.RegisterLinkKey(ctx, "alice", code, pub); err == nil {
			t.Fatal("code replay")
		}
		base, err := db.LinkBaseID(ctx)
		must(err)
		s := storage.LinkSession{User: "alice", Origin: "https://example.org", Base: base, Key: key, Window: "w1", Session: "s1", Workstation: uuid.NewString()}
		s.Native, err = db.BeginLinkWindow(ctx, s.User, key, s.Window)
		must(err)
		o := storage.LinkOwner{Kind: "catalog", Name: "Товары", ID: uuid.New()}
		r := storage.LinkReceipt{Version: 1, LinkSession: s, LinkOwner: o, Grant: uuid.NewString(), Path: `C:\нет\чек.pdf`, MIME: "application/pdf", Size: 100}
		r.LinkChallenge, err = db.NewLinkChallenge(ctx, s)
		must(err)
		save := func(ctx context.Context, r storage.LinkReceipt) (storage.Attachment, error) {
			return db.SaveAttachmentLink(ctx, s, o, r, ed25519.Sign(priv, r.SigningBytes()))
		}
		for _, path := range []string{"", "a", "C:foo", "/a/../b", "/a\x00", "/a\n", "/" + strings.Repeat("a", 4096)} {
			bad := r
			bad.Path = path
			if _, err = save(ctx, bad); err == nil {
				t.Fatal("invalid path accepted")
			}
		}
		rollback := errors.New("rollback")
		err = db.WithTx(ctx, func(ctx context.Context) error {
			if _, e := save(ctx, r); e != nil {
				return e
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		a, err := save(ctx, r)
		must(err)
		if _, err = save(ctx, r); err == nil {
			t.Fatal("nonce replay")
		}
		list, err := db.ListAttachments(ctx, o.Kind, o.Name, o.ID)
		must(err)
		if len(list) != 1 || list[0].ID != a.ID || a.Loc != "link" || a.LinkCapturedAt.IsZero() || a.LinkGrantID != r.Grant || a.LinkPath != r.Path || a.LinkOrigin != s.Workstation || a.SizeBytes != 100 || a.MimeType != r.MIME {
			t.Fatalf("%+v", list)
		}
		if f, _, e := db.OpenAttachment(ctx, a.ID); f != nil || !errors.Is(e, storage.ErrAttachmentLink) {
			t.Fatal(e)
		}
		if p, _, _, e := db.MaterializeAttachment(ctx, a.ID); p != "" || !errors.Is(e, storage.ErrAttachmentLink) {
			t.Fatal(e)
		}
		if token, e := db.PublishAttachment(ctx, a.ID, storage.PublishOptions{}); token != "" || !errors.Is(e, storage.ErrAttachmentLink) {
			t.Fatal(e)
		}
		r.LinkChallenge, err = db.NewLinkChallenge(ctx, s)
		must(err)
		_, err = db.BeginLinkWindow(ctx, s.User, key, s.Window)
		must(err)
		if _, err = save(ctx, r); err == nil {
			t.Fatal("old window")
		}
		must(db.DeleteAttachment(ctx, a.ID))
	})
}

func TestLinkSigningVector(t *testing.T) {
	r := storage.LinkReceipt{Version: 1, LinkSession: storage.LinkSession{Origin: "https://example.org", Base: "b", User: "u", Session: "s", Key: "k", Window: "w", Native: "n", Workstation: "ws"}, LinkOwner: storage.LinkOwner{Kind: "catalog", Name: "Чеки", ID: uuid.Nil}, Grant: "g", Path: `C:\a&b`, MIME: "text/plain", Size: 123, LinkChallenge: storage.LinkChallenge{Nonce: "challenge", Expires: 456}}
	const want = `["onebase.link",1,"https://example.org","b","u","s","k","w","n","ws","catalog","Чеки","00000000-0000-0000-0000-000000000000","g","C:\\a\u0026b","text/plain",123,"challenge",456]`
	if string(r.SigningBytes()) != want {
		t.Fatalf("v1: %s", r.SigningBytes())
	}
}
