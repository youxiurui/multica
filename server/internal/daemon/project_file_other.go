//go:build !linux

package daemon

import "github.com/multica-ai/multica/server/internal/projectpermit"

func approvedFile(string, string, func(string) bool) (string, error) {
	return "", projectpermit.ErrDenied
}
