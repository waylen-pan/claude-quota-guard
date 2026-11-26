package main

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestBoundaries(t *testing.T) {
	p := policy{Five: 5, Week: 5}
	for _, c := range []struct {
		body  string
		block bool
	}{
		{`{"five_hour":{"utilization":95.1},"seven_day":{"utilization":25}}`, true},
		{`{"five_hour":{"utilization":12},"seven_day":{"utilization":95.1}}`, true},
		{`{"five_hour":{"utilization":95},"seven_day":{"utilization":95}}`, false},
		{`{"five_hour":{"utilization":0,"resets_at":null},"seven_day":{"utilization":4}}`, false},
		{`{"limits":[{"kind":"session","percent":1},{"kind":"weekly_all","percent":99},{"kind":"weekly_scoped","percent":30}]}`, true},
	} {
		r, err := parseQuota([]byte(c.body))
		if err != nil || p.blocks(r) != c.block {
			t.Fatalf("input %s result %+v %v", c.body, r, err)
		}
	}
}
func TestIncompleteReading(t *testing.T) {
	for _, s := range []string{`{}`, `{"seven_day":{"utilization":0}}`, `{"five_hour":{"utilization":-1},"seven_day":{"utilization":0}}`} {
		if _, err := parseQuota([]byte(s)); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
}
func TestQuotaRecovery(t *testing.T) {
	g := quotaGuard{ongoing: map[string]*probe{}, retryAt: make(map[string]time.Time)}
	p := policy{Five: 5, Week: 5}
	for i, v := range []reading{{4.9, 95}, {5, 95}, {20, 0}, {20, 100}} {
		r, err := g.current("account", func(string) (reading, error) { return v, nil })
		if err != nil || p.blocks(r) != (i%2 == 0) {
			t.Fatalf("request %d, %+v, %v", i, r, err)
		}
	}
}
func TestUnavailableBackoff(t *testing.T) {
	g := quotaGuard{ongoing: map[string]*probe{}, retryAt: make(map[string]time.Time)}
	calls := 0
	f := func(string) (reading, error) { calls++; return reading{}, errors.New("unavailable") }
	for range 2 {
		if _, err := g.current("account", f); err == nil {
			t.Fatal("allowed without quota")
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}
func TestDenialWireFormat(t *testing.T) {
	raw, err := denied(429, "below reserve")
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		OK     bool
		Result struct {
			Terminate    bool
			StatusCode   int
			ResponseBody []byte
		}
	}
	if json.Unmarshal(raw, &wire) != nil || !wire.OK || !wire.Result.Terminate || wire.Result.StatusCode != 429 || len(wire.Result.ResponseBody) == 0 {
		t.Fatal(string(raw))
	}
}

func TestConfiguredInterceptor(t *testing.T) {
	setup, _ := json.Marshal(map[string]any{"config_yaml": []byte("auth_index: test-account\nfive_hour_remaining_percent: 5\nweekly_remaining_percent: 5\n")})
	if _, err := handleMethod("plugin.register", setup); err != nil {
		t.Fatal(err)
	}
	req := []byte(`{"ToFormat":"claude","Metadata":{"selected_auth_index":"test-account"}}`)
	for _, c := range []struct {
		r    reading
		code int
	}{{reading{4.9, 100}, 429}, {reading{5, 5}, 0}, {reading{100, 4.9}, 429}, {reading{100, 100}, 0}} {
		reply, err := intercept(req, func(index string) (reading, error) {
			if index != "test-account" {
				t.Fatal("wrong account")
			}
			return c.r, nil
		})
		var wire struct {
			OK     bool
			Result struct {
				Terminate    bool
				StatusCode   int
				ResponseBody []byte
			}
		}
		if err != nil || json.Unmarshal(reply, &wire) != nil || !wire.OK || wire.Result.StatusCode != c.code || wire.Result.Terminate != (c.code != 0) {
			t.Fatalf("wrong outcome: %s %v", reply, err)
		}
	}
	other := []byte(`{"ToFormat":"openai","Metadata":{"selected_auth_index":"other-account"}}`)
	if _, err := intercept(other, func(string) (reading, error) { t.Fatal("unrelated account was polled"); return reading{}, nil }); err != nil {
		t.Fatal(err)
	}
}
