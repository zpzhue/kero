package agent

import (
	"encoding/json"
	"time"
)

// TurnMetrics records model/tool demand rather than a number reported by the
// model. A repeated read means the same JSON arguments, regardless of key order.
type TurnMetrics struct {
	ModelRequests        int
	ModelRetries         int
	ToolRequests         int
	RepeatedReadRequests int
	EditFailures         int
	Elapsed              time.Duration
}

func actionKey(raw string) string {
	var args map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &args) != nil {
		return raw
	}
	data, err := json.Marshal(args)
	if err != nil {
		return raw
	}
	return string(data)
}
