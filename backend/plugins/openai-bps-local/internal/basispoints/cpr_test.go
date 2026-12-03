package basispoints

import (
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestWebSearchEventsMatchRequest(t *testing.T) {
	const events = `data: {"type":"response.completed","response":{"output":[{"type":"web_search_call","id":"ws1"},{"type":"message","content":[{"type":"output_text","text":"result","annotations":[{"type":"url_citation","url":"https://example.com"}]}]}]}}` + "\n\n"
	for _, tc := range []struct {
		tool    string
		enabled bool
	}{{`{"type":"web_search"}`, true}, {`{"type":"web_search","external_web_access":false}`, false}} {
		_, bridge, err := Prepare([]byte(`{"input":"test","model":"gpt-6.2-sol","tools":[`+tc.tool+`]}`), "scope", nil)
		require.NoError(t, err)
		raw, err := bridge.FinalResponse(strings.NewReader(events))
		require.NoError(t, err)
		if tc.enabled {
			require.Contains(t, string(raw), "url_citation")
			require.Contains(t, string(raw), "ws1")
		} else {
			require.Contains(t, string(raw), "basispoints_protocol_error")
			require.NotContains(t, string(raw), "ws1")
		}
	}
}
func TestParallelToolCallsRequireOptIn(t *testing.T) {
	const event = `data: {"type":"response.completed","response":{"output":[{"type":"function_call","id":"a","call_id":"a","name":"example","arguments":"{}"},{"type":"function_call","id":"b","call_id":"b","name":"example","arguments":"{}"}]}}` + "\n\n"
	for _, setting := range []string{"true", "false"} {
		_, b, err := Prepare([]byte(`{"input":"hi","model":"gpt-6.2-astra","parallel_tool_calls":`+setting+`,"tools":[{"type":"function","name":"example"}]}`), "scope", nil)
		require.NoError(t, err)
		raw, err := b.FinalResponse(strings.NewReader(event))
		require.NoError(t, err)
		if setting == "true" {
			require.Contains(t, string(raw), `"call_id":"b"`)
		} else {
			require.Contains(t, string(raw), "basispoints_protocol_error")
			require.NotContains(t, string(raw), `"call_id"`)
		}
	}
}
