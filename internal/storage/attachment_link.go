package storage

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const AttachmentLink = "link"

var ErrAttachmentLink = errors.New("вложение-ссылка не имеет серверного содержимого")
var ErrLinkCapture = errors.New("invalid attachment capture")

func (db *DB) ensureAttachmentLinks(ctx context.Context) error {
	for _, col := range []string{"link_path", "link_origin", "link_grant_id", "link_captured_at"} {
		typ := "TEXT NOT NULL DEFAULT ''"
		if col == "link_captured_at" {
			typ = db.dialect.TypeTimestamp()
		}
		if err := db.AddColumnIfMissing(ctx, "_attachments", col, typ); err != nil {
			return err
		}
	}
	for _, q := range []string{
		"CREATE TABLE IF NOT EXISTS _link_base (singleton INTEGER PRIMARY KEY, identity_id TEXT NOT NULL)",
		"CREATE TABLE IF NOT EXISTS _link_codes (digest TEXT PRIMARY KEY, principal TEXT NOT NULL, expires BIGINT NOT NULL)",
		"CREATE TABLE IF NOT EXISTS _link_keys (key_id TEXT PRIMARY KEY, principal TEXT NOT NULL, pub TEXT NOT NULL, expires BIGINT NOT NULL)",
		"CREATE TABLE IF NOT EXISTS _link_windows (key_id TEXT NOT NULL, window_id TEXT NOT NULL, session_id TEXT NOT NULL, nonce TEXT NOT NULL, expires BIGINT NOT NULL, PRIMARY KEY(key_id,window_id))",
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			return err
		}
	}
	_, err := db.Exec(ctx, "INSERT INTO _link_base VALUES (1,$1) ON CONFLICT DO NOTHING", uuid.NewString())
	return err
}

func (db *DB) LinkBaseID(ctx context.Context) (string, error) {
	var id string
	err := db.QueryRow(ctx, "SELECT identity_id FROM _link_base WHERE singleton=1").Scan(&id)
	return id, err
}

func linkDigest(code string) string {
	h := sha256.Sum256([]byte(code))
	return hex.EncodeToString(h[:])
}

// IssueLinkCode is for the trusted administrative channel only. Never return the code to a page.
func (db *DB) IssueLinkCode(ctx context.Context, user string) (string, error) {
	if err := writeAllowed(ctx); err != nil {
		return "", err
	}
	if user == "" {
		return "", ErrLinkCapture
	}
	code := uuid.NewString()
	_, err := db.Exec(ctx, "INSERT INTO _link_codes VALUES ($1,$2,$3)", linkDigest(code), user, time.Now().Unix()+300)
	return code, err
}

func (db *DB) RegisterLinkKey(ctx context.Context, user, code string, key ed25519.PublicKey) (string, error) {
	if err := writeAllowed(ctx); err != nil {
		return "", err
	}
	if len(key) != ed25519.PublicKeySize {
		return "", ErrLinkCapture
	}
	id := uuid.NewString()
	err := db.WithTxScope(ctx, func(ctx context.Context) error {
		tag, err := db.Exec(ctx, "DELETE FROM _link_codes WHERE digest=$1 AND principal=$2 AND expires>$3", linkDigest(code), user, time.Now().Unix())
		if err != nil {
			return err
		}
		if tag.RowsAffected != 1 {
			return ErrLinkCapture
		}
		_, err = db.Exec(ctx, "INSERT INTO _link_keys VALUES ($1,$2,$3,$4)", id, user, hex.EncodeToString(key), time.Now().Add(30*24*time.Hour).Unix())
		return err
	})
	return id, err
}

func (db *DB) RevokeLinkKey(ctx context.Context, user, key string) error {
	if err := writeAllowed(ctx); err != nil {
		return err
	}
	tag, err := db.Exec(ctx, "DELETE FROM _link_keys WHERE principal=$1 AND key_id=$2", user, key)
	if err == nil && tag.RowsAffected != 1 {
		return ErrLinkCapture
	}
	return err
}

// LinkSession comes from authenticated server state, never from the receipt.
type LinkSession struct {
	Origin, Base, User, Session, Key, Window, Native, Workstation string
}

// BeginLinkWindow replaces all pending captures of this window, leaving other windows intact.
func (db *DB) BeginLinkWindow(ctx context.Context, user, key, window string) (string, error) {
	if err := writeAllowed(ctx); err != nil {
		return "", err
	}
	if window == "" {
		return "", ErrLinkCapture
	}
	id := uuid.NewString()
	tag, err := db.Exec(ctx, `INSERT INTO _link_windows SELECT key_id,$1,$2,'',0 FROM _link_keys WHERE principal=$3 AND key_id=$4 AND expires>$5
 ON CONFLICT(key_id,window_id) DO UPDATE SET session_id=excluded.session_id,nonce='',expires=0`, window, id, user, key, time.Now().Unix())
	if err != nil {
		return "", err
	}
	if tag.RowsAffected != 1 {
		return "", ErrLinkCapture
	}
	return id, nil
}

type LinkChallenge struct {
	Nonce   string
	Expires int64
}

// Bind the pending challenge to the authenticated context even if the
// same signing key is subsequently used in a different login session.
func (s LinkSession) nonceDigest(nonce string) string {
	b, _ := json.Marshal([]any{s, nonce})
	return linkDigest(string(b))
}

func (db *DB) NewLinkChallenge(ctx context.Context, s LinkSession) (LinkChallenge, error) {
	if err := writeAllowed(ctx); err != nil {
		return LinkChallenge{}, err
	}
	c := LinkChallenge{uuid.NewString(), time.Now().Unix() + 300}
	tag, err := db.Exec(ctx, `UPDATE _link_windows SET nonce=$1,expires=$2 WHERE key_id=$3 AND window_id=$4 AND session_id=$5
 AND EXISTS(SELECT 1 FROM _link_keys WHERE key_id=$6 AND principal=$7 AND expires>$8)`, s.nonceDigest(c.Nonce), c.Expires, s.Key, s.Window, s.Native, s.Key, s.User, time.Now().Unix())
	if err != nil {
		return LinkChallenge{}, err
	}
	if tag.RowsAffected != 1 {
		return LinkChallenge{}, ErrLinkCapture
	}
	return c, nil
}

type LinkOwner struct {
	Kind, Name string
	ID         uuid.UUID
}
type LinkReceipt struct {
	Version int
	LinkSession
	LinkOwner
	Grant, Path, MIME string
	Size              int64
	LinkChallenge
}

// SigningBytes v1 uses an ordered JSON array of scalar values with Go encoding/json escaping.
func (r LinkReceipt) SigningBytes() []byte {
	b, _ := json.Marshal([]any{"onebase.link", r.Version, r.Origin, r.Base, r.User, r.Session, r.Key, r.Window, r.Native, r.Workstation, r.Kind, r.Name, r.ID.String(), r.Grant, r.Path, r.MIME, r.Size, r.Nonce, r.Expires})
	return b
}

func validLinkPath(p string) bool {
	if len(p) < 2 || len(p) > 4096 || !utf8.ValidString(p) || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return false
	}
	if strings.HasPrefix(p, `\`) && !strings.HasPrefix(p, `\\`) {
		return false
	}
	p = strings.ReplaceAll(p, `\`, "/")
	if strings.HasPrefix(p, "//") {
		p = p[2:]
		if strings.Count(p, "/") < 2 {
			return false
		}
	} else if p[0] == '/' {
		p = p[1:]
	} else if len(p) > 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1:3] == ":/" {
		p = p[3:]
	} else {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// SaveAttachmentLink requires an independently authorized owner and live native session.
func (db *DB) SaveAttachmentLink(ctx context.Context, s LinkSession, o LinkOwner, r LinkReceipt, sig []byte) (Attachment, error) {
	if err := writeAllowed(ctx); err != nil {
		return Attachment{}, err
	}
	u, err := url.Parse(s.Origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || s.Origin != "https://"+u.Host {
		return Attachment{}, ErrLinkCapture
	}
	if s.User == "" || s.Session == "" || s.Native == "" || s.Window == "" {
		return Attachment{}, ErrLinkCapture
	}
	if r.Version != 1 || s != r.LinkSession || o != r.LinkOwner || o.ID == uuid.Nil || o.Kind == "" || validateAttachmentOwnerName(o.Name) != nil {
		return Attachment{}, ErrLinkCapture
	}
	if !validLinkPath(r.Path) || r.Size < 0 || len(r.MIME) > 255 || strings.IndexFunc(r.MIME, unicode.IsControl) >= 0 || r.Nonce == "" {
		return Attachment{}, ErrLinkCapture
	}
	for _, v := range []string{s.Workstation, r.Grant, s.Base} {
		id, e := uuid.Parse(v)
		if e != nil || id == uuid.Nil || id.String() != v {
			return Attachment{}, ErrLinkCapture
		}
	}
	var saved *Attachment
	err = db.WithTxScope(ctx, func(ctx context.Context) error {
		// Serialize verification against revocation. Consume and insert in the same scope.
		var pub string
		var keyExpires int64
		if err := db.QueryRow(ctx, `UPDATE _link_keys SET pub=pub
 WHERE key_id=$1 AND principal=$2 AND EXISTS(SELECT 1 FROM _link_base WHERE singleton=1 AND identity_id=$3)
 RETURNING pub,expires`, s.Key, s.User, s.Base).Scan(&pub, &keyExpires); err != nil {
			return ErrLinkCapture
		}
		key, e := hex.DecodeString(pub)
		if e != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, r.SigningBytes(), sig) {
			return ErrLinkCapture
		}
		tag, e := db.Exec(ctx, `UPDATE _link_windows SET nonce='' WHERE key_id=$1 AND window_id=$2 AND session_id=$3 AND nonce=$4 AND expires=$5`, s.Key, s.Window, s.Native, s.nonceDigest(r.Nonce), r.Expires)
		if e != nil {
			return e
		}
		now := time.Now().UTC()
		if tag.RowsAffected != 1 || keyExpires <= now.Unix() || r.Expires <= now.Unix() || r.Expires > now.Unix()+300 {
			return ErrLinkCapture
		}
		id := uuid.New()
		d := db.dialect
		_, e = db.Exec(ctx, `INSERT INTO _attachments(id,owner_kind,owner_name,owner_id,filename,mime_type,size_bytes,uploaded_by,loc,link_path,link_origin,link_grant_id,link_captured_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'link',$9,$10,$11,$12)`, idArg(d, id), o.Kind, o.Name, idArg(d, o.ID), SanitizeAttachmentName(r.Path), r.MIME, r.Size, s.User, r.Path, s.Workstation, r.Grant, now)
		if e != nil {
			return e
		}
		saved, e = db.GetAttachment(ctx, id)
		return e
	})
	if err != nil {
		return Attachment{}, err
	}
	return *saved, nil
}
