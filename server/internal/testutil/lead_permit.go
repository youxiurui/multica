package testutil

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"github.com/golang-jwt/jwt/v5"

	"github.com/multica-ai/multica/server/internal/projectpermit"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// PermitLead provisions a local device for a workbench fixture and signs the current binding.
func (f *Fixture) PermitLead(t *testing.T, chat string) string {
	t.Helper()
	q := db.New(f.Pool)
	cs, e := q.GetChatSession(t.Context(), util.MustParseUUID(chat))
	if e != nil || !cs.IsProjectMain {
		t.Fatal("main session required", e)
	}
	if !cs.RuntimeID.Valid {
		f.Exec(t, `UPDATE chat_session SET runtime_id=(SELECT runtime_id FROM agent WHERE id=agent_id) WHERE id=$1`, chat)
		cs, e = q.GetChatSession(t.Context(), cs.ID)
		if e != nil {
			t.Fatal(e)
		}
	}
	device := cs.RuntimeID.String()
	f.Exec(t, `UPDATE agent_runtime SET runtime_mode='local',daemon_id=$1,owner_id=$2,last_seen_at=now() WHERE id=$3`, device, cs.CreatorID, cs.RuntimeID)
	if len(cs.ProjectBinding) == 0 {
		f.Insert(t, "project_resource", Cols{"workspace_id": cs.WorkspaceID, "project_id": cs.ProjectID, "resource_type": "local_directory", "label": "fixture", "resource_ref": `{"daemon_id":"` + device + `","local_path":"/fixture/` + device + `"}`})
		cs, e = q.PinChatProjectBinding(t.Context(), db.PinChatProjectBindingParams{SessionID: cs.ID, WorkspaceID: cs.WorkspaceID})
		if e != nil {
			t.Fatal(e)
		}
	}
	var p projectpermit.Permit
	if json.Unmarshal(cs.ProjectBinding, &p) != nil || p.LeadBinding == "" {
		t.Fatal("missing lead binding")
	}
	pub, key, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	t.Setenv("MULTICA_PROJECT_PERMIT_DIR", dir)
	t.Setenv("MULTICA_PROJECT_PERMIT_PUBLIC_KEY", base64.StdEncoding.EncodeToString(pub))
	p.RegisteredClaims = jwt.RegisteredClaims{Issuer: "multica-admin", Audience: jwt.ClaimStrings{"multica-project-execution"}, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}
	raw, e := jwt.NewWithClaims(jwt.SigningMethodEdDSA, p).SignedString(key)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, chat+".jwt"), []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	return device
}
