//go:build !linux

package agent

import "errors"

func checkProjectTree(string) error { return errors.New("unsupported project isolation platform") }

func (*codexProjectSession) checkTree(root string) error { return checkProjectTree(root) }
