package gateway

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var claudeVersion = regexp.MustCompile(`(?i)claude-(?:opus|sonnet|haiku|fable)-(\d+)(?:[.-](\d{1,2})(?:\D|$))?`)

func adaptiveClaude(model string) bool {
	match := claudeVersion.FindStringSubmatch(model)
	if match == nil {
		return false
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	return major > 4 || major == 4 && minor >= 6
}

// Fix only incomplete manual thinking requests. Keep healthy requests byte
// identical, including explicit budgets, adaptive mode and provider extensions.
func repairThinkingBudget(body []byte) []byte {
	thinking := gjson.GetBytes(body, "thinking")
	if thinking.Get("type").String() != "enabled" || thinking.Get("budget_tokens").Int() > 0 {
		return body
	}
	if adaptiveClaude(gjson.GetBytes(body, "model").String()) {
		return body
	}
	budget := int64(8192)
	switch strings.ToLower(gjson.GetBytes(body, "output_config.effort").String()) {
	case "low", "minimal":
		budget = 2048
	case "high":
		budget = 16384
	case "max", "xhigh", "ultra":
		budget = 32768
	}
	if limit := gjson.GetBytes(body, "max_tokens"); limit.Exists() {
		if limit.Int() <= 1024 {
			return body // no legal manual budget; never increase a user limit
		}
		if budget >= limit.Int() {
			budget = max(1024, limit.Int()-1024)
		}
	}
	fixed, err := sjson.SetBytes(body, "thinking.budget_tokens", budget)
	if err != nil {
		return body
	}
	return fixed
}
