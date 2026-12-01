package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
)

type turnstileCheckResponse struct {
	Success bool `json:"success"`
}

// VerifyTurnstileToken validates a single-use Cloudflare Turnstile token via Redis/memory SETNX and siteverify.
func VerifyTurnstileToken(ctx context.Context, token string, clientIP string) (bool, string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return false, "Turnstile token 为空"
	}

	hasher := sha256.New()
	hasher.Write([]byte(token))
	tokenHash := hex.EncodeToString(hasher.Sum(nil))
	usedKey := "turnstile:used:" + tokenHash

	// 1. Atomic SETNX Check
	if common.RedisEnabled && common.RDB != nil {
		set, err := common.RDB.SetNX(ctx, usedKey, clientIP, 5*time.Minute).Result()
		if err == nil && !set {
			return false, "Turnstile token 已被使用，请刷新重试！"
		}
	} else {
		if !common.InMemoryRateLimiterInstance.SetNX(usedKey, 5*time.Minute) {
			return false, "Turnstile token 已被使用，请刷新重试！"
		}
	}

	rollback := func() {
		if common.RedisEnabled && common.RDB != nil {
			common.RDB.Del(ctx, usedKey)
		} else {
			common.InMemoryRateLimiterInstance.Delete(usedKey)
		}
	}

	// 2. Verify with Cloudflare
	rawRes, err := http.PostForm("https://challenges.cloudflare.com/turnstile/v0/siteverify", url.Values{
		"secret":   {common.TurnstileSecretKey},
		"response": {token},
		"remoteip": {clientIP},
	})
	if err != nil {
		rollback()
		return false, "人机验证服务网络异常，请重试"
	}
	defer rawRes.Body.Close()

	var res turnstileCheckResponse
	if err := common.DecodeJson(rawRes.Body, &res); err != nil || !res.Success {
		rollback()
		return false, "Turnstile 校验失败，请刷新重试！"
	}
	return true, ""
}

// TurnstileCheck middleware for registration, email verification, password reset endpoints
// Enforces one-time token consumption via SETNX instead of bypassable session cookies
func TurnstileCheck() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !common.TurnstileCheckEnabled {
			c.Next()
			return
		}

		response := strings.TrimSpace(c.Query("turnstile"))
		if response == "" {
			response = strings.TrimSpace(c.PostForm("turnstile"))
		}

		ok, errMsg := VerifyTurnstileToken(c.Request.Context(), response, c.ClientIP())
		if !ok {
			if strings.Contains(errMsg, "网络异常") {
				logger.LogError(c, "Turnstile HTTP error")
			}
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": errMsg,
			})
			c.Abort()
			return
		}

		c.Next()
	}
}
