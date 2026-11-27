package auth

import (
	"context"
	"strings"
)

type requestIDContextKey struct{}

// withRequestID 将请求标识透传给外部服务适配器，用于关联应用日志和供应商日志。
func withRequestID(ctx context.Context, requestID string) context.Context {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDContextKey{}, requestID)
}

func requestIDFromContext(ctx context.Context) string {
	value, _ := ctx.Value(requestIDContextKey{}).(string)
	return strings.TrimSpace(value)
}
