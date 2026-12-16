package gateway

import (
	"github.com/DevilGenius/airgate-sdk/metering"
	"testing"
)

func TestMessageToolCountersAreCumulative(t *testing.T) {
	var u messagesUsage
	for _, data := range []string{
		`{"type":"message_start","message":{"type":"message","usage":{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
		`{"type":"content_block_start","content_block":{"type":"server_tool_use","name":"web_search"}}`,
	} {
		if _, err := u.observe([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if m, err := u.measure(); err != nil || m.Complete {
		t.Fatal("missing search counter", m, err)
	}
	for range 2 {
		if _, err := u.observe([]byte(`{"type":"message_delta","usage":{"output_tokens":4,"server_tool_use":{"web_search_requests":2,"web_fetch_requests":1}}}`)); err != nil {
			t.Fatal(err)
		}
	}
	m, err := u.measure()
	if err != nil || !m.Complete || m.Items[0].Dimensions[metering.SearchRequests] != "2" || m.Items[0].Dimensions[metering.WebFetchRequests] != "1" {
		t.Fatal(m, err)
	}
}
