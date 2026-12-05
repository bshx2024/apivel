package seeapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

type Adaptor struct{}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info == nil {
		return "", errors.New("seeapi adaptor: relay info is nil")
	}
	baseURL := strings.TrimRight(info.ChannelBaseUrl, "/")
	if baseURL == "" {
		baseURL = constant.ChannelBaseURLs[constant.ChannelTypeSeeAPI]
	}
	if info.RelayMode == relayconstant.RelayModeImagesGenerations {
		return baseURL + "/v1/generations", nil
	}
	return baseURL + "/v1/inferences", nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	if info == nil {
		return errors.New("seeapi adaptor: relay info is nil")
	}
	channel.SetupApiRequestHeader(info, c, req)
	req.Set("Authorization", "Bearer "+info.ApiKey)
	req.Set("Content-Type", "application/json")
	req.Set("Accept", "application/json")
	req.Set("Idempotency-Key", fmt.Sprintf("apivel-%d-%d", time.Now().UnixNano(), info.UserId))
	return nil
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("seeapi adaptor: request is nil")
	}
	if info.RelayMode != relayconstant.RelayModeModerations {
		return nil, fmt.Errorf("seeapi adaptor: unsupported relay mode %d for OpenAI text endpoint", info.RelayMode)
	}

	modelName := strings.TrimSpace(info.UpstreamModelName)
	if modelName == "" {
		modelName = strings.TrimSpace(request.Model)
	}

	textInput, imageURL := extractModerationInput(request.Input)
	if modelName == "video-nsfw-filter" {
		videoURL := imageURL
		if videoURL == "" {
			videoURL = textInput
		}
		if videoURL == "" {
			return nil, errors.New("seeapi adaptor: video_url is required for video moderation")
		}
		info.UpstreamModelName = modelName
		return &InferenceRequest{
			Model:    modelName,
			Endpoint: "video-moderation",
			Provider: "seeapi",
			Input: map[string]any{
				"video_url": videoURL,
			},
		}, nil
	}
	if imageURL != "" || modelName == "nsfw-filter" || modelName == "nsfw-filter-2" {
		if imageURL == "" {
			return nil, errors.New("seeapi adaptor: image_url is required for image moderation")
		}
		if modelName != "nsfw-filter" && modelName != "nsfw-filter-2" {
			modelName = "nsfw-filter-2"
		}
		info.UpstreamModelName = modelName
		return &InferenceRequest{
			Model:    modelName,
			Endpoint: "image-moderation",
			Provider: "seeapi",
			Input: map[string]any{
				"image_url": imageURL,
			},
		}, nil
	}

	if textInput == "" {
		return nil, errors.New("seeapi adaptor: text input is required for text moderation")
	}
	if modelName == "" || modelName == "text-moderation-latest" || modelName == "text-moderation-stable" || modelName == "omni-moderation-latest" {
		modelName = "text-nsfw-filter"
	}
	info.UpstreamModelName = modelName

	return &InferenceRequest{
		Model:    modelName,
		Endpoint: "text-moderation",
		Provider: "seeapi",
		Input: map[string]any{
			"text": textInput,
		},
	}, nil
}

func extractModerationInput(input any) (text string, imageURL string) {
	switch v := input.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
			// Check if the string itself looks like a direct image URL
			lower := strings.ToLower(trimmed)
			if strings.Contains(lower, ".png") || strings.Contains(lower, ".jpg") || strings.Contains(lower, ".jpeg") || strings.Contains(lower, ".webp") {
				return "", trimmed
			}
		}
		return trimmed, ""
	case []any:
		var parts []string
		for _, item := range v {
			switch elem := item.(type) {
			case string:
				if s := strings.TrimSpace(elem); s != "" {
					parts = append(parts, s)
				}
			case map[string]any:
				if t, _ := elem["type"].(string); t == "image_url" {
					if imgObj, ok := elem["image_url"].(map[string]any); ok {
						if u, _ := imgObj["url"].(string); strings.TrimSpace(u) != "" {
							imageURL = strings.TrimSpace(u)
						}
					}
				} else if txt, _ := elem["text"].(string); strings.TrimSpace(txt) != "" {
					parts = append(parts, strings.TrimSpace(txt))
				}
			}
		}
		return strings.Join(parts, "\n"), imageURL
	}
	return "", ""
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	modelName := strings.TrimSpace(info.UpstreamModelName)
	if modelName == "" {
		modelName = strings.TrimSpace(request.Model)
	}
	if modelName == "" {
		modelName = "z-image-turbo"
	}
	info.UpstreamModelName = modelName

	if modelName == "nsfw-filter" || modelName == "nsfw-filter-2" {
		return nil, errors.New("seeapi adaptor: use /v1/moderations for nsfw-filter models")
	}

	return &InferenceRequest{
		Model:    modelName,
		Endpoint: "text-to-image",
		Provider: "seeapi",
		Input: map[string]any{
			"prompt": request.Prompt,
		},
	}, nil
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, errors.New("seeapi adaptor: rerank is not supported")
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	return nil, errors.New("seeapi adaptor: embeddings are not supported")
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	return nil, errors.New("seeapi adaptor: audio is not supported")
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	return nil, errors.New("seeapi adaptor: responses API is not supported")
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	return nil, errors.New("seeapi adaptor: claude API is not supported")
}

func (a *Adaptor) ConvertGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (any, error) {
	return nil, errors.New("seeapi adaptor: gemini API is not supported")
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	resp, err := channel.DoApiRequest(a, c, info, requestBody)
	if err != nil {
		return nil, err
	}
	// SeeAPI returns 202 Accepted for async inference/generation tasks (e.g. nsfw-filter-2, images);
	// normalize to 200 OK so the relay pipeline hands the response to DoResponse for polling.
	if resp != nil && resp.StatusCode == http.StatusAccepted {
		resp.StatusCode = http.StatusOK
	}
	return resp, nil
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	if resp == nil {
		return nil, types.NewError(errors.New("seeapi adaptor: empty response"), types.ErrorCodeBadResponse)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeReadResponseBodyFailed)
	}
	_ = resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, types.NewErrorWithStatusCode(fmt.Errorf("seeapi error (%d): %s", resp.StatusCode, string(bodyBytes)), types.ErrorCodeBadResponse, resp.StatusCode)
	}

	var infResp InferenceResponse
	if err := common.Unmarshal(bodyBytes, &infResp); err != nil {
		return nil, types.NewError(fmt.Errorf("seeapi adaptor: unmarshal response failed: %w", err), types.ErrorCodeBadResponseBody)
	}

	// Unwrap generation object if /v1/generations returned { "generation": { ... } }
	taskID := infResp.ID
	status := infResp.Status
	if infResp.Generation != nil {
		if taskID == "" {
			taskID = infResp.Generation.ID
		}
		if status == "" {
			status = infResp.Generation.Status
		}
		if infResp.Result == nil {
			infResp.Result = infResp.Generation.Result
		}
	}

	if infResp.Error != nil && infResp.Error.Message != "" {
		return nil, types.NewError(errors.New(infResp.Error.Message), types.ErrorCodeBadResponse)
	}

	// Poll async task if still processing
	if status == "processing" && taskID != "" {
		polled, pollErr := a.pollUntilDone(info, taskID)
		if pollErr != nil {
			return nil, pollErr
		}
		infResp = *polled
		status = infResp.Status
	}

	if status != "succeeded" {
		return nil, types.NewError(fmt.Errorf("seeapi task %s ended with status: %s", taskID, status), types.ErrorCodeBadResponse)
	}

	if info.RelayMode == relayconstant.RelayModeImagesGenerations {
		return writeImageResponse(c, &infResp)
	}
	return writeModerationResponse(c, info, &infResp)
}

func (a *Adaptor) pollUntilDone(info *relaycommon.RelayInfo, taskID string) (*InferenceResponse, *types.NewAPIError) {
	baseURL := strings.TrimRight(info.ChannelBaseUrl, "/")
	if baseURL == "" {
		baseURL = constant.ChannelBaseURLs[constant.ChannelTypeSeeAPI]
	}
	resource := "inferences"
	if info.RelayMode == relayconstant.RelayModeImagesGenerations {
		resource = "generations"
	}
	pollURL := fmt.Sprintf("%s/v1/%s/%s", baseURL, resource, taskID)

	client := &http.Client{Timeout: 15 * time.Second}
	deadline := time.Now().Add(120 * time.Second)
	delay := 1 * time.Second

	for time.Now().Before(deadline) {
		time.Sleep(delay)
		req, err := http.NewRequest(http.MethodGet, pollURL, nil)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponse)
		}
		req.Header.Set("Authorization", "Bearer "+info.ApiKey)
		req.Header.Set("Accept", "application/json")

		r, err := client.Do(req)
		if err != nil {
			continue
		}
		b, readErr := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if readErr != nil || r.StatusCode >= 400 {
			continue
		}
		var parsed InferenceResponse
		if uErr := common.Unmarshal(b, &parsed); uErr != nil {
			continue
		}
		if parsed.Generation != nil {
			if parsed.Status == "" {
				parsed.Status = parsed.Generation.Status
			}
			if parsed.Result == nil {
				parsed.Result = parsed.Generation.Result
			}
		}
		if parsed.Status != "processing" {
			return &parsed, nil
		}
		if delay < 3*time.Second {
			delay += 500 * time.Millisecond
		}
	}
	return nil, types.NewError(fmt.Errorf("seeapi task %s polling timed out", taskID), types.ErrorCodeBadResponse)
}

func writeModerationResponse(c *gin.Context, info *relaycommon.RelayInfo, infResp *InferenceResponse) (*dto.Usage, *types.NewAPIError) {
	categories := make(map[string]bool)
	scores := make(map[string]float64)
	flagged := false

	if infResp.Result != nil && infResp.Result.Data != nil {
		flagged = infResp.Result.Data.Flagged
		for rawKey, rawVal := range infResp.Result.Data.Categories {
			var detail CategoryDetail
			if err := common.Unmarshal(rawVal, &detail); err == nil {
				normKey := normalizeModerationCategory(rawKey)
				if existing, ok := categories[normKey]; ok {
					categories[normKey] = existing || detail.Flagged
				} else {
					categories[normKey] = detail.Flagged
				}
				if existingScore, ok := scores[normKey]; !ok || detail.Score > existingScore {
					scores[normKey] = detail.Score
				}
				continue
			}
			var tags []string
			if err := common.Unmarshal(rawVal, &tags); err == nil {
				for _, tag := range tags {
					normTag := normalizeModerationCategory(tag)
					categories[normTag] = true
					scores[normTag] = 1.0
				}
			}
		}
		for _, tag := range infResp.Result.Data.NSFW {
			categories[tag] = true
			scores[tag] = 1.0
		}
		for _, tag := range infResp.Result.Data.SpecialCare {
			categories[tag] = true
			scores[tag] = 1.0
		}
	}

	oaiResp := OpenAIModerationResponse{
		ID:    infResp.ID,
		Model: info.UpstreamModelName,
		Results: []OpenAIModerationResult{
			{
				Flagged:        flagged,
				Categories:     categories,
				CategoryScores: scores,
			},
		},
	}

	outBytes, err := common.Marshal(oaiResp)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(http.StatusOK)
	_, _ = c.Writer.Write(outBytes)

	promptTokens := infResp.InputTokens
	completionTokens := infResp.OutputTokens
	if promptTokens == 0 && completionTokens == 0 {
		promptTokens = 100
	}
	return &dto.Usage{
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		TotalTokens:      promptTokens + completionTokens,
	}, nil
}

func normalizeModerationCategory(key string) string {
	switch key {
	case "self_harm":
		return "self-harm"
	case "sexual_minors":
		return "sexual/minors"
	case "sexual_explicit", "sexual_suggestive":
		return "sexual"
	default:
		return key
	}
}

func writeImageResponse(c *gin.Context, infResp *InferenceResponse) (*dto.Usage, *types.NewAPIError) {
	imgResp := dto.ImageResponse{
		Created: common.GetTimestamp(),
		Data:    make([]dto.ImageData, 0),
	}
	if infResp.Result != nil {
		for _, asset := range infResp.Result.Assets {
			if asset.URL != "" {
				imgResp.Data = append(imgResp.Data, dto.ImageData{Url: asset.URL})
			}
		}
	}
	if len(imgResp.Data) == 0 {
		return nil, types.NewError(errors.New("seeapi adaptor: no image assets returned"), types.ErrorCodeBadResponse)
	}
	outBytes, err := common.Marshal(imgResp)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(http.StatusOK)
	_, _ = c.Writer.Write(outBytes)
	return &dto.Usage{}, nil
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
