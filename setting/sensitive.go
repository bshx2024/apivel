package setting

import (
	"os"
	"strings"
)

var CheckSensitiveEnabled = true
var CheckSensitiveOnPromptEnabled = true

// SeeAPIModerationEnabled enables inbound prompt safety screening via SeeAPI text-nsfw-filter.
var SeeAPIModerationEnabled = true
var SeeAPIKey = ""
var SeeAPIBaseURL = "https://api.seeapi.com"
var SeeAPITextModel = "text-nsfw-filter"
var SeeAPIFailOpen = true

//var CheckSensitiveOnCompletionEnabled = true

// StopOnSensitiveEnabled 如果检测到敏感词，是否立刻停止生成，否则替换敏感词
var StopOnSensitiveEnabled = true

// StreamCacheQueueLength 流模式缓存队列长度，0表示无缓存
var StreamCacheQueueLength = 0

// SensitiveWords 敏感词
// var SensitiveWords []string
var SensitiveWords = []string{
	"test_sensitive",
}

func SensitiveWordsToString() string {
	return strings.Join(SensitiveWords, "\n")
}

func SensitiveWordsFromString(s string) {
	SensitiveWords = []string{}
	sw := strings.Split(s, "\n")
	for _, w := range sw {
		w = strings.TrimSpace(w)
		if w != "" {
			SensitiveWords = append(SensitiveWords, w)
		}
	}
}

func ShouldCheckPromptSensitive() bool {
	return CheckSensitiveEnabled && CheckSensitiveOnPromptEnabled
}

func GetSeeAPIKey() string {
	if k := strings.TrimSpace(SeeAPIKey); k != "" {
		return k
	}
	return strings.TrimSpace(os.Getenv("SEEAPI_API_KEY"))
}

func ShouldCheckSeeAPIModeration() bool {
	return CheckSensitiveEnabled && SeeAPIModerationEnabled && GetSeeAPIKey() != ""
}

//func ShouldCheckCompletionSensitive() bool {
//	return CheckSensitiveEnabled && CheckSensitiveOnCompletionEnabled
//}
