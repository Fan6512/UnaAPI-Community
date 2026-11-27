package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	paymentgopay "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/gopay"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/youqian"
)

func openPaymentGateways(production bool) ([]payment.Gateway, map[payment.PaymentMethod]string, error) {
	enabled := splitCSV(os.Getenv("PAYMENT_ENABLED_METHODS"))
	defaults := make(map[payment.PaymentMethod]string, len(enabled))
	seen := make(map[string]bool)
	for _, method := range enabled {
		method = strings.ToLower(strings.TrimSpace(method))
		if seen[method] {
			return nil, nil, fmt.Errorf("duplicate payment method %q", method)
		}
		seen[method] = true
		switch payment.PaymentMethod(method) {
		case payment.MethodAlipay:
			defaults[payment.MethodAlipay] = strings.TrimSpace(os.Getenv("PAYMENT_ALIPAY_CHANNEL"))
		case payment.MethodWechat:
			defaults[payment.MethodWechat] = strings.TrimSpace(os.Getenv("PAYMENT_WECHAT_CHANNEL"))
		default:
			return nil, nil, fmt.Errorf("unsupported payment method %q", method)
		}
		if defaults[payment.PaymentMethod(method)] == "" {
			return nil, nil, fmt.Errorf("payment channel is required for %s", method)
		}
	}
	if production && (!seen[string(payment.MethodAlipay)] || !seen[string(payment.MethodWechat)]) {
		if len(enabled) != 0 {
			return nil, nil, errors.New("production must enable both alipay and wechat payment methods")
		}
	}
	// 注册渠道与接新单的默认渠道分开：切换默认后，原渠道仍可处理已创建订单。
	channels := splitCSV(os.Getenv("PAYMENT_CHANNELS"))
	registered := make(map[string]bool, len(channels))
	for _, channel := range channels {
		if registered[channel] {
			return nil, nil, errors.New("duplicate payment channel")
		}
		registered[channel] = true
		if channel != payment.ChannelAlipayMain && channel != payment.ChannelWechatMain && channel != payment.ChannelYouqianMain {
			return nil, nil, errors.New("unsupported payment channel")
		}
	}
	for method, channel := range defaults {
		if !registered[channel] || (channel != payment.ChannelYouqianMain && ((method == payment.MethodAlipay && channel != payment.ChannelAlipayMain) || (method == payment.MethodWechat && channel != payment.ChannelWechatMain))) {
			return nil, nil, errors.New("payment default channel is not registered for this method")
		}
	}
	gateways := make([]payment.Gateway, 0, len(channels))
	for _, channel := range channels {
		if channel == payment.ChannelYouqianMain {
			cashierURL, err := readSecretFile("YOUQIAN_CASHIER_URL_FILE")
			if err != nil {
				return nil, nil, err
			}
			key, err := readSecretFile("YOUQIAN_MD5_KEY_FILE")
			if err != nil {
				return nil, nil, err
			}
			for _, method := range []payment.PaymentMethod{payment.MethodAlipay, payment.MethodWechat} {
				g, err := youqian.NewGateway(youqian.Config{CashierURL: strings.TrimSpace(cashierURL), MD5Key: strings.TrimSpace(key), AgentNo: strings.TrimSpace(os.Getenv("YOUQIAN_AGENT_NO")), MchNo: strings.TrimSpace(os.Getenv("YOUQIAN_MCH_NO"))}, method)
				if err != nil {
					return nil, nil, errors.New("invalid Youqian configuration")
				}
				gateways = append(gateways, g)
			}
			continue
		}
		var gateway payment.Gateway
		var err error
		if channel == payment.ChannelAlipayMain {
			gateway, err = openAlipayGateway()
		} else {
			gateway, err = openWechatGateway()
		}
		if err != nil {
			return nil, nil, err
		}
		gateways = append(gateways, gateway)
	}
	return gateways, defaults, nil
}

func openAlipayGateway() (payment.Gateway, error) {
	privateKey, err := readSecretFile("ALIPAY_PRIVATE_KEY_FILE")
	if err != nil {
		return nil, err
	}
	cfg := paymentgopay.AlipayConfig{AppID: strings.TrimSpace(os.Getenv("ALIPAY_APP_ID")), PrivateKey: privateKey, IsProd: boolEnv("ALIPAY_PRODUCTION", true), NotifyURL: strings.TrimSpace(os.Getenv("ALIPAY_NOTIFY_URL")), Subject: env("PAYMENT_SUBJECT", "UnaAPI 余额充值")}
	certFiles := []string{strings.TrimSpace(os.Getenv("ALIPAY_APP_CERT_FILE")), strings.TrimSpace(os.Getenv("ALIPAY_ROOT_CERT_FILE")), strings.TrimSpace(os.Getenv("ALIPAY_PUBLIC_CERT_FILE"))}
	if certFiles[0] != "" || certFiles[1] != "" || certFiles[2] != "" {
		if certFiles[0] == "" || certFiles[1] == "" || certFiles[2] == "" {
			return nil, errors.New("ALIPAY_APP_CERT_FILE, ALIPAY_ROOT_CERT_FILE and ALIPAY_PUBLIC_CERT_FILE must be configured together")
		}
		if cfg.AppCert, err = readFile(certFiles[0]); err != nil {
			return nil, err
		}
		if cfg.AlipayRootCert, err = readFile(certFiles[1]); err != nil {
			return nil, err
		}
		if cfg.AlipayPublicCert, err = readFile(certFiles[2]); err != nil {
			return nil, err
		}
	} else {
		if cfg.AlipayPublicKey, err = readSecretFile("ALIPAY_PUBLIC_KEY_FILE"); err != nil {
			return nil, err
		}
	}
	gateway, err := paymentgopay.NewAlipayGateway(cfg)
	if err != nil {
		return nil, fmt.Errorf("initialize alipay gateway: %w", err)
	}
	return gateway, nil
}

func openWechatGateway() (payment.Gateway, error) {
	privateKey, err := readSecretFile("WECHAT_PAY_PRIVATE_KEY_FILE")
	if err != nil {
		return nil, err
	}
	gateway, err := paymentgopay.NewWechatGateway(paymentgopay.WechatConfig{AppID: strings.TrimSpace(os.Getenv("WECHAT_PAY_APP_ID")), MchID: strings.TrimSpace(os.Getenv("WECHAT_PAY_MCH_ID")), SerialNo: strings.TrimSpace(os.Getenv("WECHAT_PAY_SERIAL_NO")), APIv3Key: strings.TrimSpace(os.Getenv("WECHAT_PAY_API_V3_KEY")), PrivateKey: privateKey, NotifyURL: strings.TrimSpace(os.Getenv("WECHAT_PAY_NOTIFY_URL")), Description: env("PAYMENT_SUBJECT", "UnaAPI 余额充值")})
	if err != nil {
		return nil, fmt.Errorf("initialize wechat gateway: %w", err)
	}
	return gateway, nil
}
func readSecretFile(envName string) (string, error) {
	file := strings.TrimSpace(os.Getenv(envName))
	if file == "" {
		return "", fmt.Errorf("%s is required", envName)
	}
	return readFile(file)
}
func readFile(file string) (string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read payment credential file %q: %w", file, err)
	}
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", fmt.Errorf("payment credential file %q is empty", file)
	}
	return value, nil
}
