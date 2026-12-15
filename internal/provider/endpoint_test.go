package provider

import "testing"

func TestEndpointProblem(t *testing.T) {
	ok := []string{
		"https://api.kividb.io",
		"https://api.kividb.io/",
		"HTTPS://example.com:8443",
		"http://localhost:3000",
		"http://127.0.0.1:3000",
		"http://[::1]:3000",
	}
	for _, e := range ok {
		if msg := endpointProblem(e); msg != "" {
			t.Errorf("%s: want accepted, got %q", e, msg)
		}
	}
	bad := []string{
		"http://api.kividb.io",
		"http://10.0.0.5:3000",
		"http://localhost.evil.example",
		"ftp://api.kividb.io",
		"api.kividb.io",
		"",
	}
	for _, e := range bad {
		if msg := endpointProblem(e); msg == "" {
			t.Errorf("%q: want refused, got accepted", e)
		}
	}
}
