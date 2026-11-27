# 微信登录与邮箱补绑 UI 接口标准

状态：`implementation in progress / 默认关闭`

## 用户可见流程

1. 当 `NEXT_PUBLIC_WECHAT_LOGIN_ENABLED=false` 时，登录页点击微信按钮显示“微信登录正在准备中，暂未上线”，不请求 OAuth；启用后调用 `GET /api/auth/wechat/start?return=/console`。
2. 微信回调由同源 BFF 处理，成功后设置 HttpOnly UnaAPI 会话并跳转 `return`。
3. 首次微信登录得到 `login_methods=["wechat"]`；账号设置页显示“绑定邮箱”。
4. 绑定邮箱需要发送验证码，再提交验证码和新密码；成功后 `login_methods=["wechat","email"]`。
5. `wechat_only` 状态隐藏修改密码和忘记密码入口，并对直接 API 调用返回稳定错误码。
6. `email_and_wechat` 状态允许 step-up 后解绑或更换微信；更换必须先验证新微信。
7. 后续前端在首次充值前提示未绑定邮箱/未设置密码的风险；提示不阻断充值。

## BFF 接口

| 方法 | 路径 | 结果 |
|---|---|---|
| GET | `/api/auth/wechat/start?return=` | 302 到微信扫码地址；校验安全 return path |
| GET | `/api/auth/wechat/callback?code=&state=` | 消费一次性 state，设置 HttpOnly cookies，302 控制台 |
| POST | `/api/auth/email/bind-code` | 已登录用户发送邮箱验证码 |
| POST | `/api/auth/email/bind` | `{email, verification_code, password}`，验证并设置密码 |
| POST | `/api/auth/wechat/change/start` | 已绑定邮箱用户发起更换，要求 step-up |
| GET | `/api/auth/wechat/change/callback` | 验证新微信后原子替换旧身份 |
| DELETE | `/api/auth/wechat` | 仅 `email_and_wechat` 且 step-up 后可用 |

## 稳定错误码

`OAUTH_STATE_INVALID`、`OAUTH_UNAVAILABLE`、`WECHAT_UNIONID_REQUIRED`、`EMAIL_BIND_REQUIRED`、`EMAIL_ALREADY_BOUND`、`PASSWORD_LOGIN_UNAVAILABLE`、`WECHAT_UNBIND_REQUIRES_EMAIL`、`WECHAT_IDENTITY_CONFLICT`、`STEP_UP_REQUIRED`。

## 前端安全要求

- 不把 code、state、UnionID、微信 access token 写入 localStorage、URL 持久状态或普通日志。
- BFF 只转发稳定字段，拒绝上游多余 token；return path 仅允许同源绝对路径。
- 所有接口均需覆盖 loading、过期、冲突、取消和服务不可用状态。

## 状态标记

- 已完成：Redis state 持久化与原子消费、默认关闭开关、缺少 unionid 拒绝、首登建号基础、唯一身份表设计。
- 待实现：首次充值前邮箱风险提示、邮箱补绑、密码边界、step-up 解绑/更换、BFF 接口与页面状态。
- 待测试：并发绑定、重复 state、重复 unionid、邮箱冲突、解绑最后入口、真实微信回调。
