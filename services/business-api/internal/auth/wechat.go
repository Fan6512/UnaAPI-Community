package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type HTTPWeChatClient struct {
	AppID, AppSecret string
	Client           *http.Client
}

func (c HTTPWeChatClient) ExchangeCode(ctx context.Context, code string) (WeChatProfile, error) {
	if strings.TrimSpace(c.AppID) == "" || strings.TrimSpace(c.AppSecret) == "" {
		return WeChatProfile{}, ErrOAuthUnavailable
	}
	u := "https://api.weixin.qq.com/sns/oauth2/access_token?appid=" + url.QueryEscape(c.AppID) + "&secret=" + url.QueryEscape(c.AppSecret) + "&code=" + url.QueryEscape(code) + "&grant_type=authorization_code"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return WeChatProfile{}, err
	}
	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return WeChatProfile{}, err
	}
	defer resp.Body.Close()
	var token struct {
		AccessToken string `json:"access_token"`
		OpenID      string `json:"openid"`
		UnionID     string `json:"unionid"`
		ErrCode     int    `json:"errcode"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&token); err != nil || resp.StatusCode/100 != 2 || token.ErrCode != 0 || token.AccessToken == "" {
		return WeChatProfile{}, fmt.Errorf("wechat token exchange failed")
	}
	return WeChatProfile{OpenID: token.OpenID, UnionID: token.UnionID}, nil
}
