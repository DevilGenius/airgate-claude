package gateway

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

const (
	defaultBaseURL            = "https://api.anthropic.com"
	httpTimeout               = 3 * time.Minute // 对齐 CC 2.1.112 X-Stainless-Timeout=300；仅用于非流式请求。
	httpDialTimeout           = 30 * time.Second
	httpTLSTimeout            = 15 * time.Second
	httpResponseHeaderTimeout = 60 * time.Second
	httpIdleTimeout           = 90 * time.Second
	httpMaxIdleConns          = 100
	httpIdleConnsPerHost      = 20
	httpMaxConnsPerHost       = 64
)

type providerRequest struct {
	Account *sdk.Account
	Headers http.Header
	Model   string
	Body    []byte
	Stream  bool
	Writer  http.ResponseWriter
}

func supportedAccountType(kind string) bool {
	return kind == "apikey" || kind == "oauth"
}

// redactURL 去掉 query string，仅保留 host+path（避免 ?beta=true 之类敏感参数）
func redactURL(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u != nil {
		u.RawQuery = ""
		u.User = nil
		return u.String()
	}
	if idx := strings.Index(rawURL, "?"); idx >= 0 {
		return rawURL[:idx]
	}
	return rawURL
}

// resolveBaseURL 从 credentials 解析 base_url，所有账号类型统一使用
func resolveBaseURL(creds map[string]string) string {
	if u := strings.TrimSpace(creds["base_url"]); u != "" {
		return strings.TrimRight(u, "/")
	}
	return defaultBaseURL
}

// preprocessBody 预处理请求体：规范化模型 ID + 补充必填字段 + 第三方红线净化
func preprocessBody(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	body = normalizeRequestBody(body)

	// Anthropic API 要求 max_tokens
	if !gjson.GetBytes(body, "max_tokens").Exists() {
		body, _ = sjson.SetBytes(body, "max_tokens", 4096)
	}

	// 剥离空 text / 非法位置 thinking 块，避免上游 400
	body = sanitizeBody(body)

	return repairThinkingBudget(body)
}

// claudeCodeSystemPrompt Claude Code 的标准 system prompt
// Anthropic 通过检测 system prompt 判断是否为合法的 Claude Code 请求
const claudeCodeSystemPrompt = "You are Claude Code, Anthropic's official CLI for Claude."

// preprocessOAuthBody 对 OAuth 账号的请求做 Claude Code 伪装处理
// 参考 sub2api：没有正确伪装的请求会被 Anthropic 判定为第三方流量并返回 rate_limit_error
func preprocessOAuthBody(body []byte, account *sdk.Account) []byte {
	// 1. 替换 system prompt 为 Claude Code 标准格式
	//    真实 Claude Code 始终以 [{type: "text", text: "...", cache_control: {type: "ephemeral"}}] 格式发送
	//    上游代理对所有模型（含 Haiku）的非 probe 请求都做 system prompt Dice 系数校验
	existingSystem := gjson.GetBytes(body, "system")
	needsRewrite := !existingSystem.Exists() ||
		(existingSystem.Type == gjson.String && !strings.Contains(existingSystem.String(), "Claude Code"))

	if needsRewrite {
		var originalSystem string
		if existingSystem.Type == gjson.String {
			originalSystem = existingSystem.String()
		}

		ccSystem := []map[string]any{
			{
				"type":          "text",
				"text":          claudeCodeSystemPrompt,
				"cache_control": map[string]string{"type": "ephemeral"},
			},
		}
		body, _ = sjson.SetBytes(body, "system", ccSystem)

		// 如果有原始 system prompt，注入到 messages 开头作为 user/assistant 消息对
		originalSystem = strings.TrimSpace(originalSystem)
		if originalSystem != "" && originalSystem != claudeCodeSystemPrompt {
			messages := gjson.GetBytes(body, "messages")
			if messages.IsArray() {
				instrMsg := map[string]any{
					"role":    "user",
					"content": []map[string]any{{"type": "text", "text": "[System Instructions]\n" + originalSystem}},
				}
				ackMsg := map[string]any{
					"role":    "assistant",
					"content": []map[string]any{{"type": "text", "text": "Understood. I will follow these instructions."}},
				}
				newMsgs := []any{instrMsg, ackMsg}
				for _, msg := range messages.Array() {
					var m any
					_ = json.Unmarshal([]byte(msg.Raw), &m)
					newMsgs = append(newMsgs, m)
				}
				body, _ = sjson.SetBytes(body, "messages", newMsgs)
			}
		}
	}

	// 2. 注入 metadata.user_id（如果缺失）
	//    CLI >= 2.1.78 使用 JSON 格式；使用 sticky session 3600s 内复用同一 session_id
	if !gjson.GetBytes(body, "metadata.user_id").Exists() {
		accountUUID := account.Credentials["account_uuid"]
		if accountUUID == "" {
			accountUUID = newUUIDv4()
		}
		fingerprint := conversationFingerprint(body)
		sessionID := defaultSessionCache.stickyUserID(account.ID, fingerprint)
		deviceID := newDeviceID(account.ID)
		userIDJSON, _ := json.Marshal(map[string]string{
			"device_id":    deviceID,
			"account_uuid": accountUUID,
			"session_id":   sessionID,
		})
		body, _ = sjson.SetBytes(body, "metadata.user_id", string(userIDJSON))
	}

	// 3. 确保 tools 字段存在（Claude Code 总是发送 tools，即使为空）
	//    若 tools 非空，在最后一项补 cache_control: ephemeral（提升 prompt cache 命中率）
	if !gjson.GetBytes(body, "tools").Exists() {
		body, _ = sjson.SetRawBytes(body, "tools", []byte("[]"))
	} else {
		body = appendToolsEphemeralCache(body)
	}

	// 4. 删除 temperature（OAuth 模式下 Claude Code 不发送）
	if gjson.GetBytes(body, "temperature").Exists() {
		body, _ = sjson.DeleteBytes(body, "temperature")
	}

	// 5. 删除 tool_choice（如果 tools 为空）
	tools := gjson.GetBytes(body, "tools")
	if tools.IsArray() && len(tools.Array()) == 0 {
		if gjson.GetBytes(body, "tool_choice").Exists() {
			body, _ = sjson.DeleteBytes(body, "tool_choice")
		}
	}

	return body
}

// appendToolsEphemeralCache 在最后一个 tool 上加 cache_control: ephemeral
// CC 2.1.10x+ 行为：仅末尾工具贴 ephemeral 标记，显著提升 prompt cache 命中率。
// 若已存在 cache_control 则跳过，避免覆盖客户端更细粒度的缓存策略。
func appendToolsEphemeralCache(body []byte) []byte {
	tools := gjson.GetBytes(body, "tools")
	if !tools.IsArray() {
		return body
	}
	arr := tools.Array()
	if len(arr) == 0 {
		return body
	}
	lastIdx := len(arr) - 1
	if gjson.GetBytes(body, fmt.Sprintf("tools.%d.cache_control", lastIdx)).Exists() {
		return body
	}
	newBody, err := sjson.SetBytes(body, fmt.Sprintf("tools.%d.cache_control", lastIdx),
		map[string]string{"type": "ephemeral"})
	if err != nil {
		return body
	}
	return newBody
}

// normalizeRequestBody 预处理请求体，规范化模型 ID
func normalizeRequestBody(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	modelID := gjson.GetBytes(body, "model").String()
	if modelID == "" {
		return body
	}

	normalized := NormalizeModelID(modelID)
	if normalized == modelID {
		return body
	}

	// 替换 model 字段（简单字符串替换，避免 sjson 依赖）
	return bytes.Replace(body, []byte(`"model":"`+modelID+`"`), []byte(`"model":"`+normalized+`"`), 1)
}

// getHTTPClient 从连接池获取 HTTP 客户端（按账号 ID + tls_profile 分桶）
func (g *AnthropicGateway) getHTTPClient(account *sdk.Account, stream bool) *http.Client {
	return getHTTPClient(g.stdPool, g.fpPool, account.ID, account.Type, account.ProxyURL, account.Credentials["tls_profile"], stream)
}
