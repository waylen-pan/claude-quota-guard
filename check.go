package main

import (
	"encoding/json"
	"net/http"
)

const checkRoute = "/plugins/claude-quota-guard/check"

func checkQuota(raw []byte) ([]byte, error) {
	var req struct{ Method, Path string }
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	var data any
	status := http.StatusOK
	guard.mu.Lock()
	p := guard.policy
	guard.mu.Unlock()
	if req.Method != "GET" || req.Path != "/v0/management"+checkRoute {
		status = http.StatusNotFound
		data = map[string]string{"error": "unknown route"}
	} else if p.Index == "" {
		status = http.StatusServiceUnavailable
		data = map[string]string{"error": "no credential configured"}
	} else if value, err := guard.current(p.Index, fetchQuota); err != nil {
		status = http.StatusServiceUnavailable
		data = map[string]string{"error": "quota lookup unavailable"}
	} else {
		data = map[string]any{"allow": !p.blocks(value), "five_hour_remaining_percent": value.Five, "weekly_remaining_percent": value.Week, "five_hour_floor_percent": p.Five, "weekly_floor_percent": p.Week}
	}
	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return okEnvelope(map[string]any{"StatusCode": status, "Headers": http.Header{"Content-Type": {"application/json"}, "Cache-Control": {"no-store"}}, "Body": body})
}
