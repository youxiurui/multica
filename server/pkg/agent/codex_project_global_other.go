//go:build !linux

package agent

func globalResponsesEndpoint(string) (string, error) { return "", errProjectModel }
func systemdResponsesKey(string) (string, error)     { return "", errProjectModel }
