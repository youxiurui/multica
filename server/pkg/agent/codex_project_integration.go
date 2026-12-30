//go:build agentintegration && linux

package agent

import (
	"net/http"
	"net/url"
)

// Redirect only in the tagged smoke harness. Never use ambient credentials.
type fixtureTransport struct{ endpoint string }

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	u, err := url.Parse(f.endpoint)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || r.URL.String() != "https://api.openai.com/v1/responses" {
		return nil, errProjectModel
	}
	out := r.Clone(r.Context())
	u.Path = "/responses"
	out.URL = u
	out.Host = u.Host
	return (&http.Transport{DisableKeepAlives: true}).RoundTrip(out)
}
func fixtureModel(endpoint string) *projectModel {
	return &projectModel{key: func() string { return "synthetic-project-key" }, transport: fixtureTransport{endpoint}}
}

func LoopbackProjectModel(endpoint string) *ProjectModel { return fixtureModel(endpoint) }
