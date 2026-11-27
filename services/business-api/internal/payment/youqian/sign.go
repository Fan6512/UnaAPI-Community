package youqian

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
)

var ErrSignature = errors.New("invalid payment signature")

// SignMD5 签名标量参数；查单响应只传 data 内字段，保留原始数值文本。
func SignMD5(params map[string]string, key string) (string, error) {
	if key == "" {
		return "", ErrSignature
	}
	parts := make([]string, 0, len(params))
	seen := make(map[string]bool, len(params))
	for name, value := range params {
		if name == "sign" || value == "" {
			continue
		}
		lower := strings.ToLower(name)
		if name == "" || strings.ContainsAny(name, "=&") || seen[lower] {
			return "", ErrSignature
		}
		seen[lower] = true
		parts = append(parts, name+"="+value+"&")
	}
	sort.Slice(parts, func(i, j int) bool { return strings.ToLower(parts[i]) < strings.ToLower(parts[j]) })
	// MD5 是服务商协议要求，签名原文包含密钥，不得写入日志。
	digest := md5.Sum([]byte(strings.Join(parts, "") + "key=" + key))
	return strings.ToUpper(hex.EncodeToString(digest[:])), nil
}

func VerifyMD5(params map[string]string, key string) error {
	sign, err := SignMD5(params, key)
	if err != nil || subtle.ConstantTimeCompare([]byte(sign), []byte(params["sign"])) != 1 {
		return ErrSignature
	}
	return nil
}
