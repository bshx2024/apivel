package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	publicPlaygroundMaxPerIP        = 5
	publicPlaygroundMaxPerIPv648    = 15
	publicPlaygroundGlobalDailyCap  = 200
	publicPlaygroundDailyQuotaCap   = 75000 // $0.15/day (500,000 quota = $1.00)
	publicPlaygroundMaxBodyBytes    = 8192
	publicPlaygroundMaxMessages     = 3
	publicPlaygroundMaxContentRunes = 1500
	publicPlaygroundMaxOutputTokens = 512
	publicPlaygroundBreakerKey      = "circuitBreaker:publicPlayground"
)

var publicInMemoryRateLimiter common.InMemoryRateLimiter

func isAllowedPublicPlaygroundOrigin(origin string) bool {
	origin = strings.TrimSpace(strings.ToLower(origin))
	if origin == "" {
		return false
	}
	return origin == "https://apivel.com" ||
		strings.HasPrefix(origin, "http://localhost:") ||
		origin == "http://localhost" ||
		strings.HasPrefix(origin, "http://127.0.0.1:") ||
		origin == "http://127.0.0.1"
}

func isPublicPlaygroundCircuitOpen(ctx context.Context) bool {
	if !common.RedisEnabled || common.RDB == nil {
		return false
	}
	exists, err := common.RDB.Exists(ctx, publicPlaygroundBreakerKey).Result()
	return err == nil && exists > 0
}

func checkAndTripGuestDailyBudget(ctx context.Context, guestUserId int) bool {
	if !common.RedisEnabled || common.RDB == nil {
		return true
	}
	cacheKey := fmt.Sprintf("budget:publicPlayground:%s", time.Now().UTC().Format("2006-01-02"))
	if cached, err := common.RDB.Get(ctx, cacheKey).Result(); err == nil {
		if q, parseErr := strconv.ParseInt(cached, 10, 64); parseErr == nil {
			if q >= publicPlaygroundDailyQuotaCap {
				return false
			}
			return true
		}
	}

	now := time.Now().UTC()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Unix()
	var totalQuota int64
	if err := model.DB.Table("logs").
		Select("COALESCE(SUM(quota), 0)").
		Where("user_id = ? AND created_at >= ?", guestUserId, startOfDay).
		Scan(&totalQuota).Error; err == nil {
		_ = common.RDB.Set(ctx, cacheKey, strconv.FormatInt(totalQuota, 10), 30*time.Second).Err()
		if totalQuota >= publicPlaygroundDailyQuotaCap {
			_ = common.RDB.Set(ctx, publicPlaygroundBreakerKey, "budget_exceeded", 12*time.Hour).Err()
			middleware.EmitSecurityAlert(
				"Public playground budget circuit breaker tripped",
				fmt.Sprintf("guest_user_id=%d daily_quota=%d cap=%d ($0.15)", guestUserId, totalQuota, publicPlaygroundDailyQuotaCap),
			)
			return false
		}
	}
	return true
}

func checkRedisFixedWindowLimit(ctx context.Context, key string, limit int64, window time.Duration) (bool, error) {
	rdb := common.RDB
	count, err := rdb.Incr(ctx, key).Result()
	if err != nil {
		return false, err
	}
	if count == 1 {
		_ = rdb.Expire(ctx, key, window).Err()
	} else if ttl, ttlErr := rdb.TTL(ctx, key).Result(); ttlErr == nil && ttl < 0 {
		_ = rdb.Expire(ctx, key, window).Err()
	}
	return count <= limit, nil
}

func sanitizePublicPlaygroundRequest(req map[string]interface{}, targetModel string) (map[string]interface{}, string) {
	rawMessages, ok := req["messages"].([]interface{})
	if !ok || len(rawMessages) == 0 || len(rawMessages) > publicPlaygroundMaxMessages {
		return nil, "Public demo allows 1 to 3 text messages per request."
	}

	totalRunes := 0
	sanitizedMessages := make([]map[string]string, 0, len(rawMessages))
	for _, item := range rawMessages {
		msgMap, ok := item.(map[string]interface{})
		if !ok {
			return nil, "Invalid message format."
		}
		role, _ := msgMap["role"].(string)
		if role != "user" && role != "assistant" {
			return nil, "Only user and assistant messages are allowed in public demo."
		}
		content, ok := msgMap["content"].(string)
		if !ok || strings.TrimSpace(content) == "" {
			return nil, "Only non-empty text messages are allowed in public demo."
		}
		totalRunes += utf8.RuneCountInString(content)
		if totalRunes > publicPlaygroundMaxContentRunes {
			return nil, "Prompt is too long for public demo. Please sign up for free API credits."
		}
		sanitizedMessages = append(sanitizedMessages, map[string]string{
			"role":    role,
			"content": content,
		})
	}

	maxTokens := publicPlaygroundMaxOutputTokens
	if reqMax, ok := req["max_tokens"].(float64); ok && reqMax >= 1 && int(reqMax) < maxTokens {
		maxTokens = int(reqMax)
	}

	cleanReq := map[string]interface{}{
		"model":      targetModel,
		"messages":   sanitizedMessages,
		"max_tokens": maxTokens,
	}
	if isStream, _ := req["stream"].(bool); isStream {
		cleanReq["stream"] = true
		cleanReq["stream_options"] = map[string]interface{}{"include_usage": true}
	}
	if temp, ok := req["temperature"].(float64); ok && temp >= 0 && temp <= 2 {
		cleanReq["temperature"] = temp
	}
	return cleanReq, ""
}

func PublicPlayground(c *gin.Context) {
	var newAPIError *types.NewAPIError

	defer func() {
		if newAPIError != nil {
			c.JSON(newAPIError.StatusCode, gin.H{
				"error": newAPIError.ToOpenAIError(),
			})
		}
	}()

	// 0. Check auto-ban, circuit breaker, and same-site browser Origin
	if middleware.IsIPBanned(c) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if isPublicPlaygroundCircuitOpen(c.Request.Context()) {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{
				"message": "Public demo is temporarily paused due to high demand. Please sign up to claim $0.20 free credit!",
				"type":    "rate_limit_error",
				"param":   "",
				"code":    "rate_limit_exceeded",
			},
		})
		c.Abort()
		return
	}
	if !isAllowedPublicPlaygroundOrigin(c.GetHeader("Origin")) {
		middleware.RecordAbuseViolation(c, "playground_invalid_origin")
		c.JSON(http.StatusForbidden, gin.H{
			"error": gin.H{
				"message": "Public demo is only available from the APIVEL web playground. Please sign up for API access.",
				"type":    "invalid_request_error",
				"param":   "",
				"code":    "origin_not_allowed",
			},
		})
		c.Abort()
		return
	}

	// 1. Rate Limiting (IPv4 /32 & IPv6 /64: 5/24h; IPv6 /48: 15/24h; Global: 200/day)
	primaryKey := middleware.NormalizeRateLimitIP(c.ClientIP())
	subnet48Key := middleware.NormalizeRateLimitSubnet48(c.ClientIP())
	allowed := false
	limitMsg := "You have reached the limit of 5 free queries on the homepage. Please sign up to claim $0.20 free credit!"

	if common.RedisEnabled {
		ctx := context.Background()
		okPrimary, err := checkRedisFixedWindowLimit(ctx, "rateLimit:publicPlayground:v2:"+primaryKey, publicPlaygroundMaxPerIP, 24*time.Hour)
		if err != nil {
			common.SysLog("public playground rate limit error: " + err.Error())
		} else if okPrimary {
			allowed = true
			if subnet48Key != "" {
				ok48, err48 := checkRedisFixedWindowLimit(ctx, "rateLimit:publicPlayground:v2:48:"+subnet48Key, publicPlaygroundMaxPerIPv648, 24*time.Hour)
				if err48 != nil || !ok48 {
					allowed = false
				}
			}
			if allowed {
				globalKey := "rateLimit:publicPlayground:global:" + time.Now().UTC().Format("2006-01-02")
				okGlobal, errGlobal := checkRedisFixedWindowLimit(ctx, globalKey, publicPlaygroundGlobalDailyCap, 25*time.Hour)
				if errGlobal != nil || !okGlobal {
					allowed = false
					limitMsg = "Public demo daily capacity has been reached. Please sign up to claim $0.20 free credit!"
				}
			}
		}
	} else {
		publicInMemoryRateLimiter.Init(24 * time.Hour)
		allowed = publicInMemoryRateLimiter.Request("publicPlayground:v2:"+primaryKey, publicPlaygroundMaxPerIP, 86400)
	}

	if !allowed {
		middleware.RecordAbuseViolation(c, "playground_rate_limit")
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{
				"message": limitMsg,
				"type":    "rate_limit_error",
				"param":   "",
				"code":    "rate_limit_exceeded",
			},
		})
		c.Abort()
		return
	}

	// 2. Read and validate body size, Turnstile, model, and payload caps
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, publicPlaygroundMaxBodyBytes)
	bodyBytes, err := io.ReadAll(c.Request.Body)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		return
	}

	var req map[string]interface{}
	if err := common.Unmarshal(bodyBytes, &req); err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		return
	}

	if common.TurnstileCheckEnabled {
		turnstileToken := strings.TrimSpace(c.GetHeader("X-Turnstile-Token"))
		if turnstileToken == "" {
			turnstileToken = strings.TrimSpace(c.Query("turnstile"))
		}
		if turnstileToken == "" {
			if bodyToken, _ := req["turnstile"].(string); bodyToken != "" {
				turnstileToken = strings.TrimSpace(bodyToken)
			}
		}
		if ok, errMsg := middleware.VerifyTurnstileToken(c.Request.Context(), turnstileToken, c.ClientIP()); !ok {
			middleware.RecordAbuseViolation(c, "playground_turnstile_failed")
			c.JSON(http.StatusForbidden, gin.H{
				"error": gin.H{
					"message": errMsg,
					"type":    "invalid_request_error",
					"param":   "turnstile",
					"code":    "turnstile_failed",
				},
			})
			c.Abort()
			return
		}
	}

	modelVal, _ := req["model"].(string)
	modelMapping := map[string]string{
		"deepseek-v4.1-flash":         "deepseek-v4.1-flash",
		"deepseek-v4-flash":           "deepseek-v4.1-flash",
		"deepseek-flash":              "deepseek-v4.1-flash",
		"sensenova/deepseek-v4-flash": "deepseek-v4.1-flash",
		"qwen3.8-flash":               "qwen3.8-flash",
		"qwen-3.8-flash":              "qwen3.8-flash",
		"qwen-flash":                  "qwen3.8-flash",
		"glm-5.3-flash":               "glm-5.3-flash",
		"glm-5.3-flashx":              "glm-5.3-flash",
		"glm-flash":                   "glm-5.3-flash",
	}

	targetModel, ok := modelMapping[modelVal]
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{
				"message": "Only deepseek-v4.1-flash, qwen3.8-flash, and glm-5.3-flash models are allowed in public demo.",
				"type":    "invalid_request_error",
				"param":   "model",
				"code":    "model_not_allowed",
			},
		})
		c.Abort()
		return
	}

	cleanReq, errMsg := sanitizePublicPlaygroundRequest(req, targetModel)
	if errMsg != "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{
				"message": errMsg,
				"type":    "invalid_request_error",
				"param":   "messages",
				"code":    "invalid_request_payload",
			},
		})
		c.Abort()
		return
	}

	updatedBodyBytes, _ := common.Marshal(cleanReq)
	c.Request.Body = io.NopCloser(bytes.NewBuffer(updatedBodyBytes))
	c.Request.ContentLength = int64(len(updatedBodyBytes))

	// 3. Find or create guest user
	var guestUser model.User
	err = model.DB.Where("username = ?", "guest").First(&guestUser).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			guestUser = model.User{
				Username:    "guest",
				Password:    "guest-password-cannot-be-used-directly-123456",
				Role:        common.RoleCommonUser,
				Status:      common.UserStatusEnabled,
				DisplayName: "Guest User",
				Quota:       100000000, // Large quota, as it's system-managed
				Group:       "default",
			}
			if err := model.DB.Create(&guestUser).Error; err != nil {
				newAPIError = types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
				return
			}
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
			return
		}
	}

	if guestUser.Status != common.UserStatusEnabled {
		newAPIError = types.NewError(errors.New("guest user is banned"), types.ErrorCodeAccessDenied, types.ErrOptionWithSkipRetry())
		return
	}

	if !checkAndTripGuestDailyBudget(c.Request.Context(), guestUser.Id) {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{
				"message": "Public demo daily budget has been reached. Please sign up to claim $0.20 free credit!",
				"type":    "rate_limit_error",
				"param":   "",
				"code":    "rate_limit_exceeded",
			},
		})
		c.Abort()
		return
	}

	// 4. Find or create guest token
	var guestToken model.Token
	err = model.DB.Where("user_id = ? AND name = ?", guestUser.Id, "public-playground").First(&guestToken).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			guestToken = model.Token{
				UserId:         guestUser.Id,
				Name:           "public-playground",
				Key:            "sk-public-playground-guest-key-" + common.GetRandomString(8),
				Status:         common.TokenStatusEnabled,
				UnlimitedQuota: true,
				Group:          "default",
			}
			if err := model.DB.Create(&guestToken).Error; err != nil {
				newAPIError = types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
				return
			}
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
			return
		}
	}

	if guestToken.Status != common.TokenStatusEnabled {
		newAPIError = types.NewError(errors.New("guest token is disabled"), types.ErrorCodeAccessDenied, types.ErrOptionWithSkipRetry())
		return
	}

	// 5. Setup context using token
	userCache, err := model.GetUserCache(guestUser.Id)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		return
	}
	userCache.WriteContext(c)

	common.SetContextKey(c, constant.ContextKeyUsingGroup, guestToken.Group)
	err = middleware.SetupContextForToken(c, &guestToken)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		return
	}

	channel, _, err := service.CacheGetRandomSatisfiedChannel(&service.RetryParam{
		Ctx:        c,
		ModelName:  targetModel,
		TokenGroup: guestToken.Group,
		Retry:      common.GetPointer(3),
	})
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		return
	}
	if channel == nil {
		newAPIError = types.NewError(errors.New("no available channels for "+targetModel), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		return
	}

	common.SetContextKey(c, constant.ContextKeyOriginalModel, targetModel)
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
	newAPIError = middleware.SetupContextForSelectedChannel(c, channel, targetModel)
	if newAPIError != nil {
		return
	}

	c.Request.URL.Path = "/v1/chat/completions"

	// 6. Run Relay
	Relay(c, types.RelayFormatOpenAI)
}

func Playground(c *gin.Context) {
	var newAPIError *types.NewAPIError

	defer func() {
		if newAPIError != nil {
			c.JSON(newAPIError.StatusCode, gin.H{
				"error": newAPIError.ToOpenAIError(),
			})
		}
	}()

	useAccessToken := c.GetBool("use_access_token")
	if useAccessToken {
		newAPIError = types.NewError(errors.New("暂不支持使用 access token"), types.ErrorCodeAccessDenied, types.ErrOptionWithSkipRetry())
		return
	}

	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, nil, nil)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		return
	}

	userId := c.GetInt("id")

	// Write user context to ensure acceptUnsetRatio is available
	userCache, err := model.GetUserCache(userId)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		return
	}
	userCache.WriteContext(c)

	tempToken := &model.Token{
		UserId: userId,
		Name:   fmt.Sprintf("playground-%s", relayInfo.UsingGroup),
		Group:  relayInfo.UsingGroup,
	}
	_ = middleware.SetupContextForToken(c, tempToken)

	Relay(c, types.RelayFormatOpenAI)
}
