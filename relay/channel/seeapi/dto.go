package seeapi

import "encoding/json"

type InferenceRequest struct {
	Model    string         `json:"model"`
	Endpoint string         `json:"endpoint"`
	Provider string         `json:"provider"`
	Input    map[string]any `json:"input"`
}

type CategoryDetail struct {
	Score   float64 `json:"score"`
	Flagged bool    `json:"flagged"`
}

type InferenceResultData struct {
	Flagged     bool                       `json:"flagged"`
	Threshold   float64                    `json:"threshold"`
	Categories  map[string]json.RawMessage `json:"categories"`
	NSFW        []string                   `json:"nsfw,omitempty"`
	SpecialCare []string                   `json:"special_care,omitempty"`
}

type InferenceAsset struct {
	AssetID  string `json:"asset_id"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	MimeType string `json:"mime_type"`
}

type InferenceResult struct {
	Type   string               `json:"type"`
	Data   *InferenceResultData `json:"data,omitempty"`
	Assets []InferenceAsset     `json:"assets,omitempty"`
}

type InferenceResponse struct {
	ID              string           `json:"id"`
	Object          string           `json:"object"`
	Model           string           `json:"model"`
	Endpoint        string           `json:"endpoint"`
	Provider        string           `json:"provider"`
	Status          string           `json:"status"`
	ConsumedCredits float64          `json:"consumed_credits"`
	InputTokens     int              `json:"input_tokens"`
	OutputTokens    int              `json:"output_tokens"`
	Result          *InferenceResult `json:"result"`
	Generation      *GenerationWrap  `json:"generation,omitempty"`
	Error           *SeeAPIError     `json:"error"`
}

type GenerationWrap struct {
	ID              string           `json:"id"`
	Model           string           `json:"model"`
	Endpoint        string           `json:"endpoint"`
	Status          string           `json:"status"`
	ConsumedCredits float64          `json:"consumed_credits"`
	Result          *InferenceResult `json:"result"`
}

type SeeAPIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type OpenAIModerationResult struct {
	Flagged        bool               `json:"flagged"`
	Categories     map[string]bool    `json:"categories"`
	CategoryScores map[string]float64 `json:"category_scores"`
}

type OpenAIModerationResponse struct {
	ID      string                   `json:"id"`
	Model   string                   `json:"model"`
	Results []OpenAIModerationResult `json:"results"`
}

