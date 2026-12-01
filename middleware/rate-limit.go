package middleware

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const (
	autoBanViolationWindow    = 60 * time.Second
	autoBanViolationThreshold = 10
	autoBanDuration           = 24 * time.Hour
)

// NormalizeRateLimitIP collapses IPv6 addresses to their /64 prefix so /64 rotation cannot bypass IP rate limits.
func NormalizeRateLimitIP(clientIP string) string {
	trimmed := strings.TrimSpace(clientIP)
	ip := net.ParseIP(trimmed)
	if ip == nil {
		return trimmed
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// NormalizeRateLimitSubnet48 returns the /48 prefix for IPv6 addresses, or "" for IPv4.
func NormalizeRateLimitSubnet48(clientIP string) string {
	ip := net.ParseIP(strings.TrimSpace(clientIP))
	if ip == nil || ip.To4() != nil {
		return ""
	}
	return ip.Mask(net.CIDRMask(48, 128)).String() + "/48"
}

// EmitSecurityAlert logs a structured security alert and optionally posts to SECURITY_ALERT_WEBHOOK.
func EmitSecurityAlert(title string, detail string) {
	common.SysLog(fmt.Sprintf("[SECURITY ALERT] %s | %s", title, detail))
	webhook := strings.TrimSpace(os.Getenv("SECURITY_ALERT_WEBHOOK"))
	if webhook == "" {
		return
	}
	go func() {
		payload, _ := common.Marshal(map[string]string{
			"title":   title,
			"detail":  detail,
			"service": "apivel-new-api",
			"time":    time.Now().UTC().Format(time.RFC3339),
		})
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Post(webhook, "application/json", bytes.NewReader(payload))
		if err == nil && resp != nil {
			_ = resp.Body.Close()
		}
	}()
}

// IsIPBanned reports whether the normalized IP (/64 for IPv6) is currently auto-banned in Redis.
func IsIPBanned(c *gin.Context) bool {
	if !common.RedisEnabled || common.RDB == nil {
		return false
	}
	normIP := NormalizeRateLimitIP(c.ClientIP())
	exists, err := common.RDB.Exists(c.Request.Context(), "ban:ip:"+normIP).Result()
	return err == nil && exists > 0
}

// RecordAbuseViolation tracks repeated 403/429 violations and auto-bans the normalized IP for 24h after threshold.
func RecordAbuseViolation(c *gin.Context, reason string) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx := c.Request.Context()
	normIP := NormalizeRateLimitIP(c.ClientIP())
	vKey := "abuse:violations:" + normIP
	count, err := common.RDB.Incr(ctx, vKey).Result()
	if err != nil {
		return
	}
	if count == 1 {
		_ = common.RDB.Expire(ctx, vKey, autoBanViolationWindow).Err()
	}
	if count == autoBanViolationThreshold {
		_ = common.RDB.Set(ctx, "ban:ip:"+normIP, reason, autoBanDuration).Err()
		EmitSecurityAlert("Auto-banned abusive IP/subnet for 24h", fmt.Sprintf("ip=%s raw=%s reason=%s", normIP, c.ClientIP(), reason))
	}
}

var timeFormat = "2006-01-02T15:04:05.000Z"

var inMemoryRateLimiter common.InMemoryRateLimiter

var defNext = func(c *gin.Context) {
	c.Next()
}

func redisRateLimiter(c *gin.Context, maxRequestNum int, duration int64, mark string) {
	ctx := context.Background()
	rdb := common.RDB
	key := "rateLimit:" + mark + NormalizeRateLimitIP(c.ClientIP())
	listLength, err := rdb.LLen(ctx, key).Result()
	if err != nil {
		fmt.Println(err.Error())
		c.Status(http.StatusInternalServerError)
		c.Abort()
		return
	}
	if listLength < int64(maxRequestNum) {
		rdb.LPush(ctx, key, time.Now().Format(timeFormat))
		rdb.Expire(ctx, key, common.RateLimitKeyExpirationDuration)
	} else {
		oldTimeStr, _ := rdb.LIndex(ctx, key, -1).Result()
		oldTime, err := time.Parse(timeFormat, oldTimeStr)
		if err != nil {
			fmt.Println(err)
			c.Status(http.StatusInternalServerError)
			c.Abort()
			return
		}
		nowTimeStr := time.Now().Format(timeFormat)
		nowTime, err := time.Parse(timeFormat, nowTimeStr)
		if err != nil {
			fmt.Println(err)
			c.Status(http.StatusInternalServerError)
			c.Abort()
			return
		}
		// time.Since will return negative number!
		// See: https://stackoverflow.com/questions/50970900/why-is-time-since-returning-negative-durations-on-windows
		if int64(nowTime.Sub(oldTime).Seconds()) < duration {
			rdb.Expire(ctx, key, common.RateLimitKeyExpirationDuration)
			c.Status(http.StatusTooManyRequests)
			c.Abort()
			return
		} else {
			rdb.LPush(ctx, key, time.Now().Format(timeFormat))
			rdb.LTrim(ctx, key, 0, int64(maxRequestNum-1))
			rdb.Expire(ctx, key, common.RateLimitKeyExpirationDuration)
		}
	}
}

func memoryRateLimiter(c *gin.Context, maxRequestNum int, duration int64, mark string) {
	key := mark + NormalizeRateLimitIP(c.ClientIP())
	if !inMemoryRateLimiter.Request(key, maxRequestNum, duration) {
		c.Status(http.StatusTooManyRequests)
		c.Abort()
		return
	}
}

func rateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	if common.RedisEnabled {
		return func(c *gin.Context) {
			redisRateLimiter(c, maxRequestNum, duration, mark)
		}
	} else {
		// It's safe to call multi times.
		inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
		return func(c *gin.Context) {
			memoryRateLimiter(c, maxRequestNum, duration, mark)
		}
	}
}

func isExemptWebPath(c *gin.Context) bool {
	path := c.Request.URL.Path
	if strings.HasPrefix(path, "/wallet/paypal-callback") ||
		strings.HasPrefix(path, "/wallet/stripe-callback") ||
		strings.HasPrefix(path, "/wallet/callback") ||
		strings.HasPrefix(path, "/oauth/") ||
		strings.HasPrefix(path, "/sign-up") ||
		strings.HasPrefix(path, "/register") ||
		strings.HasPrefix(path, "/pricing") ||
		strings.HasPrefix(path, "/login") ||
		strings.HasPrefix(path, "/favicon") {
		return true
	}
	rawQuery := c.Request.URL.RawQuery
	if strings.Contains(rawQuery, "utm_source=apivale_blog") || strings.Contains(rawQuery, "redirect=") {
		return true
	}
	return false
}

func GlobalWebRateLimit() func(c *gin.Context) {
	if common.GlobalWebRateLimitEnable {
		limiter := rateLimitFactory(common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration, "GW")
		return func(c *gin.Context) {
			if isExemptWebPath(c) {
				c.Next()
				return
			}
			limiter(c)
		}
	}
	return defNext
}

func GlobalAPIRateLimit() func(c *gin.Context) {
	if common.GlobalApiRateLimitEnable {
		return rateLimitFactory(common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration, "GA")
	}
	return defNext
}

func CriticalRateLimit() func(c *gin.Context) {
	var inner func(c *gin.Context)
	if common.CriticalRateLimitEnable {
		inner = rateLimitFactory(common.CriticalRateLimitNum, common.CriticalRateLimitDuration, "CT")
	} else {
		inner = defNext
	}
	return func(c *gin.Context) {
		if IsIPBanned(c) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		inner(c)
	}
}

func DownloadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(common.DownloadRateLimitNum, common.DownloadRateLimitDuration, "DW")
}

func UploadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(common.UploadRateLimitNum, common.UploadRateLimitDuration, "UP")
}

// userRateLimitFactory creates a rate limiter keyed by authenticated user ID
// instead of client IP, making it resistant to proxy rotation attacks.
// Must be used AFTER authentication middleware (UserAuth).
func userRateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	if common.RedisEnabled {
		return func(c *gin.Context) {
			userId := c.GetInt("id")
			if userId == 0 {
				c.Status(http.StatusUnauthorized)
				c.Abort()
				return
			}
			key := fmt.Sprintf("rateLimit:%s:user:%d", mark, userId)
			userRedisRateLimiter(c, maxRequestNum, duration, key)
		}
	}
	// It's safe to call multi times.
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	return func(c *gin.Context) {
		userId := c.GetInt("id")
		if userId == 0 {
			c.Status(http.StatusUnauthorized)
			c.Abort()
			return
		}
		key := fmt.Sprintf("%s:user:%d", mark, userId)
		if !inMemoryRateLimiter.Request(key, maxRequestNum, duration) {
			c.Status(http.StatusTooManyRequests)
			c.Abort()
			return
		}
	}
}

// userRedisRateLimiter is like redisRateLimiter but accepts a pre-built key
// (to support user-ID-based keys).
func userRedisRateLimiter(c *gin.Context, maxRequestNum int, duration int64, key string) {
	ctx := context.Background()
	rdb := common.RDB
	listLength, err := rdb.LLen(ctx, key).Result()
	if err != nil {
		fmt.Println(err.Error())
		c.Status(http.StatusInternalServerError)
		c.Abort()
		return
	}
	if listLength < int64(maxRequestNum) {
		rdb.LPush(ctx, key, time.Now().Format(timeFormat))
		rdb.Expire(ctx, key, common.RateLimitKeyExpirationDuration)
	} else {
		oldTimeStr, _ := rdb.LIndex(ctx, key, -1).Result()
		oldTime, err := time.Parse(timeFormat, oldTimeStr)
		if err != nil {
			fmt.Println(err)
			c.Status(http.StatusInternalServerError)
			c.Abort()
			return
		}
		nowTimeStr := time.Now().Format(timeFormat)
		nowTime, err := time.Parse(timeFormat, nowTimeStr)
		if err != nil {
			fmt.Println(err)
			c.Status(http.StatusInternalServerError)
			c.Abort()
			return
		}
		if int64(nowTime.Sub(oldTime).Seconds()) < duration {
			rdb.Expire(ctx, key, common.RateLimitKeyExpirationDuration)
			c.Status(http.StatusTooManyRequests)
			c.Abort()
			return
		} else {
			rdb.LPush(ctx, key, time.Now().Format(timeFormat))
			rdb.LTrim(ctx, key, 0, int64(maxRequestNum-1))
			rdb.Expire(ctx, key, common.RateLimitKeyExpirationDuration)
		}
	}
}

// SearchRateLimit returns a per-user rate limiter for search endpoints.
// Configurable via SEARCH_RATE_LIMIT_ENABLE / SEARCH_RATE_LIMIT / SEARCH_RATE_LIMIT_DURATION.
func SearchRateLimit() func(c *gin.Context) {
	if !common.SearchRateLimitEnable {
		return defNext
	}
	return userRateLimitFactory(common.SearchRateLimitNum, common.SearchRateLimitDuration, "SR")
}

// PaymentRateLimit returns a dedicated per-user rate limiter for payment and topup endpoints.
// Configurable via PAYMENT_RATE_LIMIT_ENABLE / PAYMENT_RATE_LIMIT / PAYMENT_RATE_LIMIT_DURATION.
func PaymentRateLimit() func(c *gin.Context) {
	if !common.PaymentRateLimitEnable {
		return defNext
	}
	return userRateLimitFactory(common.PaymentRateLimitNum, common.PaymentRateLimitDuration, "PAY")
}

// TokenKeyRateLimit returns a dedicated per-user rate limiter for querying token/channel keys.
// Configurable via TOKEN_KEY_RATE_LIMIT_ENABLE / TOKEN_KEY_RATE_LIMIT / TOKEN_KEY_RATE_LIMIT_DURATION.
func TokenKeyRateLimit() func(c *gin.Context) {
	if !common.TokenKeyRateLimitEnable {
		return defNext
	}
	return userRateLimitFactory(common.TokenKeyRateLimitNum, common.TokenKeyRateLimitDuration, "TK")
}

