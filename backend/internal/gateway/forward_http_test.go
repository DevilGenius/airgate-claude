package gateway

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
	"github.com/tidwall/gjson"
)

func TestForwardCountTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != "/v1/messages/count_tokens?beta=true" {
			t.Fatalf("upstream path = %q", r.URL.String())
		}
		if got := r.Header.Get("anthropic-beta"); !strings.Contains(got, BetaTokenCounting) {
			t.Fatalf("count tokens beta = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"input_tokens":123}`))
	}))
	defer server.Close()

	g := newTestGateway(t)
	rec := httptest.NewRecorder()
	outcome, err := g.forwardCountTokens(context.Background(), &providerRequest{
		Account: &sdk.Account{ID: 31, Type: "apikey", Credentials: map[string]string{"api_key": "sk", "base_url": server.URL}},
		Body:    []byte(`{"model":"claude-opus-4-8"}`),
		Writer:  rec,
	})
	if err != nil {
		t.Fatalf("forwardCountTokens returned error: %v", err)
	}
	if outcome.Kind != sdk.OutcomeSuccess || outcome.Upstream.StatusCode != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"input_tokens":123}` {
		t.Fatalf("count tokens outcome/body = %#v/%q", outcome, rec.Body.String())
	}
}

func TestValidateAccount(t *testing.T) {
	g := newTestGateway(t)
	if err := g.ValidateAccount(context.Background(), map[string]string{}); err == nil {
		t.Fatalf("missing credentials should fail")
	}
	if err := g.ValidateAccount(context.Background(), map[string]string{"access_token": "tok"}); err != nil {
		t.Fatalf("access token validation should be local: %v", err)
	}
	if err := g.ValidateAccount(context.Background(), map[string]string{"session_key": "sk"}); err == nil {
		t.Fatal("session key alone must not validate as an execution credential")
	}

	tests := []struct {
		name    string
		status  int
		wantErr bool
	}{
		{"ok", 200, false},
		{"unauthorized", 401, true},
		{"server error", 500, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/models" {
					t.Fatalf("validate path = %q", r.URL.Path)
				}
				if r.Header.Get("x-api-key") != "sk" {
					t.Fatalf("x-api-key = %q", r.Header.Get("x-api-key"))
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()

			err := g.ValidateAccount(context.Background(), map[string]string{"api_key": "sk", "base_url": server.URL})
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateAccount error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestHandleRequestValidationBranches(t *testing.T) {
	g := &AnthropicGateway{logger: testLogger()}

	cases := []struct {
		name   string
		path   string
		body   []byte
		status int
	}{
		{"unknown", "missing", nil, http.StatusNotFound},
		{"oauth exchange invalid json", "oauth/exchange", []byte(`{`), http.StatusBadRequest},
		{"oauth exchange invalid callback", "oauth/exchange", []byte(`{"callback_url":"://bad"}`), http.StatusBadRequest},
		{"oauth exchange missing code", "oauth/exchange", []byte(`{"callback_url":"https://platform.claude.com/oauth/code/callback?state=s"}`), http.StatusBadRequest},
		{"oauth refresh missing token", "oauth/refresh", []byte(`{}`), http.StatusBadRequest},
		{"usage accounts invalid body", "usage/accounts", []byte(`{}`), http.StatusBadRequest},
		{"cookie auth missing session", "console/cookie-auth", []byte(`{}`), http.StatusBadRequest},
		{"batch cookie auth missing sessions", "console/batch-cookie-auth", []byte(`{}`), http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, _, _, err := g.HandleRequest(context.Background(), "", tc.path, "", nil, tc.body)
			if err != nil {
				t.Fatalf("HandleRequest returned plugin error: %v", err)
			}
			if status != tc.status {
				t.Fatalf("status = %d, want %d", status, tc.status)
			}
		})
	}

	status, _, body, err := g.HandleRequest(context.Background(), "", "usage/accounts", "", nil, []byte(`[{"id":1,"credentials":{}}]`))
	if err != nil || status != http.StatusOK {
		t.Fatalf("usage/accounts empty-token status/error = %d/%v", status, err)
	}
	var usageResp accountUsageAccountsResponse
	if err := json.Unmarshal(body, &usageResp); err != nil {
		t.Fatalf("usage response JSON error: %v", err)
	}
	if len(usageResp.Accounts) != 0 || len(usageResp.Errors) != 0 {
		t.Fatalf("empty-token usage response = %#v", usageResp)
	}

	status, _, body, err = g.HandleRequest(context.Background(), "", "oauth/start", "", nil, nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("oauth/start status/error = %d/%v body=%s", status, err, body)
	}
	if !gjson.GetBytes(body, "authorize_url").Exists() || !gjson.GetBytes(body, "state").Exists() {
		t.Fatalf("oauth/start body = %s", body)
	}
}
