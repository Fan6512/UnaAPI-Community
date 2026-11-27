package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenPaymentGatewaysAllowsDormantProductionDeployment(t *testing.T) {
	t.Setenv("PAYMENT_ENABLED_METHODS", "")
	t.Setenv("PAYMENT_CHANNELS", "")
	gateways, defaults, err := openPaymentGateways(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(gateways) != 0 {
		t.Fatalf("gateways=%d, want 0", len(gateways))
	}
	if len(defaults) != 0 {
		t.Fatal("dormant payment defaults must be empty")
	}
}

func TestOpenPaymentGatewaysRejectsUnverifiedAndInvalidChannels(t *testing.T) {
	for _, tc := range []struct{ name, methods, channels, alipay, wechat string }{
		{"youqian_closed", "alipay,wechat", "youqian_main", "youqian_main", "youqian_main"},
		{"missing_default", "alipay,wechat", "alipay_main,wechat_main", "", "wechat_main"},
		{"unregistered", "alipay,wechat", "", "alipay_main", "wechat_main"},
		{"wrong_method", "alipay,wechat", "alipay_main,wechat_main", "wechat_main", "wechat_main"},
		{"unknown", "", "unknown", "", ""},
		{"duplicate", "", "alipay_main,alipay_main", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PAYMENT_ENABLED_METHODS", tc.methods)
			t.Setenv("PAYMENT_CHANNELS", tc.channels)
			t.Setenv("PAYMENT_ALIPAY_CHANNEL", tc.alipay)
			t.Setenv("PAYMENT_WECHAT_CHANNEL", tc.wechat)
			t.Setenv("YOUQIAN_CASHIER_URL_FILE", "")
			if _, _, err := openPaymentGateways(true); err == nil {
				t.Fatal("invalid payment configuration accepted")
			}
		})
	}
}

func TestOpenYouqianRegistersBothMethodsWithCredentials(t *testing.T) {
	dir := t.TempDir()
	urlFile, keyFile := filepath.Join(dir, "cashier"), filepath.Join(dir, "key")
	if err := os.WriteFile(urlFile, []byte("https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=test-only"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, []byte("test-key"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAYMENT_ENABLED_METHODS", "alipay,wechat")
	t.Setenv("PAYMENT_CHANNELS", "youqian_main")
	t.Setenv("PAYMENT_ALIPAY_CHANNEL", "youqian_main")
	t.Setenv("PAYMENT_WECHAT_CHANNEL", "youqian_main")
	t.Setenv("YOUQIAN_CASHIER_URL_FILE", urlFile)
	t.Setenv("YOUQIAN_MD5_KEY_FILE", keyFile)
	t.Setenv("YOUQIAN_AGENT_NO", "test-agent")
	t.Setenv("YOUQIAN_MCH_NO", "test-merchant")
	gateways, defaults, err := openPaymentGateways(true)
	if err != nil || len(gateways) != 2 || len(defaults) != 2 {
		t.Fatalf("gateways=%d defaults=%d err=%v", len(gateways), len(defaults), err)
	}
}
