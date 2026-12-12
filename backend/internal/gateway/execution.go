package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
	"github.com/tidwall/gjson"
)

const nativeMessagesScheme = generation.MessagesTokens

var _ execution.Executor = (*AnthropicGateway)(nil)

func (g *AnthropicGateway) Describe(context.Context) (execution.Description, error) {
	endpoint := execution.Endpoint{
		Interface:   protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"},
		BaseURLRule: execution.BaseURLRule{Default: defaultBaseURL, OptionalSuffix: "/v1"},
		HTTPPaths:   generation.HTTPPaths("messages"), MeterScheme: nativeMessagesScheme, MeterVersion: 1,
		Capabilities: protocol.Capabilities{Features: []string{"tools", "tool_choice", "parallel_tools", "strict_tools", "reasoning", "cache_control", "sampling", "image"}},
	}
	return execution.Description{ContractVersion: execution.ContractVersion, Templates: []execution.Template{
		{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{endpoint}},
		{ID: "oauth", AccountType: "oauth", Interfaces: []execution.Endpoint{endpoint}},
		{ID: "session_key", AccountType: "session_key", Interfaces: []execution.Endpoint{endpoint}},
	}, MeterSchemes: []metering.Scheme{generation.TokenMeter("messages")}}, nil
}

func nativeMessagesFailure(evidence execution.Evidence, class execution.FailureClass, message string) execution.Result {
	return execution.Result{Status: execution.Failed, Evidence: evidence, Failure: &execution.Failure{Class: class, Message: message}}
}

func (g *AnthropicGateway) Execute(ctx context.Context, req execution.Request, sink execution.Sink) (execution.Result, error) {
	if req.Account.Platform != "claude" || (req.Account.Type != "apikey" && req.Account.Type != "oauth" && req.Account.Type != "session_key") || req.Protocol != "messages" || req.Operation != "generate" || req.Transport != "http" || req.Input.Native == nil || req.Input.Semantic != nil || req.Continuation != nil || sink == nil || req.Model == "" || req.Deadline.IsZero() {
		return nativeMessagesFailure(execution.NotSent, execution.Unsupported, "native Messages interface required"), nil
	}
	ctx, cancel := context.WithDeadline(ctx, req.Deadline)
	defer cancel()
	var body map[string]json.RawMessage
	if len(req.Input.Native.Body) > 16<<20 || json.Unmarshal(req.Input.Native.Body, &body) != nil || body == nil {
		return nativeMessagesFailure(execution.NotSent, execution.InvalidRequest, "invalid native request"), nil
	}
	var stream bool
	if _, exists := body["speed"]; exists {
		return nativeMessagesFailure(execution.NotSent, execution.Unsupported, "speed tiers require a dedicated metering scheme"), nil
	}
	if raw, ok := body["stream"]; ok && json.Unmarshal(raw, &stream) != nil {
		return nativeMessagesFailure(execution.NotSent, execution.InvalidRequest, "invalid stream flag"), nil
	}
	var tools []struct {
		Type string `json:"type"`
	}
	if raw := body["tools"]; raw != nil {
		if err := json.Unmarshal(raw, &tools); err != nil {
			return nativeMessagesFailure(execution.NotSent, execution.InvalidRequest, "invalid tools"), nil
		}
		for _, tool := range tools {
			if tool.Type != "" && tool.Type != "custom" {
				return nativeMessagesFailure(execution.NotSent, execution.Unsupported, "server tools require separate metering"), nil
			}
		}
	}
	id, err := strconv.ParseInt(req.Account.ID, 10, 64)
	if err != nil || id <= 0 {
		return nativeMessagesFailure(execution.NotSent, execution.InvalidRequest, "invalid account"), nil
	}
	account := &sdk.Account{ID: id, Type: req.Account.Type, Credentials: maps.Clone(req.Account.Credentials), ProxyURL: req.Account.ProxyURL}
	headers := http.Header{}
	for _, key := range []string{"anthropic-beta", "anthropic-version"} {
		if value := req.Input.Native.Headers[key]; value != "" {
			headers.Set(key, value)
		}
	}
	if account.Type != "apikey" {
		if g.tokenMgr == nil {
			return nativeMessagesFailure(execution.NotSent, execution.Authentication, "OAuth manager unavailable"), nil
		}
		if strings.EqualFold(account.Credentials["claude_code_only"], "true") {
			return nativeMessagesFailure(execution.NotSent, execution.Unsupported, "Claude Code identity validation not available in native ingress"), nil
		}
		previous := maps.Clone(account.Credentials)
		updated, err := g.tokenMgr.ensureValidToken(ctx, account)
		if err != nil {
			return nativeMessagesFailure(execution.NotSent, execution.Authentication, "OAuth refresh failed"), nil
		}
		if len(updated) > 0 {
			if err := sdk.PersistCredentials(ctx, g.ctx, id, previous, account.Credentials); err != nil {
				return nativeMessagesFailure(execution.NotSent, execution.Authentication, "OAuth persistence failed"), nil
			}
		}
		if account.Credentials["access_token"] == "" {
			return nativeMessagesFailure(execution.NotSent, execution.Authentication, "missing access token"), nil
		}
	} else if account.Credentials["api_key"] == "" {
		return nativeMessagesFailure(execution.NotSent, execution.Authentication, "missing API key"), nil
	}
	body["model"], _ = json.Marshal(req.Model)
	encoded, err := json.Marshal(body)
	if err != nil {
		return nativeMessagesFailure(execution.NotSent, execution.InvalidRequest, "invalid request"), err
	}
	if account.Type != "apikey" {
		encoded = preprocessOAuthBody(encoded, account)
	}
	base := resolveBaseURL(account.Credentials)
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nativeMessagesFailure(execution.NotSent, execution.InvalidRequest, "invalid endpoint"), nil
	}
	u.Path = strings.TrimSuffix(u.Path, "/v1") + "/v1/messages"
	u.RawQuery = "beta=true"
	upstream, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(encoded))
	if err != nil {
		return nativeMessagesFailure(execution.NotSent, execution.InvalidRequest, "invalid upstream request"), err
	}
	setAnthropicAuthHeaders(upstream, account, headers, req.Model)
	client := *g.getHTTPClient(account, stream)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	start := time.Now()
	response, err := client.Do(upstream)
	if err != nil {
		return nativeMessagesFailure(execution.PossiblyExecuted, execution.Transient, "upstream transport failed"), err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.CopyN(io.Discard, response.Body, 64<<10)
		failure := execution.HTTPFailure(response.StatusCode, response.Header)
		if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
			failure.Failure.Class = execution.Unsupported
		}
		return failure, nil
	}
	result := execution.Result{Status: execution.Completed, Evidence: execution.Executed}
	usage := messagesUsage{}
	if !stream {
		data, err := io.ReadAll(io.LimitReader(response.Body, (32<<20)+1))
		if err != nil {
			return result, err
		}
		if len(data) > 32<<20 {
			return result, errors.New("response exceeds limit")
		}
		result.Timing.Observe(start, false)
		if _, err := usage.observe(data); err != nil {
			return result, err
		}
		for _, block := range gjson.GetBytes(data, "content").Array() {
			if block.Get("text").String() != "" || block.Get("thinking").String() != "" || block.Get("type").String() == "tool_use" {
				result.Timing.FirstTokenMs = result.Timing.FirstEventMs
				break
			}
		}
		result.Usage, err = usage.measure()
		if err != nil {
			return result, err
		}
		return result, sink.Emit(ctx, protocol.Output{Native: &protocol.RawChunk{Data: data}})
	}
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		return result, errors.New("upstream did not return SSE")
	}
	reader := generation.NewSSEReader(response.Body)
	for {
		frame, payload, err := reader.Read()
		if err == io.EOF {
			return result, errors.New("incomplete Messages stream")
		}
		if err != nil {
			return result, err
		}
		var kind string
		if len(payload) > 0 {
			previous := usage
			kind, err = usage.observe(payload)
			if err != nil {
				return result, err
			}
			if kind != "" && kind != "ping" && result.Timing.FirstTokenMs == 0 {
				result.Timing.Observe(start, isAnthropicOutputEvent(string(payload), kind))
			}
			// Preserve the latest valid counters if the stream breaks. A
			// cumulative snapshot is provisional until message_stop.
			if usage != previous || kind == "message_stop" {
				measurement, err := usage.measure()
				if err != nil {
					return result, err
				}
				if measurement != nil && kind != "message_stop" {
					measurement.Complete = false
				}
				result.Usage = measurement
			}
		}
		if err := sink.Emit(ctx, protocol.Output{Native: &protocol.RawChunk{Data: frame}}); err != nil {
			return result, err
		}
		if kind == "message_stop" {
			return result, nil
		}
	}
}

type messagesUsage struct {
	Input, Output *int64
	Read, Write   *int64
	TTL           *int64
}

func (u *messagesUsage) observe(data []byte) (string, error) {
	var event struct {
		Type    string          `json:"type"`
		Message json.RawMessage `json:"message"`
		Usage   *struct {
			Input    *int64 `json:"input_tokens"`
			Output   *int64 `json:"output_tokens"`
			Read     *int64 `json:"cache_read_input_tokens"`
			Write    *int64 `json:"cache_creation_input_tokens"`
			Creation *struct {
				Short int64 `json:"ephemeral_5m_input_tokens"`
				Long  int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return "", err
	}
	if event.Type == "error" {
		return "", errors.New("Messages generation failed")
	}
	if len(event.Message) > 0 {
		if event.Type != "message_start" {
			return "", errors.New("unexpected nested message")
		}
		if _, err := u.observe(event.Message); err != nil {
			return "", err
		}
	}
	if v := event.Usage; v != nil {
		if v.Input != nil {
			u.Input = v.Input
		}
		if v.Output != nil {
			u.Output = v.Output
		}
		if v.Read != nil {
			u.Read = v.Read
		}
		if v.Write != nil {
			u.Write = v.Write
		}
		if v.Creation != nil {
			if v.Creation.Short < 0 || v.Creation.Long < 0 || (v.Creation.Short > 0 && v.Creation.Long > 0) {
				return "", errors.New("mixed cache TTL cannot be priced by this scheme")
			}
			total := v.Creation.Short + v.Creation.Long
			if u.Write != nil && total != *u.Write {
				return "", errors.New("inconsistent cache creation usage")
			}
			u.Write = &total
			ttl := int64(300)
			if v.Creation.Long > 0 {
				ttl = 3600
			}
			u.TTL = &ttl
		}
	}
	return event.Type, nil
}
func (u *messagesUsage) measure() (*metering.Measurement, error) {
	dimensions := map[string]string{}
	for key, value := range map[string]*int64{"input": u.Input, "output": u.Output, "cache_read": u.Read, "cache_write": u.Write} {
		if value == nil {
			continue
		}
		if *value < 0 {
			return nil, errors.New("negative token usage")
		}
		dimensions[key] = strconv.FormatInt(*value, 10)
	}
	if len(dimensions) == 0 {
		return nil, nil
	}
	return &metering.Measurement{Scheme: nativeMessagesScheme, Version: 1, Complete: len(dimensions) == len(metering.TokenDimensions()), CacheTTLSeconds: u.TTL, Items: []metering.Item{{Dimensions: dimensions}}}, nil
}
