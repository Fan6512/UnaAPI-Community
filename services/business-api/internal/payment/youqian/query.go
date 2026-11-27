package youqian

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
)

const queryURL = "https://mgt.cardinfo.com.cn/api/openapi/mch/queryOrder"

func newQueryClient() *http.Client {
	return &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			TLSHandshakeTimeout:   3 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (g *Gateway) QueryOrder(ctx context.Context, orderNo string) (payment.GatewayOrder, error) {
	if orderNo == "" || len(orderNo) > 64 || strings.TrimSpace(orderNo) != orderNo {
		return payment.GatewayOrder{}, payment.ErrValidation
	}
	params := map[string]string{
		"version": "1.0", "signType": "MD5", "agentNo": g.config.AgentNo,
		"mchOrderNo": orderNo,
	}
	// 正式只读联调已验证 reqTime 为数字型 Unix 毫秒。
	reqTime := time.Now().UnixMilli()
	params["reqTime"] = strconv.FormatInt(reqTime, 10)
	sign, err := SignMD5(params, g.config.MD5Key)
	if err != nil {
		return payment.GatewayOrder{}, payment.ErrInvalidSignature
	}
	body, err := json.Marshal(map[string]any{
		"version": params["version"], "signType": params["signType"], "agentNo": params["agentNo"],
		"mchOrderNo": orderNo, "reqTime": reqTime, "sign": sign,
	})
	if err != nil {
		return payment.GatewayOrder{}, payment.ErrValidation
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, queryURL, bytes.NewReader(body))
	if err != nil {
		return payment.GatewayOrder{}, payment.ErrValidation
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.client.Do(req)
	if err != nil {
		return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
	}
	envelope, err := queryEnvelope(raw)
	if err != nil {
		return payment.GatewayOrder{}, err
	}
	// code/msg 不参与签名；仅接口成功不能证明订单已支付。
	if string(envelope["code"]) != "0" {
		return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
	}
	dataRaw, present := envelope["data"]
	if !present {
		// No remote payment fact is available; keep local state without claiming an upstream status.
		slog.WarnContext(ctx, "payment query unavailable", "event", "payment_query_data_missing", "gateway", g.Channel())
		return payment.GatewayOrder{}, payment.ErrQueryUnavailable
	}
	data, err := callbackParams(dataRaw)
	if err != nil {
		return payment.GatewayOrder{}, err
	}
	if _, exists := data["sign"]; exists {
		return payment.GatewayOrder{}, payment.ErrValidation
	}
	var receivedSign string
	if json.Unmarshal(envelope["sign"], &receivedSign) != nil {
		return payment.GatewayOrder{}, payment.ErrInvalidSignature
	}
	data["sign"] = receivedSign
	if VerifyMD5(data, g.config.MD5Key) != nil {
		return payment.GatewayOrder{}, payment.ErrInvalidSignature
	}
	if data["mchOrderNo"] != orderNo || data["mchNo"] != g.config.MchNo {
		return payment.GatewayOrder{}, payment.ErrValidation
	}
	if agent, exists := data["agentNo"]; exists && agent != g.config.AgentNo {
		return payment.GatewayOrder{}, payment.ErrValidation
	}
	amount, err := callbackAmountCents(data["amount"])
	if err != nil {
		return payment.GatewayOrder{}, err
	}
	result := payment.GatewayOrder{Amount: amount, RawData: string(raw)}
	switch data["state"] {
	case "0", "1":
		result.State = payment.GatewayStatePending
	case "2":
		result.State = payment.GatewayStatePaid
		result.PaymentMethod = MethodForWayCode(data["wayCode"])
		result.TransactionID = data["payOrderId"]
		if result.PaymentMethod == "" || strings.TrimSpace(result.TransactionID) == "" || len(result.TransactionID) > 128 {
			return payment.GatewayOrder{}, payment.ErrValidation
		}
		result.PaidAt, err = time.ParseInLocation("2006-01-02 15:04:05", data["successTime"], time.FixedZone("Asia/Shanghai", 8*60*60))
		if err != nil {
			return payment.GatewayOrder{}, payment.ErrValidation
		}
		result.PaidAt = result.PaidAt.UTC()
	case "3", "4", "5", "6":
		// 尚未实测终止/退款状态；保留原单，交由后续专门核对。
		return payment.GatewayOrder{}, payment.ErrGatewayUnavailable
	default:
		return payment.GatewayOrder{}, payment.ErrValidation
	}
	return result, nil
}

func queryEnvelope(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return nil, payment.ErrValidation
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		name, err := d.Token()
		if err != nil {
			return nil, payment.ErrValidation
		}
		key, ok := name.(string)
		if !ok {
			return nil, payment.ErrValidation
		}
		if _, exists := fields[key]; exists {
			return nil, payment.ErrValidation
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, payment.ErrValidation
		}
		fields[key] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, payment.ErrValidation
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, payment.ErrValidation
	}
	return fields, nil
}
