// Command project-permit runs in the trusted administrator's mount namespace.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/projectpermit"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func main() {
	chat := flag.String("chat", "", "original chat UUID")
	root := flag.String("root", "", "expected isolated mount root")
	device := flag.String("device", "", "expected daemon ID")
	approve := flag.String("approve", "", "reviewed binding digest; omit for inspection")
	ttl := flag.Duration("ttl", time.Hour, "permit lifetime")
	flag.Parse()
	if err := run(*chat, *root, *device, *approve, *ttl); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(chat, root, device, approve string, ttl time.Duration) error {
	id, e := util.ParseUUID(chat)
	if e != nil || id.String() != chat || device == "" || !filepath.IsAbs(root) || root == "/" || filepath.Clean(root) != root || ttl < time.Second || os.Getenv("DATABASE_URL") == "" {
		return errors.New("require DATABASE_URL, -chat, -root, -device and positive lifetime")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, e := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if e != nil {
		return errors.New("database connection failed")
	}
	defer conn.Close(ctx)
	q := db.New(conn)
	cs, e := q.GetChatSession(ctx, id)
	if e != nil || cs.Status != "active" || !cs.ProjectID.Valid || !cs.CreatorID.Valid {
		return errors.New("active project chat required")
	}
	d, e := service.ResolveChatDirectory(ctx, q, cs)
	if e != nil || d.Mode != "in_place" || d.DeviceOwner != cs.CreatorID || d.Path != root || d.Daemon != device {
		return errors.New("device, owner or directory unavailable or changed")
	}
	f, e := os.Open(root)
	if e != nil {
		return errors.New("cannot open expected mount")
	}
	defer f.Close()
	identity, e := agent.ProjectMountIdentity(f)
	if e != nil {
		return e
	}
	mount, e := agent.OpenProjectMount(root, identity)
	if e != nil {
		return e
	}
	defer mount.Close()
	p := projectpermit.Permit{LeadBinding: d.LeadBinding, Workspace: cs.WorkspaceID.String(), Chat: chat, Creator: cs.CreatorID.String(), DeviceOwner: d.DeviceOwner.String(), Agent: d.Agent.String(), Runtime: d.Runtime.String(), Project: d.Project.String(), Resource: d.Resource.String(), Daemon: device, Path: root, Mode: d.Mode, MountIdentity: identity}
	body, e := json.Marshal(p)
	if e != nil {
		return e
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(append(body, ttl.String()...)))
	if approve == "" {
		fmt.Printf("%s\nlifetime %s\napproval digest %s\n", body, ttl, digest)
		return nil
	}
	if approve != digest {
		return errors.New("binding or lifetime changed; inspect again")
	}
	return publish(p, ttl, os.Stdin)
}

func publish(p projectpermit.Permit, ttl time.Duration, input io.Reader) error {
	dir := os.Getenv("MULTICA_PROJECT_PERMIT_DIR")
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() || !filepath.IsAbs(dir) || info.Mode().Perm()&0022 != 0 {
		return errors.New("trusted administrator permit directory required")
	}
	data, e := io.ReadAll(io.LimitReader(input, 4096))
	block, _ := pem.Decode(data)
	if e != nil || block == nil || block.Type != "PRIVATE KEY" {
		return errors.New("provide PKCS8 Ed25519 PEM on stdin")
	}
	k, e := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := k.(ed25519.PrivateKey)
	if e != nil || !ok || base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) != os.Getenv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY") {
		return errors.New("signer does not match configured public key")
	}
	p.RegisteredClaims = jwt.RegisteredClaims{Issuer: "multica-admin", Audience: jwt.ClaimStrings{"multica-project-execution"}, ExpiresAt: jwt.NewNumericDate(time.Now().Add(ttl))}
	raw, e := jwt.NewWithClaims(jwt.SigningMethodEdDSA, p).SignedString(key)
	if e != nil {
		return errors.New("signing failed")
	}
	f, e := os.CreateTemp(dir, ".permit-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.WriteString(raw)
	closeErr := f.Close()
	if e != nil || closeErr != nil {
		return errors.New("permit write failed")
	}
	return os.Rename(f.Name(), filepath.Join(dir, p.Chat+".jwt"))
}
