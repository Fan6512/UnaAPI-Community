package gopay

import (
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	wechat "github.com/go-pay/gopay/wechat/v3"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"
)

func cryptoMust(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func signature(t *testing.T, key *rsa.PrivateKey, data string) string {
	t.Helper()
	h := sha256.Sum256([]byte(data))
	s, e := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, h[:])
	cryptoMust(t, e)
	return base64.StdEncoding.EncodeToString(s)
}

type offlineGateway struct{ payment.Gateway }

func (g offlineGateway) CreatePayment(context.Context, payment.Order) (payment.PaymentIntent, error) {
	return payment.PaymentIntent{PaymentURL: "https://example.invalid/fake"}, nil
}
func TestOfflinePaymentCryptoFixtures(t *testing.T) {
	// Public deterministic test fixture only; never usable as a merchant credential.
	prime := func(label string) *big.Int {
		a := sha512.Sum512([]byte(label + "-a"))
		b := sha512.Sum512([]byte(label + "-b"))
		raw := append(a[:], b[:]...)
		raw[0] |= 128
		raw[len(raw)-1] |= 1
		p := new(big.Int).SetBytes(raw)
		for !p.ProbablyPrime(32) {
			p.Add(p, big.NewInt(2))
		}
		return p
	}
	p, q := prime("unaapi-offline-p"), prime("unaapi-offline-q")
	phi := new(big.Int).Mul(new(big.Int).Sub(p, big.NewInt(1)), new(big.Int).Sub(q, big.NewInt(1)))
	key := &rsa.PrivateKey{PublicKey: rsa.PublicKey{N: new(big.Int).Mul(p, q), E: 65537}, D: new(big.Int).ModInverse(big.NewInt(65537), phi), Primes: []*big.Int{p, q}}
	cryptoMust(t, key.Validate())
	certTemplate := &x509.Certificate{SerialNumber: big.NewInt(4242), Subject: pkix.Name{CommonName: "UnaAPI synthetic platform"}, NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), KeyUsage: x509.KeyUsageDigitalSignature}
	cert, e := x509.CreateCertificate(rand.Reader, certTemplate, certTemplate, &key.PublicKey, key)
	cryptoMust(t, e)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})
	pub, e := x509.MarshalPKIXPublicKey(&key.PublicKey)
	cryptoMust(t, e)
	ali := &AlipayGateway{certificateMode: true, config: AlipayConfig{AppID: "fixture-app", AlipayPublicCert: string(certPEM)}}
	cfg := WechatConfig{AppID: "fixture-app", MchID: "fixture-merchant", APIv3Key: "0123456789abcdef0123456789abcdef"}
	client := &wechat.ClientV3{}
	client.SnCertMap.Store("fixture-serial", &key.PublicKey)
	wx := &WechatGateway{client: client, config: cfg}
	plainAli := &AlipayGateway{config: AlipayConfig{AppID: "fixture-app", AlipayPublicKey: base64.StdEncoding.EncodeToString(pub)}}
	for _, tc := range []struct {
		name string
		g    payment.Gateway
	}{{"alipay_rsa2", plainAli}, {"alipay_certificate", ali}, {"wechat_platform_aes_gcm", wx}} {
		t.Run(tc.name, func(t *testing.T) {
			w := wallet.NewMemoryRepository()
			repo := payment.NewMemoryRepository(w)
			service, e := payment.NewService(repo, map[payment.PaymentMethod]string{tc.g.Method(): tc.g.Channel()}, offlineGateway{tc.g})
			cryptoMust(t, e)
			order, e := service.CreateOrder(context.Background(), "fixture-owner", tc.g.Method(), 100)
			cryptoMust(t, e)
			request := func(mode string) *http.Request {
				orderNo := order.OrderNo
				amount := 100
				if mode == "order" {
					orderNo = "unknown-fixture-order"
				}
				if mode == "amount" {
					amount = 200
				}
				if tc.g.Method() == payment.MethodAlipay {
					v := url.Values{"app_id": {"fixture-app"}, "out_trade_no": {orderNo}, "trade_no": {"fixture-transaction"}, "total_amount": {"1.00"}, "gmt_payment": {"2026-10-14 10:00:00"}, "trade_status": {"TRADE_SUCCESS"}, "sign_type": {"RSA2"}}
					if amount == 200 {
						v.Set("total_amount", "2.00")
					}
					keys := []string{}
					for k := range v {
						if k != "sign_type" {
							keys = append(keys, k)
						}
					}
					sort.Strings(keys)
					parts := []string{}
					for _, k := range keys {
						parts = append(parts, k+"="+v.Get(k))
					}
					v.Set("sign", signature(t, key, strings.Join(parts, "&")))
					if mode == "signature" {
						v.Set("total_amount", "3.00")
					}
					r := httptest.NewRequest("POST", "/", strings.NewReader(v.Encode()))
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					return r
				}
				payload, _ := json.Marshal(map[string]any{"appid": cfg.AppID, "mchid": cfg.MchID, "out_trade_no": orderNo, "transaction_id": "fixture-transaction", "trade_state": "SUCCESS", "success_time": "2026-10-14T10:00:00+08:00", "amount": map[string]any{"total": amount, "currency": "CNY"}})
				block, e := aes.NewCipher([]byte(cfg.APIv3Key))
				cryptoMust(t, e)
				aead, e := cipher.NewGCM(block)
				cryptoMust(t, e)
				nonce := "fixture12345"
				aad := "transaction"
				encrypted := aead.Seal(nil, []byte(nonce), payload, []byte(aad))
				if mode == "ciphertext" {
					encrypted[0] ^= 1
				}
				body, _ := json.Marshal(map[string]any{"id": "fixture-event", "event_type": "TRANSACTION.SUCCESS", "resource_type": "encrypt-resource", "resource": map[string]any{"algorithm": "AEAD_AES_256_GCM", "nonce": nonce, "associated_data": aad, "ciphertext": base64.StdEncoding.EncodeToString(encrypted)}})
				timestamp := "1791943200"
				headerNonce := "fixture-header-nonce"
				sign := signature(t, key, timestamp+"\n"+headerNonce+"\n"+string(body)+"\n")
				if mode == "signature" {
					sign = signature(t, key, "wrong-body")
				}
				r := httptest.NewRequest("POST", "/", strings.NewReader(string(body)))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Wechatpay-Timestamp", timestamp)
				r.Header.Set("Wechatpay-Nonce", headerNonce)
				r.Header.Set("Wechatpay-Signature", sign)
				r.Header.Set("Wechatpay-Serial", "fixture-serial")
				if mode == "serial" {
					r.Header.Set("Wechatpay-Serial", "wrong-serial")
				}
				return r
			}
			modes := []string{"signature", "amount", "order"}
			if tc.g.Method() == payment.MethodWechat {
				modes = append(modes, "serial", "ciphertext")
			}
			for _, mode := range modes {
				if e = service.HandleNotification(context.Background(), tc.g.Channel(), tc.g.Method(), request(mode)); e == nil {
					t.Fatalf("accepted invalid %s", mode)
				}
				got, e := repo.GetByOrderNo(context.Background(), order.OrderNo)
				cryptoMust(t, e)
				if got.Status != payment.StatusPending {
					t.Fatalf("invalid %s changed state", mode)
				}
				if _, e = w.GetOrderFunds(context.Background(), order.ID); e == nil {
					t.Fatalf("invalid %s created funds", mode)
				}
			}
			cryptoMust(t, service.HandleNotification(context.Background(), tc.g.Channel(), tc.g.Method(), request("valid")))
			cryptoMust(t, service.HandleNotification(context.Background(), tc.g.Channel(), tc.g.Method(), request("valid")))
			funds, e := w.GetOrderFunds(context.Background(), order.ID)
			cryptoMust(t, e)
			if funds.Credited != 10000 {
				t.Fatal("crypto callback credit mismatch")
			}
		})
	}
}
