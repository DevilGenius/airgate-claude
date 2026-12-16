package gateway

import (
	"context"
	"encoding/json/v2"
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

type messagesSink struct {
	checkpoints []execution.Snapshot
	strings.Builder
}

func (s *messagesSink) Checkpoint(_ context.Context, snapshot execution.Snapshot) error {
	s.checkpoints = append(s.checkpoints, snapshot.Clone())
	return nil
}

func (s *messagesSink) Emit(_ context.Context, output protocol.Output) error {
	_, err := s.Write(output.Native.Data)
	return err
}

func TestExecutionTemplateAccountTypes(t *testing.T) {
	g := &AnthropicGateway{}
	d, err := g.Describe(t.Context())
	if err != nil || len(d.Templates) != 2 {
		t.Fatal(d.Templates, err)
	}
	want := map[string]string{"api_key": "apikey", "oauth": "oauth"}
	for _, tpl := range d.Templates {
		if want[tpl.ID] != tpl.AccountType || tpl.AccountType == "" {
			t.Fatalf("unexpected template %q for %q", tpl.ID, tpl.AccountType)
		}
		delete(want, tpl.ID)
	}
	req := execution.Request{
		Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"},
		Account:   execution.Account{Platform: "claude", Type: "session_key"},
		Model:     "model", Deadline: time.Now().Add(time.Minute), Input: protocol.Input{Native: &protocol.RawRequest{}},
	}
	result, err := g.Execute(t.Context(), req, &messagesSink{})
	if err != nil || result.Evidence != execution.NotSent || result.Failure == nil || result.Failure.Class != execution.Unsupported {
		t.Fatal(result, err)
	}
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
			_ = json.UnmarshalRead(r.Body, &body)
			if body["model"] != "mapped" {
				t.Error(body)
			}
			tools, _ := body["tools"].([]any)
			if len(tools) != 1 {
				t.Errorf("missing tools: %v", body)
				return
			}
			tool, _ := tools[0].(map[string]any)
			schema, _ := tool["input_schema"].(map[string]any)
			if tool["strict"] != true || schema["additionalProperties"] != false {
				t.Errorf("lost strict schema: %v", tool)
			}
			_, _ = io.WriteString(w, `{"type":"message","model":"mapped","content":[],"usage":{"input_tokens":5,"output_tokens":3,"cache_read_input_tokens":2,"cache_creation_input_tokens":4,"cache_creation":{"ephemeral_1h_input_tokens":4,"ephemeral_5m_input_tokens":0}}}`)
		}))
		g := &AnthropicGateway{logger: slog.Default(), stdPool: NewStandardTransportPool(), fpPool: NewFingerprintTransportPool()}
		g.tokenMgr = newTokenManager(g, g.logger)
		d, err := g.Describe(context.Background())
		if err != nil || d.Validate() != nil {
			t.Fatal(d, err)
		}
		for _, template := range d.Templates {
			caps := template.Interfaces[0].Capabilities
			if err := caps.Supports(protocol.Requirements{Features: []string{"tools", "strict_tools"}}); err != nil {
				t.Fatal(template.ID, err)
			}
		}
		req := execution.Request{Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"}, Account: execution.Account{ID: "1", Platform: "claude", Type: accountType, Credentials: map[string]string{"api_key": "key", "access_token": "access", "base_url": server.URL}}, Model: "mapped", Deadline: time.Now().Add(time.Minute), Input: protocol.Input{Native: &protocol.RawRequest{Body: []byte(`{"model":"original","max_tokens":10,"messages":[],"tools":[{"name":"read","strict":true,"input_schema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}}]}`)}}}
		result, err := g.Execute(context.Background(), req, &messagesSink{})
		server.Close()
		g.stdPool.Close()
		g.fpPool.Close()
		if err != nil || result.Status != execution.Completed || result.Usage == nil || calls != 1 {
			t.Fatal(result, err, calls)
		}
		if result.Timing.FirstEventMs <= 0 || result.Timing.WSDialMs != 0 || result.Timing.FirstTokenMs != 0 {
			t.Fatal(result.Timing)
		}
		if *result.Usage.CacheTTLSeconds != 3600 || result.Usage.Items[0].Dimensions["input"] != "5" {
			t.Fatal(result.Usage)
		}
	}
}

func TestNativeMessagesCredentialFailure(t *testing.T) {
	g := &AnthropicGateway{logger: slog.Default(), stdPool: NewStandardTransportPool(), fpPool: NewFingerprintTransportPool()}
	defer g.stdPool.Close()
	defer g.fpPool.Close()
	g.tokenMgr = newTokenManager(g, g.logger)
	for _, code := range []int{401, 403, 429, 503} {
		const body = `{"type":"error","error":{"type":"api_error","message":"provider detail"}}`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}))
		req := execution.Request{Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"}, Account: execution.Account{ID: "1", Platform: "claude", Type: "apikey", Credentials: map[string]string{"api_key": "key", "base_url": server.URL}}, Model: "mapped", Deadline: time.Now().Add(time.Minute), Input: protocol.Input{Native: &protocol.RawRequest{Body: []byte(`{"model":"original","messages":[],"max_tokens":10}`)}}}
		result, err := g.Execute(t.Context(), req, &messagesSink{})
		server.Close()
		if err != nil || result.Validate() != nil || string(result.UpstreamErrorBody()) != body || result.Failure == nil || result.Failure.HTTPStatus != code || (code == 429 && result.Failure.RetryAfter != 7*time.Second) {
			t.Fatal(code, result.Failure, err)
		}
	}
}

func TestNativeMessagesFailurePolicy(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   execution.FailureClass
	}{
		{400, `{"error":{"message":"account has been suspended"}}`, execution.AccountDisabled},
		{400, `{"error":{"message":"feature disabled"}}`, execution.InvalidRequest},
		{0, `{"type":"error","error":{"type":"invalid_request_error"}}`, execution.InvalidRequest},
		{0, `{"type":"error","error":{"type":"rate_limit_error"}}`, execution.RateLimited},
	} {
		var r execution.Result
		if tc.status > 0 {
			r = execution.HTTPFailure(tc.status, nil)
		}
		r = classifyMessagesFailure(r.WithUpstreamError([]byte(tc.body)))
		if r.Validate() != nil || r.Failure.Class != tc.want || tc.status == 0 && r.Evidence != execution.PossiblyExecuted {
			t.Fatalf("%s %+v", tc.body, r.Failure)
		}
	}
}

func TestNativeMessagesProviderErrorIsNotOutput(t *testing.T) {
	const problem = `{"type":"error","error":{"type":"api_error","message":"provider detail"}}`
	for _, stream := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "event: error\ndata: "+problem+"\n\n")
				return
			}
			_, _ = io.WriteString(w, problem)
		}))
		g := &AnthropicGateway{logger: slog.Default(), stdPool: NewStandardTransportPool(), fpPool: NewFingerprintTransportPool()}
		data, _ := json.Marshal(map[string]any{"messages": []any{}, "max_tokens": 10, "stream": stream})
		req := execution.Request{Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"}, Account: execution.Account{ID: "1", Platform: "claude", Type: "apikey", Credentials: map[string]string{"api_key": "key", "base_url": server.URL}}, Model: "mapped", Deadline: time.Now().Add(time.Minute), Input: protocol.Input{Native: &protocol.RawRequest{Body: data}}}
		sink := new(messagesSink)
		result, err := g.Execute(t.Context(), req, sink)
		server.Close()
		g.stdPool.Close()
		g.fpPool.Close()
		if err == nil || result.Validate() != nil || result.Evidence != execution.PossiblyExecuted || string(result.UpstreamErrorBody()) != problem || sink.Len() != 0 {
			t.Fatalf("stream=%t: result=%+v err=%v output=%q", stream, result, err, sink.String())
		}
	}
}

func TestNativeMessagesStreamRetainsUsageOnDisconnect(t *testing.T) {
	for _, stop := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"type":"message_start","message":{"usage":{"input_tokens":5,"output_tokens":0,"cache_read_input_tokens":2,"cache_creation_input_tokens":0}}}`+"\r\n\r\n")
			_, _ = io.WriteString(w, `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`+"\n\n")
			_, _ = io.WriteString(w, `data: {"type":"message_delta","usage":{"output_tokens":7}}`+"\n\n")
			if stop {
				_, _ = io.WriteString(w, `data: {"type":"message_stop"}`+"\n\n")
			}
		}))
		g := &AnthropicGateway{logger: slog.Default(), stdPool: NewStandardTransportPool(), fpPool: NewFingerprintTransportPool()}
		req := execution.Request{Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"}, Account: execution.Account{ID: "1", Platform: "claude", Type: "apikey", Credentials: map[string]string{"api_key": "key", "base_url": server.URL}}, Model: "mapped", Deadline: time.Now().Add(time.Minute), Input: protocol.Input{Native: &protocol.RawRequest{Body: []byte(`{"stream":true,"max_tokens":10,"messages":[]}`)}}}
		sink := new(messagesSink)
		result, err := g.Execute(t.Context(), req, sink)
		server.Close()
		g.stdPool.Close()
		g.fpPool.Close()
		if len(sink.checkpoints) < 2 || sink.checkpoints[1].Usage.Complete || sink.checkpoints[1].Usage.Items[0].Dimensions["output"] != "7" || sink.checkpoints[len(sink.checkpoints)-1].Completed != stop {
			t.Fatal("lost cumulative measurement or premature completion", sink.checkpoints)
		}
		if result.Timing.FirstEventMs <= 0 || result.Timing.FirstTokenMs < result.Timing.FirstEventMs || result.Timing.WSDialMs != 0 {
			t.Fatal(stop, result.Timing)
		}
		if (err == nil) != stop || result.Usage == nil || result.Usage.Complete != stop || result.Usage.Items[0].Dimensions["output"] != "7" {
			t.Fatalf("stop=%t usage=%+v err=%v", stop, result.Usage, err)
		}
	}
}

func TestMissingMessagesCountersPreserveKnownUsage(t *testing.T) {
	var usage messagesUsage
	if m, err := usage.measure(); err != nil || m != nil {
		t.Fatal(m, err)
	}
	if _, err := usage.observe([]byte(`{"usage":{"output_tokens":9,"cache_creation":{"ephemeral_1h_input_tokens":17}}}`)); err != nil {
		t.Fatal(err)
	}
	m, err := usage.measure()
	if err != nil || m == nil || m.Complete || *m.CacheTTLSeconds != 3600 || m.Items[0].Dimensions["output"] != "9" || m.Items[0].Dimensions["cache_write"] != "17" || len(m.Items[0].Dimensions) != 2 {
		t.Fatal(m, err)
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
