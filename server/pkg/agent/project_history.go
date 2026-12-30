package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

const rolloutLimit = 64 << 20

var errHistory = errors.New("project history unavailable or changed")

// ProjectHistory is local to one device. Only the digest crosses the wire.
type ProjectHistory struct {
	Store, Root, Device, Workspace, User, Runtime, Agent, Project, Chat, Thread, Digest string
}

func (h ProjectHistory) key(thread string, raw []byte) (string, error) {
	if _, err := uuid.Parse(thread); err != nil || len(thread) != 36 {
		return "", errHistory
	}
	if len(raw) == 0 || len(raw) > rolloutLimit {
		return "", errHistory
	}
	line, _, _ := bytes.Cut(raw, []byte("\n"))
	var meta struct {
		Type    string
		Payload struct{ ID, Cwd string }
	}
	if json.Unmarshal(line, &meta) != nil || meta.Type != "session_meta" || meta.Payload.ID != thread || meta.Payload.Cwd != h.Root {
		return "", errHistory
	}
	identity, err := projectDirectoryIdentity(h.Root)
	if err != nil {
		return "", err
	}
	binding := []string{identity, h.Device, h.Workspace, h.User, h.Runtime, h.Agent, h.Project, h.Chat, h.Root, thread}
	for _, v := range binding {
		if v == "" {
			return "", errHistory
		}
	}
	encoded, _ := json.Marshal(binding)
	hash := sha256.New()
	hash.Write(encoded)
	hash.Write(raw)
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func (h ProjectHistory) open() (*os.Root, error) {
	if !filepath.IsAbs(h.Store) || !filepath.IsAbs(h.Root) || h.Store == h.Root || strings.HasPrefix(h.Store, h.Root+string(os.PathSeparator)) {
		return nil, errHistory
	}
	if err := os.Mkdir(h.Store, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(h.Store)
	if err != nil || real != h.Store {
		return nil, errHistory
	}
	r, err := os.OpenRoot(h.Store)
	if err != nil {
		return nil, err
	}
	info, err := r.Stat(".")
	if err != nil || info.Mode().Perm() != 0700 {
		r.Close()
		return nil, errHistory
	}
	return r, nil
}

func (h ProjectHistory) Save(thread string, raw []byte) (string, error) {
	if h.Thread != "" && h.Thread != thread {
		return "", errHistory
	}
	digest, err := h.key(thread, raw)
	if err != nil {
		return "", err
	}
	r, err := h.open()
	if err != nil {
		return "", err
	}
	defer r.Close()
	tmp := uuid.NewString()
	f, err := r.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer r.Remove(tmp)
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", err
	}
	if err = r.Rename(tmp, digest); err != nil {
		return "", err
	}
	return digest, nil
}

func (h ProjectHistory) Load() ([]byte, error) {
	if h.Thread == "" && h.Digest == "" {
		return nil, nil
	}
	if len(h.Digest) != 64 || h.Thread == "" {
		return nil, errHistory
	}
	if _, err := hex.DecodeString(h.Digest); err != nil {
		return nil, errHistory
	}
	r, err := h.open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	info, err := r.Lstat(h.Digest)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errHistory
	}
	f, err := r.Open(h.Digest)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, errHistory
	}
	raw, err := io.ReadAll(io.LimitReader(f, rolloutLimit+1))
	if err != nil {
		return nil, err
	}
	key, err := h.key(h.Thread, raw)
	if err != nil || key != h.Digest {
		return nil, errHistory
	}
	return raw, nil
}

func (h ProjectHistory) restore(home string) error {
	raw, err := h.Load()
	if err != nil || len(raw) == 0 {
		return err
	}
	// Codex indexes the native rollout by its timestamp and thread suffix.
	var meta struct{ Payload struct{ Timestamp string } }
	line, _, _ := bytes.Cut(raw, []byte("\n"))
	if json.Unmarshal(line, &meta) != nil {
		return errHistory
	}
	ts, err := time.Parse(time.RFC3339Nano, meta.Payload.Timestamp)
	if err != nil {
		return errHistory
	}
	dir := filepath.Join(home, "sessions", ts.UTC().Format("2006/01/02"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "rollout-"+ts.UTC().Format("2006-01-02T15-04-05")+"-"+h.Thread+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

func (h ProjectHistory) capture(home, id string) (string, error) {
	files := findCodexSessionRollouts(filepath.Join(home, "sessions"), id)
	if len(files) != 1 {
		return "", errHistory
	}
	name := files[0]
	real, err := filepath.EvalSymlinks(name)
	if err != nil || real != name {
		return "", errHistory
	}
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errHistory
	}
	raw, err := io.ReadAll(io.LimitReader(f, rolloutLimit+1))
	if err != nil {
		return "", err
	}
	return h.Save(id, raw)
}
