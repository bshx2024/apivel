package middleware

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

// CheckGlobalRegisterVelocity 检查全站突发注册脉冲速率 (Redis 滑动窗口秒级熔断)
func CheckGlobalRegisterVelocity(c *gin.Context) error {
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}

	ctx := context.Background()
	now := time.Now().Unix()
	key := "reg:velocity:sliding_window"

	// 1. 统计最近 60 秒内的全站注册尝试数
	count60s, err := common.RDB.ZCount(ctx, key, fmt.Sprintf("%d", now-60), "+inf").Result()
	if err == nil && count60s >= 3 {
		common.SysLog(fmt.Sprintf("[ALERT] 全站60秒内注册频次突发: %d 次，触发全局瞬时熔断保护", count60s))
		return errors.New("系统当前正在进行流量负载保护，请稍后重试或使用 Google/GitHub 快捷登录")
	}

	// 2. 统计最近 300 秒（5分钟）内的全站注册尝试数
	count300s, err := common.RDB.ZCount(ctx, key, fmt.Sprintf("%d", now-300), "+inf").Result()
	if err == nil && count300s >= 6 {
		common.SysLog(fmt.Sprintf("[ALERT] 全站5分钟内注册频次激增: %d 次，触发全局频控熔断保护", count300s))
		return errors.New("系统注册繁忙，请稍后重试或使用 Google/GitHub 快捷登录")
	}

	return nil
}

// RecordGlobalRegisterVelocity 记录注册尝试到全站滑动窗口
func RecordGlobalRegisterVelocity(c *gin.Context) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx := context.Background()
	now := time.Now().Unix()
	key := "reg:velocity:sliding_window"

	member := fmt.Sprintf("%d_%s_%s", now, c.ClientIP(), common.GetRandomString(6))
	common.RDB.ZAdd(ctx, key, &redis.Z{
		Score:  float64(now),
		Member: member,
	})
	// 清除 10 分钟前的陈旧数据，防止内存堆积
	common.RDB.ZRemRangeByScore(ctx, key, "-inf", fmt.Sprintf("%d", now-600))
	common.RDB.Expire(ctx, key, 10*time.Minute)
}

// CheckRegisterIPRateLimit verifies if registration is allowed for client's IP subnet
func CheckRegisterIPRateLimit(c *gin.Context) error {
	// 前置检查全站全局注册突发熔断
	if err := CheckGlobalRegisterVelocity(c); err != nil {
		return err
	}

	if !common.RegisterIPRateLimitEnabled {
		return nil
	}

	clientIP := c.ClientIP()
	subnetKey := common.GetIPSubnetKey(clientIP)
	redisKey := "reg:limit:subnet:" + subnetKey

	duration := common.RegisterIPRateLimitDuration // 86400s (24h)
	maxNum := 1

	if common.RedisEnabled {
		ctx := context.Background()
		rdb := common.RDB
		count, err := rdb.Get(ctx, redisKey).Int()
		if err == nil && count >= maxNum {
			return errors.New(common.TranslateMessage(c, i18n.MsgRegisterIPRateLimited))
		}
	} else {
		inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
		if !inMemoryRateLimiter.Request("reg:"+subnetKey, maxNum, duration) {
			return errors.New(common.TranslateMessage(c, i18n.MsgRegisterIPRateLimited))
		}
	}
	return nil
}

// RecordRegisterIPRateLimit records successful registration for client's IP subnet
func RecordRegisterIPRateLimit(c *gin.Context) {
	// 记录全站滑动窗口频次
	RecordGlobalRegisterVelocity(c)

	if !common.RegisterIPRateLimitEnabled {
		return
	}
	clientIP := c.ClientIP()
	subnetKey := common.GetIPSubnetKey(clientIP)
	redisKey := "reg:limit:subnet:" + subnetKey

	if common.RedisEnabled {
		ctx := context.Background()
		rdb := common.RDB
		rdb.Incr(ctx, redisKey)
		rdb.Expire(ctx, redisKey, time.Duration(common.RegisterIPRateLimitDuration)*time.Second)
	}
}
