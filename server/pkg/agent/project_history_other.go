//go:build !linux

package agent

func projectDirectoryIdentity(string) (string, error) { return "", errHistory }
