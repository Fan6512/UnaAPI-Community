// 本文件参考 NewAPI common/env.go，适配 UnaAPI 的 fail-fast 配置边界。
package config

import (
	"os"
	"strconv"
	"strings"
)

// String 返回去除空白后的环境变量；非法数值由调用方按生产策略处理。
func String(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func Int(name string, fallback int) (int, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback, err
	}
	return parsed, nil
}

func Bool(name string, fallback bool) (bool, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback, err
	}
	return parsed, nil
}
