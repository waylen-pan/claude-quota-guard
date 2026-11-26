package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// The CPA host resolves the specifically configured subscription. Its token is
// used only with Anthropic's fixed usage endpoint and is never retained.
func fetchQuota(index string) (reading, error) {
	raw, err := callHost("host.auth.get", map[string]string{"auth_index": index})
	if err != nil {
		return reading{}, errors.New("selected Claude credential unavailable")
	}
	var selected struct {
		Index      string `json:"auth_index"`
		Credential struct {
			Type   string `json:"type"`
			Access string `json:"access_token"`
		} `json:"json"`
	}
	if json.Unmarshal(raw, &selected) != nil || selected.Index != index || selected.Credential.Type != "claude" || selected.Credential.Access == "" {
		return reading{}, errors.New("selected credential is not Claude OAuth")
	}
	req, err := http.NewRequest(http.MethodGet, quotaURL, nil)
	if err != nil {
		return reading{}, err
	}
	req.Header.Set("Authorization", "Bearer "+selected.Credential.Access)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	resp, err := client.Do(req)
	if err != nil {
		return reading{}, errors.New("quota endpoint unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return reading{}, errors.New("quota endpoint rejected the lookup")
	}
	const maxUsageBytes = 512 * 1024
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUsageBytes+1))
	if err != nil || len(body) > maxUsageBytes {
		return reading{}, errors.New("invalid quota response")
	}
	return parseQuota(body)
}
