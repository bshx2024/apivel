package middleware

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
)

const (
	EmailVerificationRateLimitMark = "EV"
	EmailVerificationMaxRequests   = 2   // 30秒内最多2次
	EmailVerificationDuration      = 30  // 30秒时间窗口
	EmailGlobalMaxRequests         = 30  // 全站10分钟内最多30次邮件验证（保护SMTP信誉）
	EmailGlobalDuration            = 600 // 10分钟全站窗口
	EmailDomainMaxRequests         = 2   // 高风险公共邮箱5分钟内最多2次
	EmailDomainDuration            = 300 // 5分钟单域名窗口
)

func redisEmailVerificationRateLimiter(c *gin.Context) {
	ctx := context.Background()
	rdb := common.RDB
	if rdb == nil {
		memoryEmailVerificationRateLimiter(c)
		return
	}

	// 1. 全站全局外发邮件预算熔断（防集中发信炸爆 SMTP 信誉）
	globalKey := "emailVerification:global:window"
	globalCount, err := rdb.Incr(ctx, globalKey).Result()
	if err == nil {
		if globalCount == 1 {
			_ = rdb.Expire(ctx, globalKey, time.Duration(EmailGlobalDuration)*time.Second).Err()
		}
		if globalCount > int64(EmailGlobalMaxRequests) {
			common.SysLog(fmt.Sprintf("[ALERT] 全站10分钟外发邮件达到上限: %d 次，触发全局防刷保护", globalCount))
			c.JSON(http.StatusTooManyRequests, gin.H{
				"success": false,
				"message": "系统邮件验证服务当前繁忙，请稍后重试，或直接使用上方 Google / GitHub 快捷登录",
			})
			c.Abort()
			return
		}
	}

	// 2. 针对高频机刷采购域名（Outlook, Hotmail等）实施全站单域名频控
	rawEmail := strings.ToLower(strings.TrimSpace(c.Query("email")))
	parts := strings.Split(rawEmail, "@")
	if len(parts) == 2 {
		domain := parts[1]
		if domain == "outlook.com" || domain == "hotmail.com" || domain == "live.com" || domain == "msn.com" {
			domainKey := "emailVerification:domain:" + domain
			domainCount, dErr := rdb.Incr(ctx, domainKey).Result()
			if dErr == nil {
				if domainCount == 1 {
					_ = rdb.Expire(ctx, domainKey, time.Duration(EmailDomainDuration)*time.Second).Err()
				}
				if domainCount > int64(EmailDomainMaxRequests) {
					common.SysLog(fmt.Sprintf("[ALERT] %s 5分钟内密集申请验证码 %d 次，触发域名级频控", domain, domainCount))
					c.JSON(http.StatusTooManyRequests, gin.H{
						"success": false,
						"message": "该邮箱服务商当前验证请求较多，请稍后重试，或直接使用 Google / GitHub 快捷登录",
					})
					c.Abort()
					return
				}
			}
		}
	}

	// 3. 单 IP 限速保护
	key := "emailVerification:" + EmailVerificationRateLimitMark + ":" + c.ClientIP()
	count, err := rdb.Incr(ctx, key).Result()
	if err != nil {
		// fallback
		memoryEmailVerificationRateLimiter(c)
		return
	}

	// 第一次设置键时设置过期时间
	if count == 1 {
		_ = rdb.Expire(ctx, key, time.Duration(EmailVerificationDuration)*time.Second).Err()
	}

	// 检查是否超出限制
	if count <= int64(EmailVerificationMaxRequests) {
		c.Next()
		return
	}

	// 获取剩余等待时间
	ttl, err := rdb.TTL(ctx, key).Result()
	waitSeconds := int64(EmailVerificationDuration)
	if err == nil && ttl > 0 {
		waitSeconds = int64(ttl.Seconds())
	}

	c.JSON(http.StatusTooManyRequests, gin.H{
		"success": false,
		"message": fmt.Sprintf("发送过于频繁，请等待 %d 秒后再试", waitSeconds),
	})
	c.Abort()
}

func memoryEmailVerificationRateLimiter(c *gin.Context) {
	key := EmailVerificationRateLimitMark + ":" + c.ClientIP()

	if !inMemoryRateLimiter.Request(key, EmailVerificationMaxRequests, EmailVerificationDuration) {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"success": false,
			"message": "发送过于频繁，请稍后再试",
		})
		c.Abort()
		return
	}

	c.Next()
}

func EmailVerificationRateLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if common.RedisEnabled {
			redisEmailVerificationRateLimiter(c)
		} else {
			inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
			memoryEmailVerificationRateLimiter(c)
		}
	}
}
