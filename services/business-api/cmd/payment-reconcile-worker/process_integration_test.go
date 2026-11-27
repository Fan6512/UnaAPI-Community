package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	paymentmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/youqian"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/rechargecode"
)

func TestPaymentWorkerProcessSignedQueryRecovery(t *testing.T) {
	dsn, binary := os.Getenv("MYSQL_TEST_DSN"), os.Getenv("PAYMENT_WORKER_BINARY")
	if runtime.GOOS != "linux" || dsn == "" || binary == "" {
		t.Skip("requires isolated Linux MYSQL_TEST_DSN and PAYMENT_WORKER_BINARY")
	}
	addresses, err := net.LookupHost("mgt.cardinfo.com.cn")
	if err != nil || len(addresses) != 1 || addresses[0] != "127.0.0.1" {
		t.Fatal("requires isolated hosts mapping mgt.cardinfo.com.cn to 127.0.0.1")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var database string
	var count int
	if err := db.QueryRow("SELECT DATABASE()").Scan(&database); err != nil || !strings.HasPrefix(database, "unaapi_p0_") {
		t.Fatal("requires fresh isolated unaapi_p0_ database")
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM payment_orders").Scan(&count); err != nil || count != 0 {
		t.Fatal("requires migrated database without payment orders")
	}
	dir := t.TempDir()
	write := func(name, value string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "isolated payment test"}, DNSNames: []string{"mgt.cardinfo.com.cn"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caFile := write("fake-ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	cfg := youqian.Config{CashierURL: "https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=test-only", MD5Key: "synthetic-key", AgentNo: "synthetic-agent", MchNo: "synthetic-merchant"}
	var stage atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/openapi/mch/queryOrder" {
			t.Error("unexpected fake-channel request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.UseNumber()
		var body map[string]any
		if err := decoder.Decode(&body); err != nil {
			t.Error("invalid query body")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		params := make(map[string]string, len(body))
		for name, value := range body {
			params[name] = fmt.Sprint(value)
		}
		if youqian.VerifyMD5(params, cfg.MD5Key) != nil || params["agentNo"] != cfg.AgentNo || params["mchOrderNo"] == "" {
			t.Error("invalid authenticated query request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if stage.Load() == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "SUCCESS"})
			return
		}
		data := map[string]string{"mchOrderNo": params["mchOrderNo"], "mchNo": cfg.MchNo, "agentNo": cfg.AgentNo, "amount": "100", "state": "1"}
		if stage.Load() == 2 {
			data["state"], data["wayCode"], data["payOrderId"], data["successTime"] = "2", "WX_JSAPI", "synthetic:"+params["mchOrderNo"], "2026-10-25 15:00:00"
		}
		sign, err := youqian.SignMD5(data, cfg.MD5Key)
		if err != nil {
			t.Error("cannot sign fake response")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "SUCCESS", "data": data, "sign": sign})
	}))
	server.Listener.Close()
	server.Listener, err = net.Listen("tcp", "127.0.0.1:443")
	if err != nil {
		t.Fatal("requires exclusive loopback port 443 in isolated container:", err)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	defer server.Close()
	ctx := context.Background()
	execute := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func() string {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			t.Fatal(err)
		}
		return hex.EncodeToString(raw[:])
	}
	ali, _ := youqian.NewGateway(cfg, payment.MethodAlipay)
	wx, _ := youqian.NewGateway(cfg, payment.MethodWechat)
	svc, err := payment.NewService(paymentmysql.New(db), map[payment.PaymentMethod]string{payment.MethodAlipay: payment.ChannelYouqianMain, payment.MethodWechat: payment.ChannelYouqianMain}, ali, wx)
	if err != nil {
		t.Fatal(err)
	}
	var orders []payment.Order
	for _, kind := range []string{"recharge", "recharge_code"} {
		user := id()
		execute("INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'user','active','ready')", user, user+"@synthetic.invalid", "synthetic")
		execute("INSERT INTO wallets(id,user_id,balance,freeze_balance,promo_balance,rebate_eligible_balance,version) VALUES(?,?,0,0,0,0,1)", id(), user)
		var order payment.Order
		if kind == "recharge_code" {
			code, codeErr := rechargecode.New(db).Change(ctx, user, "create")
			if codeErr != nil {
				t.Fatal(codeErr)
			}
			order, _, err = svc.CreateCodeOrder(ctx, user, code.ID, payment.MethodScan, 100)
			if err == nil {
				_, err = rechargecode.New(db).Change(ctx, user, "disable")
			}
		} else {
			order, err = svc.CreateOrder(ctx, user, payment.MethodScan, 100)
		}
		if err != nil {
			t.Fatal(err)
		}
		execute("UPDATE payment_orders SET expire_at='2020-01-01 00:00:00' WHERE id=?", order.ID)
		orders = append(orders, order)
	}
	urlFile, keyFile := write("cashier-url", cfg.CashierURL), write("md5-key", cfg.MD5Key)
	runScan := func(expected string) {
		t.Helper()
		read, output, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer read.Close()
		command := exec.Command(binary)
		command.Stdout, command.Stderr = output, output
		command.Env = append(os.Environ(), "MYSQL_DSN="+dsn, "YOUQIAN_CASHIER_URL_FILE="+urlFile, "YOUQIAN_MD5_KEY_FILE="+keyFile, "YOUQIAN_AGENT_NO="+cfg.AgentNo, "YOUQIAN_MCH_NO="+cfg.MchNo, "SSL_CERT_FILE="+caFile)
		if err := command.Start(); err != nil {
			output.Close()
			t.Fatal(err)
		}
		output.Close()
		defer command.Process.Kill()
		wait := make(chan error, 1)
		go func() { wait <- command.Wait() }()
		lines := make(chan string, 32)
		go func() {
			defer close(lines)
			scanner := bufio.NewScanner(read)
			for scanner.Scan() {
				lines <- scanner.Text()
			}
		}()
		deadline := time.NewTimer(20 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case line, open := <-lines:
				if !open {
					t.Fatal("worker exited before expected scan")
				}
				t.Log(line)
				if !strings.Contains(line, expected) {
					continue
				}
				if err := command.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-wait:
					if err != nil {
						t.Fatal("worker failed graceful stop:", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("worker did not stop after SIGTERM")
				}
				return
			case <-deadline.C:
				t.Fatal("worker did not finish expected scan")
			}
		}
	}
	for phase := int32(0); phase < 3; phase++ {
		stage.Store(phase)
		credited := 0
		if phase == 2 {
			credited = 2
		}
		runScan(fmt.Sprintf("checked=2 credited=%d failed=0", credited))
		for _, order := range orders {
			got, err := paymentmysql.New(db).GetByOrderNo(ctx, order.OrderNo)
			want := payment.StatusPending
			if phase == 2 {
				want = payment.StatusCredited
			}
			if err != nil || got.Status != want {
				t.Fatalf("phase=%d status=%s want=%s err=%v", phase, got.Status, want, err)
			}
		}
	}
	runScan("checked=0 credited=0 failed=0")
	for _, order := range orders {
		var source, activity, recharge, balance, eligible string
		var transactions, events, funds int
		if err := db.QueryRow("SELECT COUNT(*),MIN(funding_source),MIN(JSON_UNQUOTE(JSON_EXTRACT(sources,'$.activity'))),MIN(JSON_UNQUOTE(JSON_EXTRACT(sources,'$.recharge'))) FROM transactions WHERE transaction_no=? AND user_id=?", "payment:"+order.OrderNo, order.UserID).Scan(&transactions, &source, &activity, &recharge); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT CAST(balance AS CHAR),CAST(rebate_eligible_balance AS CHAR) FROM wallets WHERE user_id=?", order.UserID).Scan(&balance, &eligible); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM outbox_events o JOIN wallets w ON w.id=o.aggregate_id WHERE w.user_id=? AND o.event_type='wallet.balance.changed'", order.UserID).Scan(&events); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM payment_order_funds WHERE order_id=?", order.ID).Scan(&funds); err != nil {
			t.Fatal(err)
		}
		if transactions != 1 || events != 1 || balance != "1.0000" {
			t.Fatalf("duplicate/missing credit: transactions=%d events=%d balance=%s", transactions, events, balance)
		}
		if order.BusinessType == "recharge_code" {
			if source != "redemption_code" || activity != "1.0000" || recharge != "0.0000" || eligible != "0.0000" || funds != 0 {
				t.Fatal("code payment credited to wrong funds source")
			}
		} else if source != "payment" || activity != "0.0000" || recharge != "1.0000" || eligible != "1.0000" || funds != 1 {
			t.Fatal("ordinary payment changed funding semantics")
		}
	}
}
