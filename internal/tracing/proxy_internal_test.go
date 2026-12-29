package tracing

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

const proxyURL = "http://proxy.test:3128"

// TestMain sets the proxy for every test, because Go reads the variable only once in a process. No
// request to this machine goes through it.
func TestMain(m *testing.M) {
	if err := os.Setenv("HTTPS_PROXY", proxyURL); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestTheProxyOfTheEnvironment(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://collector.test", nil)
	if got, err := proxy(r); err != nil || got == nil || got.String() != proxyURL {
		t.Errorf("the proxy is %v, %v", got, err)
	}
}
