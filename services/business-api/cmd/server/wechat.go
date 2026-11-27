package main

import (
	"os"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
)

func openWeChatClient() auth.WeChatClient {
	appID, secret := strings.TrimSpace(os.Getenv("WECHAT_APP_ID")), strings.TrimSpace(os.Getenv("WECHAT_APP_SECRET"))
	if appID == "" || secret == "" {
		return nil
	}
	return auth.HTTPWeChatClient{AppID: appID, AppSecret: secret}
}
