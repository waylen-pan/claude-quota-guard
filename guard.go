package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

const quotaURL = "https://api.anthropic.com/api/oauth/usage"

type policy struct {
	Index string  `yaml:"auth_index"`
	Five  float64 `yaml:"five_hour_remaining_percent"`
	Week  float64 `yaml:"weekly_remaining_percent"`
}

type reading struct{ Five, Week float64 }
type probe struct {
	done  chan struct{}
	value reading
	err   error
}
type quotaGuard struct {
	mu      sync.Mutex
	policy  policy
	ongoing map[string]*probe
	retryAt map[string]time.Time
}

var guard = quotaGuard{ongoing: make(map[string]*probe), retryAt: make(map[string]time.Time)}
var client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

func parseQuota(data []byte) (reading, error) {
	type window struct {
		Used *float64 `json:"utilization"`
	}
	var response struct {
		Five   *window `json:"five_hour"`
		Week   *window `json:"seven_day"`
		Limits []struct {
			Kind    string   `json:"kind"`
			Percent *float64 `json:"percent"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return reading{}, err
	}
	var five, week *float64
	if response.Five != nil {
		five = response.Five.Used
	}
	if response.Week != nil {
		week = response.Week.Used
	}
	for _, limit := range response.Limits {
		switch limit.Kind {
		case "weekly_all":
			if week == nil {
				week = limit.Percent
			}
		case "session":
			if five == nil {
				five = limit.Percent
			}
		}
	}
	valid := func(v *float64) bool { return v != nil && *v >= 0 && *v <= 100 }
	if !valid(five) || !valid(week) {
		return reading{}, errors.New("missing or invalid quota windows")
	}
	return reading{100 - *five, 100 - *week}, nil
}

func (p policy) blocks(r reading) bool { return r.Five < p.Five || r.Week < p.Week }

func (g *quotaGuard) current(index string, fetch func(string) (reading, error)) (reading, error) {
	g.mu.Lock()
	if job := g.ongoing[index]; job != nil {
		g.mu.Unlock()
		<-job.done
		return job.value, job.err
	}
	if time.Now().Before(g.retryAt[index]) {
		g.mu.Unlock()
		return reading{}, errors.New("quota lookup is backing off")
	}
	job := &probe{done: make(chan struct{})}
	g.ongoing[index] = job
	g.mu.Unlock()
	job.value, job.err = fetch(index)
	g.mu.Lock()
	if job.err != nil {
		g.retryAt[index] = time.Now().Add(15 * time.Second)
	} else {
		delete(g.retryAt, index)
	}
	delete(g.ongoing, index)
	close(job.done)
	g.mu.Unlock()
	return job.value, job.err
}

type field struct {
	Name, Type, Description string
	Default                 any `json:",omitempty"`
}

func register(raw []byte) ([]byte, error) {
	var lifecycle struct {
		ConfigYAML []byte `json:"config_yaml"`
	}
	if err := json.Unmarshal(raw, &lifecycle); err != nil {
		return nil, err
	}
	p := policy{Five: 5, Week: 5}
	if err := yaml.Unmarshal(lifecycle.ConfigYAML, &p); err != nil {
		return nil, err
	}
	if math.IsNaN(p.Five) || math.IsNaN(p.Week) || p.Five < 0 || p.Five > 100 || p.Week < 0 || p.Week > 100 {
		return nil, errors.New("percent must be between 0 and 100")
	}
	guard.mu.Lock()
	guard.policy = p
	guard.mu.Unlock()
	return okEnvelope(map[string]any{"schema_version": 10, "metadata": map[string]any{"Name": "claude-quota-guard", "Author": "waylen-pan", "Version": "1.0.0", "GitHubRepository": "https://github.com/waylen-pan/claude-quota-guard", "ConfigFields": []field{
		{"auth_index", "string", "面板中 Claude 订阅凭证的 auth_index。", nil},
		{"five_hour_remaining_percent", "number", "5 小时剩余额度低于此百分比时停止转发。", 5},
		{"weekly_remaining_percent", "number", "周剩余额度低于此百分比时停止转发。", 5},
	}}, "capabilities": map[string]bool{"management_api": true, "request_interceptor": true, "request_interceptor_omit_body_before": true, "request_interceptor_omit_body_after": true}})
}

func denied(code int, message string) ([]byte, error) {
	kind := "rate_limit_error"
	if code == 503 {
		kind = "api_error"
	}
	body, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": message}})
	return okEnvelope(map[string]any{"Terminate": true, "StatusCode": code, "ResponseHeaders": http.Header{"Content-Type": {"application/json"}}, "ResponseBody": body})
}

func handleMethod(method string, raw []byte) ([]byte, error) {
	switch method {
	case "plugin.register", "plugin.reconfigure":
		return register(raw)
	case "management.register":
		return okEnvelope(map[string]any{"routes": []map[string]string{{"Method": "GET", "Path": checkRoute}}})
	case "management.handle":
		return checkQuota(raw)
	case "plugin.shutdown":
		return okEnvelope(struct{}{})
	case "request.intercept_before":
		return okEnvelope(struct{}{})
	case "request.intercept_after":
		return intercept(raw, fetchQuota)
	default:
		return nil, fmt.Errorf("unsupported plugin method %q", method)
	}
}

func intercept(raw []byte, fetch func(string) (reading, error)) ([]byte, error) {
	var req struct {
		ToFormat string
		Metadata struct {
			Index string `json:"selected_auth_index"`
		}
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return denied(503, "Claude quota check unavailable")
	}
	guard.mu.Lock()
	p := guard.policy
	guard.mu.Unlock()
	if p.Index == "" || req.Metadata.Index == "" {
		if req.ToFormat == "claude" {
			return denied(503, "Claude quota credential is not configured")
		}
		return okEnvelope(struct{}{})
	}
	if req.Metadata.Index != p.Index {
		return okEnvelope(struct{}{})
	}
	current, err := guard.current(p.Index, fetch)
	if err != nil {
		return denied(503, "Claude quota check unavailable; retry shortly")
	}
	if p.blocks(current) {
		return denied(429, "Claude subscription quota below the configured reserve")
	}
	return okEnvelope(struct{}{})
}
