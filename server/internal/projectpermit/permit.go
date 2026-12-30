// Package projectpermit verifies administrator-issued project bindings.
// The administrator owns the directory and publishes one signed file per
// chat by atomic rename. Remove the file on revocation. Never cache grants.
package projectpermit

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

type Permit struct {
	jwt.RegisteredClaims
	Fingerprint   string   `json:"-"`
	LeadBinding   string   `json:"lead_binding,omitempty"`
	MountIdentity string   `json:"mount_identity,omitempty"`
	ReadFiles     []string `json:"read_files,omitempty"`
	AppendFiles   []string `json:"append_files,omitempty"`
	// A single signed allowlist may be published at each named chat's path.
	// Each file remains independently revocable. Never allow wildcard chats.
	Chats       []string `json:"chat_ids,omitempty"`
	Workspace   string   `json:"workspace_id"`
	Chat        string   `json:"chat_id"`
	Creator     string   `json:"creator_id"`
	DeviceOwner string   `json:"device_owner_id"`
	Agent       string   `json:"agent_id"`
	Runtime     string   `json:"runtime_id"`
	Project     string   `json:"project_id"`
	Resource    string   `json:"resource_id"`
	Daemon      string   `json:"daemon_id"`
	Path        string   `json:"local_path"`
	Mode        string   `json:"execution_mode"`
}

var ErrExpired = errors.New("project execution permit expired")
var ErrDenied = errors.New("project execution permit unavailable")

func Load(chat string) (*Permit, error) {
	dir := os.Getenv("MULTICA_PROJECT_PERMIT_DIR")
	key, err := base64.StdEncoding.DecodeString(os.Getenv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY"))
	if err != nil || len(key) != ed25519.PublicKeySize || !filepath.IsAbs(dir) || uuid.Validate(chat) != nil || len(chat) != 36 {
		return nil, ErrDenied
	}
	raw, err := os.ReadFile(filepath.Join(dir, chat+".jwt"))
	if err != nil || len(raw) > 16384 {
		return nil, ErrDenied
	}
	p := new(Permit)
	token, err := jwt.ParseWithClaims(strings.TrimSpace(string(raw)), p, func(*jwt.Token) (any, error) { return ed25519.PublicKey(key), nil }, jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithExpirationRequired(), jwt.WithAudience("multica-project-execution"), jwt.WithIssuer("multica-admin"))
	if errors.Is(err, jwt.ErrTokenExpired) && p.includes(chat) && p.Issuer == "multica-admin" && slices.Contains(p.Audience, "multica-project-execution") {
		return nil, ErrExpired
	}
	if err != nil || !token.Valid || !p.includes(chat) || p.Creator != p.DeviceOwner || p.Mode != "in_place" || !strings.HasPrefix(p.Path, "/") || p.Path == "/" || filepath.Clean(p.Path) != p.Path || p.Daemon == "" {
		return nil, ErrDenied
	}
	for _, v := range []string{p.Workspace, p.Creator, p.Agent, p.Project, p.Resource, p.Runtime} {
		if uuid.Validate(v) != nil || len(v) != 36 {
			return nil, ErrDenied
		}
	}
	sum := sha256.Sum256([]byte(token.Raw))
	p.Fingerprint = hex.EncodeToString(sum[:])
	p.Chat = chat
	return p, nil
}

func (p *Permit) includes(chat string) bool {
	if p.Chat != "" {
		return len(p.Chats) == 0 && p.Chat == chat
	}
	return slices.Contains(p.Chats, chat)
}

// SignedPolicy is a deployment choice. A missing grant or a partially
// configured signing policy must never fall back to directory access.
func SignedPolicy() bool {
	_, dir := os.LookupEnv("MULTICA_PROJECT_PERMIT_DIR")
	_, key := os.LookupEnv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY")
	return dir || key
}

// DirectoryFingerprint ties the authenticated claim to the owner's existing
// local resource. It is a consistency check, never a bearer credential.
func (p Permit) DirectoryFingerprint() (string, error) {
	if p.Creator != p.DeviceOwner || p.Mode != "in_place" || p.Daemon == "" || !strings.HasPrefix(p.Path, "/") || p.Path == "/" || filepath.Clean(p.Path) != p.Path {
		return "", ErrDenied
	}
	for _, id := range []string{p.Workspace, p.Chat, p.Creator, p.Agent, p.Runtime, p.Project, p.Resource} {
		if uuid.Validate(id) != nil || len(id) != 36 {
			return "", ErrDenied
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", ErrDenied
	}
	sum := sha256.Sum256(raw)
	return "local:" + hex.EncodeToString(sum[:]), nil
}
