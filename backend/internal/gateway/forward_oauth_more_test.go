package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestForwardCountTokensErrors(t *testing.T) {
	t.Run("upstream error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"type":"authentication_error","message":"bad key"}}`))
		}))
		defer server.Close()

		g := newTestGateway(t)
		outcome, err := g.forwardCountTokens(context.Background(), &providerRequest{
			Account: &sdk.Account{ID: 64, Type: "apikey", Credentials: map[string]string{"api_key": "bad", "base_url": server.URL}},
			Body:    []byte(`{}`),
		})
		if err != nil || outcome.Kind != sdk.OutcomeAccountDead || !strings.Contains(outcome.Reason, "authentication_error") {
			t.Fatalf("count_tokens error outcome/error = %#v/%v", outcome, err)
		}
	})

	t.Run("bad request URL", func(t *testing.T) {
		g := newTestGateway(t)
		outcome, err := g.forwardCountTokens(context.Background(), &providerRequest{
			Account: &sdk.Account{ID: 65, Type: "apikey", Credentials: map[string]string{"api_key": "sk", "base_url": "http://%zz"}},
			Body:    []byte(`{}`),
		})
		if err == nil || outcome.Kind != sdk.OutcomeUpstreamTransient {
			t.Fatalf("bad URL outcome/error = %#v/%v", outcome, err)
		}
	})
}
