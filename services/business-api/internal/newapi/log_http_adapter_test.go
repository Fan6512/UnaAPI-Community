package newapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
)

func TestLogHTTPAdapterAcceptsOptionalRequestID(t *testing.T) {
	for _, tc := range []struct {
		name       string
		field      string
		wantError  bool
		wantStored bool
	}{
		{name: "historical row"},
		{name: "request ID", field: `,"request_id":"20261014010203000000000abcd1234efgh5678"`},
		{name: "image request ID", field: `,"request_id":"20261014010203000000000abcd1234efgh5678","request_path":"/v1/images/generations"`, wantStored: true},
		{name: "unknown field", field: `,"unapproved_field":"value"`, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != billingLogPath || r.Header.Get("Authorization") != "Bearer "+testCredential || r.URL.Query().Get("type") != "2" {
					t.Errorf("unexpected billing log request")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"contract_version":"una-billing-logs.v1","data":[{"id":"00000000000000000001"` + tc.field + `,"created_at":1784419200,"token_id":"9","model_name":"deepseek-v4-flash","is_stream":false,"quota":"23.000000","latency_ms":1000,"status":"success"}],"next_cursor":null,"has_more":false}`))
			}))
			defer server.Close()
			adapter, err := NewLogHTTPAdapter(LogHTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential})
			if err != nil {
				t.Fatal(err)
			}
			page, err := adapter.ListBillingLogs(context.Background(), ingest.PageRequest{Start: time.Unix(1784419200, 0), End: time.Unix(1784419200, 0), Limit: 1})
			if tc.wantError {
				if !errors.Is(err, ErrInvalidResponse) {
					t.Fatalf("want strict decode rejection, got %v", err)
				}
				return
			}
			if err != nil || len(page.Rows) != 1 || page.Rows[0].ID != "00000000000000000001" {
				t.Fatalf("old/new billing row rejected: page=%+v err=%v", page, err)
			}
			parsed, err := ingest.ParseLogRow(page.Rows[0])
			if err != nil || parsed.Raw.ID != "00000000000000000001" || billing.SettlementTransactionNo(parsed.Raw.ID) != "bill:00000000000000000001" {
				t.Fatalf("request ID changed ingest or settlement key: parsed=%+v err=%v", parsed, err)
			}
			redacted, err := ingest.RedactLogRow(page.Rows[0])
			if err != nil || strings.Contains(string(redacted), "request_id") != tc.wantStored {
				t.Fatalf("request ID entered ingest storage: payload=%s err=%v", redacted, err)
			}
		})
	}
}

func TestLogHTTPAdapterDistinguishesProvenEmptyFromUnknownHistory(t *testing.T) {
	for _, tc := range []struct {
		name, field            string
		known, oldest, invalid bool
	}{
		{name: "old contract"},
		{name: "proven empty", field: `,"history_start":null`, known: true},
		{name: "oldest cursor", field: `,"history_start":{"created_at":1784419200,"id":"1"}`, known: true, oldest: true},
		{name: "bad cursor", field: `,"history_start":{"created_at":0,"id":"1"}`, invalid: true},
		{name: "missing identity", field: `,"history_start":{"created_at":1784419200}`, invalid: true},
		{name: "wrong type", field: `,"history_start":false`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"contract_version":"una-billing-logs.v1","data":[],"has_more":false`+tc.field+`}`)
			}))
			defer server.Close()
			adapter, err := NewLogHTTPAdapter(LogHTTPAdapterConfig{BaseURL: server.URL, MachineCredential: testCredential})
			if err != nil {
				t.Fatal(err)
			}
			page, err := adapter.ListBillingLogs(context.Background(), ingest.PageRequest{Start: time.Unix(1784419200, 0), End: time.Unix(1784419200, 0), Limit: 1})
			if tc.invalid {
				if !errors.Is(err, ErrInvalidResponse) {
					t.Fatalf("bad proof accepted: %+v %v", page, err)
				}
				return
			}
			if err != nil || page.HistoryKnown != tc.known || (page.HistoryStart != nil) != tc.oldest {
				t.Fatalf("history proof lost: %+v %v", page, err)
			}
		})
	}
}
