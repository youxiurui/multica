//go:build !linux

package agent

func defaultProjectProvider(string) (string, string, error) { return "", "", nil }

func globalResponsesEndpoint(string) (string, error) { return "", errProjectModel }
func systemdResponsesKey(string) (string, error)     { return "", errProjectModel }
