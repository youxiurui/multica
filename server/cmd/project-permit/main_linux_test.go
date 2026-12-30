package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/projectpermit"
)

func TestPublishSingleChat(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MULTICA_PROJECT_PERMIT_DIR", dir)
	pub, priv, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	der, e := x509.MarshalPKCS8PrivateKey(priv)
	if e != nil {
		t.Fatal(e)
	}
	key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	user := uuid.NewString()
	p := projectpermit.Permit{Workspace: uuid.NewString(), Chat: uuid.NewString(), Creator: user, DeviceOwner: user, Runtime: uuid.NewString(), Project: uuid.NewString(), Resource: uuid.NewString(), Agent: uuid.NewString(), Path: "/fixture", Daemon: "fixture", Mode: "in_place", MountIdentity: "fixture"}
	t.Setenv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY", "")
	if publish(p, time.Minute, bytes.NewReader(key)) == nil {
		t.Fatal("accepted unconfigured signer")
	}
	t.Setenv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY", base64.StdEncoding.EncodeToString(pub))
	if e := publish(p, time.Minute, bytes.NewReader(key)); e != nil {
		t.Fatal(e)
	}
	got, e := projectpermit.Load(p.Chat)
	if e != nil || got.MountIdentity != p.MountIdentity || len(got.ReadFiles)+len(got.AppendFiles)+len(got.Chats) != 0 {
		t.Fatal("wrong scope", e)
	}
	path := filepath.Join(dir, p.Chat+".jwt")
	if st, e := os.Stat(path); e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("unsafe publication", e)
	}
	other := uuid.NewString()
	if e := os.Link(path, filepath.Join(dir, other+".jwt")); e != nil {
		t.Fatal(e)
	}
	if _, e := projectpermit.Load(other); e == nil {
		t.Fatal("accepted another chat")
	}
}
