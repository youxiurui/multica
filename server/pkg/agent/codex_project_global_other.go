//go:build !linux

package agent

func globalResponsesEndpoint(string) (string, error) { return "", errProjectModel }
