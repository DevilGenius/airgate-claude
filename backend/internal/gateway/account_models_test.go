package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAccountModelsQueriesClaudeWithAPIKey(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/custom/v1/models" || r.Header.Get("x-api-key") != "test-key" || r.Header.Get("anthropic-version") != DefaultAnthropicVersion || r.Header.Get("Authorization") != "" {
			t.Error("incorrect Claude models request")
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"local-custom","display_name":"Local Model"}]}`))
	}))
	defer upstream.Close()
	status, _, payload, err := new(AnthropicGateway).HandleRequest(t.Context(), "POST", "accounts/models", "", nil, []byte(`{"api_key":"test-key","base_url":"`+upstream.URL+`/custom/v1/"}`))
	if err != nil || status != 200 || string(payload) != `[{"id":"local-custom","name":"Local Model"}]` {
		t.Fatalf("status=%d models=%s error=%v", status, payload, err)
	}
}
