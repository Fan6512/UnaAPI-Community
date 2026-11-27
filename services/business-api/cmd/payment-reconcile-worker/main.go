package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	paymentmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/youqian"
)

func main() {
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run() error {
	verify := flag.Bool("verify-order", false, "verify and reconcile one existing order number read from stdin")
	flag.Parse()
	if strings.TrimSpace(os.Getenv("MYSQL_DSN")) == "" {
		return errors.New("MYSQL_DSN required")
	}
	read := func(name string) (string, error) {
		data, err := os.ReadFile(os.Getenv(name))
		if err != nil {
			return "", errors.New("payment credential file unavailable")
		}
		return strings.TrimSpace(string(data)), nil
	}
	url, err := read("YOUQIAN_CASHIER_URL_FILE")
	if err != nil {
		return err
	}
	key, err := read("YOUQIAN_MD5_KEY_FILE")
	if err != nil {
		return err
	}
	cfg := youqian.Config{CashierURL: url, MD5Key: key, AgentNo: os.Getenv("YOUQIAN_AGENT_NO"), MchNo: os.Getenv("YOUQIAN_MCH_NO")}
	ali, err := youqian.NewGateway(cfg, payment.MethodAlipay)
	if err != nil {
		return errors.New("invalid Youqian configuration")
	}
	wx, err := youqian.NewGateway(cfg, payment.MethodWechat)
	if err != nil {
		return errors.New("invalid Youqian configuration")
	}
	db, err := authmysql.Open(os.Getenv("MYSQL_DSN"))
	if err != nil {
		return errors.New("payment database unavailable")
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	repo := paymentmysql.New(db)
	svc, err := payment.NewService(repo, map[payment.PaymentMethod]string{payment.MethodAlipay: payment.ChannelYouqianMain, payment.MethodWechat: payment.ChannelYouqianMain}, ali, wx)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *verify {
		verifyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 66))
		if err != nil || len(data) > 65 {
			return errors.New("invalid order input")
		}
		order, err := repo.GetByOrderNo(verifyCtx, strings.TrimSpace(string(data)))
		if err != nil || order.PaymentChannel != payment.ChannelYouqianMain {
			return errors.New("verification order unavailable")
		}
		result, err := svc.QueryOrderStatus(verifyCtx, order.UserID, order.OrderNo)
		if err != nil {
			return errors.New("authenticated reconciliation failed; order retained for retry")
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"status_before": order.Status, "status_after": result.Status, "amount_fen": result.Amount, "payment_method": result.PaymentMethod, "credited_at_present": result.CreditedAt != nil})
	}
	cursor := ""
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		pageCtx, cancel := context.WithTimeout(ctx, 55*time.Second)
		orders, err := repo.ScanUncredited(pageCtx, cursor, 100)
		if err == nil {
			checked, credited, failed := payment.ReconcileOrders(pageCtx, svc, orders)
			log.Printf("payment reconciliation checked=%d credited=%d failed=%d", checked, credited, failed)
			cursor = nextCursor(cursor, orders, checked)
		} else {
			log.Print("payment reconciliation scan failed; retry next interval")
		}
		cancel()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func nextCursor(previous string, orders []payment.Order, checked int) string {
	if len(orders) == 0 || (checked == len(orders) && len(orders) < 100) {
		return ""
	}
	if checked == 0 {
		return previous
	}
	return orders[checked-1].OrderNo
}
