package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
)

type seeAPIInferenceReq struct {
	Model    string         `json:"model"`
	Endpoint string         `json:"endpoint"`
	Provider string         `json:"provider"`
	Input    map[string]any `json:"input"`
}

type seeAPICategoryDetail struct {
	Score   float64 `json:"score"`
	Flagged bool    `json:"flagged"`
}

type seeAPIInferenceResp struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Result *struct {
		Data *struct {
			Flagged    bool                            `json:"flagged"`
			Categories map[string]seeAPICategoryDetail `json:"categories"`
		} `json:"data"`
	} `json:"result"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

var seeAPIHTTPClient = &http.Client{
	Timeout: 5 * time.Second,
}

// CheckSeeAPIText runs inbound text through SeeAPI text-nsfw-filter moderation.
// Returns (flagged, flaggedCategories, err).
func CheckSeeAPIText(ctx context.Context, text string) (bool, []string, error) {
	apiKey := setting.GetSeeAPIKey()
	if apiKey == "" || strings.TrimSpace(text) == "" {
		return false, nil, nil
	}

	// Cap payload size to keep latency and moderation cost bounded.
	runes := []rune(text)
	if len(runes) > 12000 {
		text = string(runes[:12000])
	}

	baseURL := strings.TrimRight(setting.SeeAPIBaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.seeapi.com"
	}
	modelName := strings.TrimSpace(setting.SeeAPITextModel)
	if modelName == "" {
		modelName = "text-nsfw-filter"
	}

	payload := seeAPIInferenceReq{
		Model:    modelName,
		Endpoint: "text-moderation",
		Provider: "seeapi",
		Input: map[string]any{
			"text": text,
		},
	}
	bodyBytes, err := common.Marshal(payload)
	if err != nil {
		return false, nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/inferences", bytes.NewReader(bodyBytes))
	if err != nil {
		return false, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Idempotency-Key", fmt.Sprintf("apivel-gate-%d", time.Now().UnixNano()))

	resp, err := seeAPIHTTPClient.Do(req)
	if err != nil {
		return false, nil, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, nil, err
	}
	if resp.StatusCode >= 400 {
		return false, nil, fmt.Errorf("seeapi moderation HTTP %d: %s", resp.StatusCode, string(respBytes))
	}

	var parsed seeAPIInferenceResp
	if err := common.Unmarshal(respBytes, &parsed); err != nil {
		return false, nil, err
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return false, nil, fmt.Errorf("seeapi moderation error: %s", parsed.Error.Message)
	}
	if parsed.Result == nil || parsed.Result.Data == nil {
		return false, nil, nil
	}

	var flaggedCats []string
	for cat, detail := range parsed.Result.Data.Categories {
		if detail.Flagged {
			flaggedCats = append(flaggedCats, cat)
		}
	}
	return parsed.Result.Data.Flagged, flaggedCats, nil
}
