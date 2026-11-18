package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

type messagesSink struct{ strings.Builder }

func (s *messagesSink) Emit(_ context.Context, output protocol.Output) error {
	_, err := s.Write(output.Native.Data)
	return err
}

func TestNativeMessagesAPIKeyAndOAuthSingleSend(t *testing.T) {
	for _, accountType := range []string{"apikey", "oauth"} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.URL.Path != "/v1/messages" {
				t.Error(r.URL)
			}
			if accountType == "apikey" && r.Header.Get("X-Api-Key") != "key" {
				t.Error("missing API key")
			}
			if accountType == "oauth" && r.Header.Get("Authorization") != "Bearer access" {
				t.Error("missing OAuth token")
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["model"] != "mapped" {
				t.Error(body)
			}
			_, _ = io.WriteString(w, `{"type":"message","model":"mapped","content":[],"usage":{"input_tokens":5,"output_tokens":3,"cache_read_input_tokens":2,"cache_creation_input_tokens":4,"cache_creation":{"ephemeral_1h_input_tokens":4,"ephemeral_5m_input_tokens":0}}}`)
		}))
		g := &AnthropicGateway{logger: slog.Default(), stdPool: NewStandardTransportPool(), fpPool: NewFingerprintTransportPool()}
		g.tokenMgr = newTokenManager(g, g.logger)
		d, err := g.Describe(context.Background())
		if err != nil || d.Validate() != nil {
			t.Fatal(d, err)
		}
		req := execution.Request{Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"}, Account: execution.Account{ID: "1", Platform: "claude", Type: accountType, Credentials: map[string]string{"api_key": "key", "access_token": "access"}}, Endpoint: server.URL, Model: "mapped", Deadline: time.Now().Add(time.Minute), Input: protocol.Input{Native: &protocol.RawRequest{Body: []byte(`{"model":"original","max_tokens":10,"messages":[]}`)}}}
		result, err := g.Execute(context.Background(), req, &messagesSink{})
		server.Close()
		g.stdPool.Close()
		g.fpPool.Close()
		if err != nil || result.Status != execution.Completed || result.Usage == nil || calls != 1 {
			t.Fatal(result, err, calls)
		}
		if *result.Usage.CacheTTLSeconds != 3600 || result.Usage.Items[0].Dimensions["input"] != "5" {
			t.Fatal(result.Usage)
		}
	}
}

func TestMessagesStreamingUsageMergesCumulativeCounters(t *testing.T) {
	u := messagesUsage{}
	for _, event := range []string{`{"type":"message_start","message":{"type":"message","usage":{"input_tokens":5,"output_tokens":0,"cache_read_input_tokens":2}}}`, `{"type":"message_delta","usage":{"output_tokens":7}}`, `{"type":"message_stop"}`} {
		if _, err := u.observe([]byte(event)); err != nil {
			t.Fatal(err)
		}
	}
	m, err := u.measure()
	if err != nil || m.Items[0].Dimensions["output"] != "7" || m.Items[0].Dimensions["cache_read"] != "2" {
		t.Fatal(m, err)
	}
}
