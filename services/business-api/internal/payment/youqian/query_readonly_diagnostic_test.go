package youqian

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
)

var readonlyQueryProbe = flag.Bool("youqian-readonly-probe", false, "One explicitly authorized provider query; no service or settlement calls")
var probeIntentFile = flag.String("youqian-probe-intent-file", "", "New absolute private marker path; existing marker prevents replay")
var probeOrderHash = flag.String("youqian-probe-order-sha256", "", "Approved order SHA256; never pass the order or credentials in argv")

type queryProbeInput struct {
	Config      Config
	OrderNo     string
	AmountCents int64
}

type queryProbeReport struct {
	Stage        string          `json:"stage"`
	HTTP         int             `json:"http"`
	Calls        int             `json:"calls"`
	Checks       map[string]bool `json:"checks"`
	GatewayError string          `json:"gateway_error"`
}

// Test-only binary: the entry point calls Gateway.QueryOrder, never a payment service/repository.
func TestYouqianReadOnlyProbe(t *testing.T) {
	if !*readonlyQueryProbe {
		t.Skip("Live provider diagnostic requires separate exact authorization")
	}
	if flag.Lookup("test.run").Value.String() != "^TestYouqianReadOnlyProbe$" || flag.Lookup("test.count").Value.String() != "1" || !filepath.IsAbs(*probeIntentFile) {
		t.Fatal("PROBE_EXECUTION_FLAGS_INVALID")
	}
	var input queryProbeInput
	decoder := json.NewDecoder(io.LimitReader(os.Stdin, 16385))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		t.Fatal("PROBE_INPUT_INVALID")
	}
	digest := sha256.Sum256([]byte(input.OrderNo))
	if len(*probeOrderHash) != 64 || hex.EncodeToString(digest[:]) != *probeOrderHash || len(input.OrderNo) == 0 || len(input.OrderNo) > 64 || strings.TrimSpace(input.OrderNo) != input.OrderNo || input.AmountCents <= 0 || input.AmountCents > payment.MaxOrderAmountCents {
		t.Fatal("PROBE_APPROVED_ORDER_MISMATCH")
	}
	g, err := NewGateway(input.Config, payment.MethodAlipay)
	if err != nil {
		t.Fatal("PROBE_CONFIGURATION_INVALID")
	}
	marker, err := os.OpenFile(*probeIntentFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal("PROBE_ALREADY_ATTEMPTED_OR_MARKER_UNAVAILABLE")
	}
	if _, err := marker.WriteString("started; never replay automatically\n"); err != nil {
		marker.Close()
		t.Fatal("PROBE_MARKER_WRITE_FAILED")
	}
	if marker.Close() != nil {
		t.Fatal("PROBE_MARKER_CLOSE_FAILED")
	}
	report := runQueryProbe(g, input)
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		t.Fatal("PROBE_REPORT_WRITE_FAILED")
	}
}

func runQueryProbe(g *Gateway, input queryProbeInput) queryProbeReport {
	report := queryProbeReport{Stage: "TRANSPORT", Checks: make(map[string]bool)}
	transport := g.client.Transport
	g.client.Transport = queryTransport(func(req *http.Request) (*http.Response, error) {
		if report.Calls != 0 || req.Method != http.MethodPost || req.URL.String() != queryURL {
			return nil, errors.New("PROBE_REQUEST_LIMIT_OR_TARGET")
		}
		report.Calls++
		resp, err := transport.RoundTrip(req)
		if err != nil {
			return nil, errors.New("PROBE_TRANSPORT_FAILED")
		}
		report.HTTP = resp.StatusCode
		if resp.StatusCode != http.StatusOK {
			report.Stage = "HTTP_STATUS"
			return resp, nil
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		resp.Body.Close()
		if err != nil || len(raw) > 1<<20 {
			report.Stage = "BODY_UNREADABLE_OR_OVERSIZED"
			return nil, errors.New("PROBE_RESPONSE_BODY_INVALID")
		}
		report.Stage = inspectQueryProbe(raw, input, report.Checks)
		resp.Body = io.NopCloser(strings.NewReader(string(raw)))
		return resp, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := g.QueryOrder(ctx, input.OrderNo)
	switch {
	case err == nil:
		report.GatewayError = "NONE"
	case errors.Is(err, payment.ErrValidation):
		report.GatewayError = "VALIDATION"
	case errors.Is(err, payment.ErrInvalidSignature):
		report.GatewayError = "SIGNATURE"
	case errors.Is(err, payment.ErrQueryUnavailable):
		report.GatewayError = "QUERY_UNAVAILABLE"
	default:
		report.GatewayError = "UNAVAILABLE"
	}
	return report
}

// Diagnostics only: share strict decoders/signing; the original Gateway remains the acceptance oracle.
func inspectQueryProbe(raw []byte, input queryProbeInput, checks map[string]bool) string {
	envelope, err := queryEnvelope(raw)
	if err != nil {
		return "ENVELOPE_FORMAT"
	}
	checks["provider_code_zero"] = string(envelope["code"]) == "0"
	if !checks["provider_code_zero"] {
		return "PROVIDER_CODE"
	}
	dataRaw, present := envelope["data"]
	checks["data_present"] = present
	if !present {
		return "DATA_MISSING"
	}
	// Record shape only; never retain values or relax the real Gateway's validation.
	var shape any
	decoder := json.NewDecoder(bytes.NewReader(dataRaw))
	decoder.UseNumber()
	decodeErr := decoder.Decode(&shape)
	checks["data_json_decode_valid"] = decodeErr == nil
	if decodeErr != nil {
		return "DATA_JSON_DECODE_FAILED"
	}
	{
		switch value := shape.(type) {
		case nil:
			checks["data_is_null"] = true
		case string:
			checks["data_is_string"] = true
			checks["data_is_empty_string"] = value == ""
		case map[string]any:
			checks["data_is_object"] = true
			_, structureErr := queryEnvelope(envelope["data"])
			checks["data_object_structure_valid"] = structureErr == nil
			for _, field := range value {
				switch field.(type) {
				case bool:
					checks["data_contains_boolean"] = true
				case map[string]any, []any:
					checks["data_contains_nested_value"] = true
				}
			}
		default:
			checks["data_is_other_type"] = true
		}
	}
	if checks["data_is_null"] || checks["data_is_empty_string"] {
		var emptyDataSign string
		if json.Unmarshal(envelope["sign"], &emptyDataSign) == nil {
			checks["empty_data_matches_existing_signer"] = VerifyMD5(map[string]string{"sign": emptyDataSign}, input.Config.MD5Key) == nil
		}
	}
	data, err := callbackParams(envelope["data"])
	if err != nil {
		return "DATA_SCALAR_FORMAT"
	}
	if _, exists := data["sign"]; exists {
		return "UNEXPECTED_INNER_SIGNATURE"
	}
	var sign string
	if json.Unmarshal(envelope["sign"], &sign) != nil {
		return "SIGNATURE_FORMAT"
	}
	data["sign"] = sign
	checks["signature_valid"] = VerifyMD5(data, input.Config.MD5Key) == nil
	if !checks["signature_valid"] {
		return "SIGNATURE"
	}
	checks["order_match"] = data["mchOrderNo"] == input.OrderNo
	checks["merchant_match"] = data["mchNo"] == input.Config.MchNo
	if !checks["order_match"] || !checks["merchant_match"] {
		return "ORDER_OR_MERCHANT_MISMATCH"
	}
	agent, exists := data["agentNo"]
	checks["agent_match_or_absent"] = !exists || agent == input.Config.AgentNo
	if !checks["agent_match_or_absent"] {
		return "AGENT_MISMATCH"
	}
	amount, err := callbackAmountCents(data["amount"])
	checks["amount_valid_integer_cents"] = err == nil
	checks["amount_matches_local"] = err == nil && amount == input.AmountCents
	if err != nil {
		return "AMOUNT_FORMAT_OR_RANGE"
	}
	switch data["state"] {
	case "0", "1":
		return "AUTHENTICATED_PENDING"
	case "2":
		checks["paid_method_supported"] = MethodForWayCode(data["wayCode"]) != ""
		checks["paid_transaction_id_valid"] = strings.TrimSpace(data["payOrderId"]) != "" && len(data["payOrderId"]) <= 128
		if !checks["paid_method_supported"] || !checks["paid_transaction_id_valid"] {
			return "PAID_METHOD_OR_TRANSACTION"
		}
		_, err := time.ParseInLocation("2006-01-02 15:04:05", data["successTime"], time.FixedZone("Asia/Shanghai", 8*60*60))
		checks["paid_time_valid"] = err == nil
		if err != nil {
			return "PAID_TIME_FORMAT"
		}
		return "AUTHENTICATED_PAID_NOT_SETTLED"
	case "3", "4", "5", "6":
		return "UNSUPPORTED_TERMINAL_STATE"
	default:
		return "STATE_FORMAT_OR_UNKNOWN"
	}
}

func TestQueryProbeUsesRealGatewayAndRedacts(t *testing.T) {
	for _, tc := range []struct{ field, value, stage, category string }{
		{"state", "0", "AUTHENTICATED_PENDING", "NONE"},
		{"state", "1", "AUTHENTICATED_PENDING", "NONE"},
		{"state", "2", "AUTHENTICATED_PAID_NOT_SETTLED", "NONE"},
		{"state", "6", "UNSUPPORTED_TERMINAL_STATE", "UNAVAILABLE"},
		{"state", "unknown", "STATE_FORMAT_OR_UNKNOWN", "VALIDATION"},
		{"amount", "", "AMOUNT_FORMAT_OR_RANGE", "VALIDATION"},
		{"amount", "1.00", "AMOUNT_FORMAT_OR_RANGE", "VALIDATION"},
		{"amount", "200", "AUTHENTICATED_PAID_NOT_SETTLED", "NONE"},
		{"mchNo", "foreign-secret-merchant", "ORDER_OR_MERCHANT_MISMATCH", "VALIDATION"},
		{"mchOrderNo", "foreign-secret-order", "ORDER_OR_MERCHANT_MISMATCH", "VALIDATION"},
		{"agentNo", "foreign-secret-agent", "AGENT_MISMATCH", "VALIDATION"},
		{"wayCode", "unknown", "PAID_METHOD_OR_TRANSACTION", "VALIDATION"},
		{"successTime", "private-invalid-time", "PAID_TIME_FORMAT", "VALIDATION"},
	} {
		t.Run(fmt.Sprint(tc.field, "-", tc.value), func(t *testing.T) {
			g, _ := NewGateway(testConfig(), payment.MethodAlipay)
			data := callbackValues()
			data[tc.field] = tc.value
			g.client.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(queryBody(t, data)))}, nil
			})
			report := runQueryProbe(g, queryProbeInput{Config: testConfig(), OrderNo: "M0000000000000000001", AmountCents: 100})
			if report.Stage != tc.stage || report.GatewayError != tc.category || report.Calls != 1 {
				t.Fatalf("unexpected diagnostic: %+v", report)
			}
			if tc.field == "amount" && tc.value == "200" && report.Checks["amount_matches_local"] {
				t.Fatal("amount mismatch hidden")
			}
			raw, _ := json.Marshal(report)
			for _, secret := range []string{testConfig().MD5Key, testConfig().MchNo, "M0000000000000000001", "test-tx", "foreign-secret", "private-invalid-time"} {
				if strings.Contains(string(raw), secret) {
					t.Fatal("diagnostic leaked private data")
				}
			}
		})
	}
}

func TestQueryProbeRejectsUntrustedEnvelope(t *testing.T) {
	valid := queryBody(t, callbackValues())
	for _, tc := range []struct{ raw, stage, category string }{
		{`{"code":0,"code":0}`, "ENVELOPE_FORMAT", "VALIDATION"},
		{`{"code":0,"data":null}`, "DATA_SCALAR_FORMAT", "VALIDATION"},
		{strings.Replace(valid, `"code":0`, `"code":1`, 1), "PROVIDER_CODE", "UNAVAILABLE"},
		{strings.Replace(valid, `"amount":"100"`, `"amount":"101"`, 1), "SIGNATURE", "SIGNATURE"},
	} {
		g, _ := NewGateway(testConfig(), payment.MethodAlipay)
		g.client.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.raw))}, nil
		})
		report := runQueryProbe(g, queryProbeInput{Config: testConfig(), OrderNo: "M0000000000000000001", AmountCents: 100})
		if report.Stage != tc.stage || report.GatewayError != tc.category || report.Calls != 1 {
			t.Fatalf("untrusted response misclassified: %+v", report)
		}
	}
}

func TestQueryProbeRecordsOnlyMalformedDataShape(t *testing.T) {
	sign, _ := SignMD5(map[string]string{}, testConfig().MD5Key)
	for _, tc := range []struct{ data, shape string }{
		{`null`, "data_is_null"},
		{`""`, "data_is_empty_string"},
		{`"private-response"`, "data_is_string"},
		{`{"private-field":true}`, "data_contains_boolean"},
		{`{"private-field":{}}`, "data_contains_nested_value"},
		{`{"private-field":"a","private-field":"b"}`, "data_is_object"},
		{`[]`, "data_is_other_type"},
	} {
		raw := []byte(fmt.Sprintf(`{"code":0,"data":%s,"sign":%q}`, tc.data, sign))
		checks := map[string]bool{}
		stage := inspectQueryProbe(raw, queryProbeInput{Config: testConfig(), OrderNo: "M0000000000000000001", AmountCents: 100}, checks)
		if stage != "DATA_SCALAR_FORMAT" || !checks[tc.shape] {
			t.Fatalf("unexpected malformed-data diagnosis: %s %+v", stage, checks)
		}
		if (tc.data == `null` || tc.data == `""`) && !checks["empty_data_matches_existing_signer"] {
			t.Fatal("empty data signer result missing")
		}
		encoded, _ := json.Marshal(checks)
		if strings.Contains(string(encoded), "private-") || strings.Contains(string(encoded), sign) {
			t.Fatal("raw malformed response leaked")
		}
	}
}

func TestQueryProbeDistinguishesMissingFromNull(t *testing.T) {
	for _, tc := range []struct {
		body, stage, category string
		present, null         bool
	}{
		{`{"code":0}`, "DATA_MISSING", "QUERY_UNAVAILABLE", false, false},
		{`{"code":0,"data":null}`, "DATA_SCALAR_FORMAT", "VALIDATION", true, true},
		{`{"code":0,"data":""}`, "DATA_SCALAR_FORMAT", "VALIDATION", true, false},
		{`{"code":0,"data":1e10000}`, "DATA_SCALAR_FORMAT", "VALIDATION", true, false},
	} {
		g, _ := NewGateway(testConfig(), payment.MethodAlipay)
		g.client.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		report := runQueryProbe(g, queryProbeInput{Config: testConfig(), OrderNo: "M0000000000000000001", AmountCents: 100})
		_, recorded := report.Checks["data_present"]
		if !recorded || report.Stage != tc.stage || report.Checks["data_present"] != tc.present || report.Checks["data_is_null"] != tc.null || report.GatewayError != tc.category || report.Calls != 1 {
			t.Fatalf("missing/null classification lost: %+v", report)
		}
		if tc.present && !report.Checks["data_json_decode_valid"] {
			t.Fatal("valid numeric JSON misclassified due to float overflow")
		}
	}
}
