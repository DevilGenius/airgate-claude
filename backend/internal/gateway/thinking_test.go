package gateway

import (
	"fmt"
	"testing"

	"github.com/tidwall/gjson"
)

func TestRepairThinkingBudget(t *testing.T) {
	for _, tc := range []struct {
		effort string
		limit  int
		want   int64
	}{
		{"low", 64000, 2048}, {"medium", 64000, 8192}, {"high", 64000, 16384}, {"max", 64000, 32768},
		{"high", 4096, 3072}, {"high", 1025, 1024},
	} {
		body := []byte(fmt.Sprintf(`{"model":"compatible","max_tokens":%d,"thinking":{"type":"enabled","display":"summarized"},"output_config":{"effort":%q,"format":{"type":"json_schema"}}}`, tc.limit, tc.effort))
		got := repairThinkingBudget(body)
		if gjson.GetBytes(got, "thinking.budget_tokens").Int() != tc.want || gjson.GetBytes(got, "thinking.display").String() != "summarized" || gjson.GetBytes(got, "output_config.format.type").String() != "json_schema" {
			t.Fatal(string(got))
		}
	}
	for _, body := range []string{
		`{"thinking":{"type":"enabled","budget_tokens":4321}}`,
		`{"thinking":{"type":"adaptive"}}`, `{"thinking":{"type":"disabled"}}`,
		`{"thinking":{"type":"enabled"},"max_tokens":1024}`,
		`{"model":"claude-opus-4-7","thinking":{"type":"enabled"}}`,
		`{"model":"claude-sonnet-4.6","thinking":{"type":"enabled"}}`,
		`{"model":"claude-fable-5","thinking":{"type":"enabled"}}`,
		`{"output_config":{"effort":"high"}}`,
	} {
		if got := repairThinkingBudget([]byte(body)); string(got) != body {
			t.Fatalf("%s -> %s", body, got)
		}
	}
	got := preprocessBody([]byte(`{"model":"claude-sonnet-4-5","thinking":{"type":"enabled","budget_tokens":0}}`))
	if gjson.GetBytes(got, "thinking.budget_tokens").Int() != 3072 {
		t.Fatal(string(got))
	}
}
