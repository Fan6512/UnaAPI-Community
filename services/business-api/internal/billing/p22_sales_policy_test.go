package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestP22SharedSalesPolicySurvivesAdminRevision(t *testing.T) {
	for _, kind := range []string{"text", "image"} {
		t.Run(kind, func(t *testing.T) {
			repo := NewMemory()
			service, _ := NewAdminPricingService(repo)
			input := adminPricingTestInput("p22-policy-" + kind)
			if kind == "image" {
				input.Type, input.Unit = TypeImage, PerImage
				input.InputPrice, input.OutputPrice, input.CostInputPrice, input.CostOutputPrice = nil, nil, nil, nil
				input.UnitPrice, input.CostUnitPrice = decimal("0.000003"), decimal("0.000001")
			}
			raw, _ := json.Marshal(input)
			var payload map[string]any
			_ = json.Unmarshal(raw, &payload)
			policy := map[string]any{"timezone": "Asia/Shanghai", "start": "23:00", "end": "06:00", "multiplier": "0.5000"}
			payload["sales_policy"] = policy
			raw, _ = json.Marshal(payload)
			if err := json.Unmarshal(raw, &input); err != nil {
				t.Fatal(err)
			}
			actor := PricingActor{UserID: "admin", Role: "admin", Assurance: "step_up"}
			created, err := service.Create(context.Background(), actor, input, "保存共用销售规则", "p22-shared-policy-create-"+kind)
			if kind == "image" {
				if !errors.Is(err, ErrValidation) {
					t.Fatalf("image sales policy was not rejected: %v", err)
				}
				if _, err := service.Get(context.Background(), input.Model); !errors.Is(err, ErrNotFound) {
					t.Fatalf("rejected image policy still wrote pricing: %v", err)
				}
				input.SalesPolicy = nil
				created, err = service.Create(context.Background(), actor, input, "图片固定单价创建", "p22-fixed-image-create")
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, _ = json.Marshal(created)
			var response map[string]any
			_ = json.Unmarshal(raw, &response)
			if kind == "image" {
				if response["sales_policy"] != nil {
					t.Fatalf("fixed-price image gained sales policy: %s", raw)
				}
			} else if !reflect.DeepEqual(response["sales_policy"], policy) {
				t.Fatalf("%s Admin discarded shared sales policy: %s", kind, raw)
			}
			history, err := service.Revisions(context.Background(), input.Model, 10)
			if err != nil || len(history) != 1 {
				t.Fatalf("history=%+v err=%v", history, err)
			}
			_ = json.Unmarshal(history[0].Snapshot, &response)
			if kind == "image" {
				if response["sales_policy"] != nil {
					t.Fatal("fixed-price image revision snapshot gained sales policy")
				}
			} else if !reflect.DeepEqual(response["sales_policy"], policy) {
				t.Fatal("revision snapshot omitted shared sales policy")
			}
		})
	}
}

func TestP22SalesPolicyBoundariesAndUnitRounding(t *testing.T) {
	policy := &SalesPolicy{Timezone: "Asia/Shanghai", Start: "23:00", End: "06:00", Multiplier: "0.5000"}
	// 经现有领域对象检查行为合同，先确认运行实现尚未具备，不用编译失败代替 RED。
	selector, ok := any(policy).(interface {
		PriceAt(Price, time.Time) (Price, string, Ratio, error)
	})
	if !ok {
		t.Fatal("Business sales policy lacks accepted-time fixed-point unit-price selection")
	}
	for _, tc := range []struct {
		at   string
		tier string
		unit Price
	}{
		{"2026-10-25T14:59:59.999999Z", "normal", 3},
		{"2026-10-25T15:00:00Z", "off_peak", 2},
		{"2026-10-25T16:00:00Z", "off_peak", 2},
		{"2026-10-25T21:59:59.999999Z", "off_peak", 2},
		{"2026-10-25T22:00:00Z", "normal", 3},
	} {
		t.Run(tc.at, func(t *testing.T) {
			at, err := time.Parse(time.RFC3339Nano, tc.at)
			if err != nil {
				t.Fatal(err)
			}
			price, tier, multiplier, err := selector.PriceAt(3, at)
			wantRatio := FullPrice
			if tc.tier == "off_peak" {
				wantRatio = 5000
			}
			if err != nil || price != tc.unit || tier != tc.tier || multiplier != wantRatio {
				t.Fatalf("price=%d tier=%s multiplier=%d err=%v", price, tier, multiplier, err)
			}
		})
	}
	at := time.Date(2026, 10, 25, 15, 0, 0, 0, time.UTC)
	input, _, _, err := selector.PriceAt(3, at)
	if err != nil {
		t.Fatal(err)
	}
	output, _, _, err := selector.PriceAt(5, at)
	if err != nil {
		t.Fatal(err)
	}
	textCost, err := ComputeTokenCost(TokenUsage{PromptTokens: 1_000_000, CachedPromptTokens: 500_000, CompletionTokens: 1_000_000}, TokenPrices{InputPrice: input, OutputPrice: output, CacheHitRatio: 2500})
	if err != nil || textCost != 4 {
		t.Fatalf("text must discount six-place input/output before existing cache/term rounding: cost=%d err=%v", textCost, err)
	}
	imageCost, err := ComputeUnitCost(3, input)
	if err != nil || imageCost != 6 {
		t.Fatalf("image must round each unit before quantity, not discount total: cost=%d err=%v", imageCost, err)
	}
	procurement, err := ComputeUnitCost(3, 1)
	if err != nil || procurement != 3 {
		t.Fatal("sales discount changed procurement")
	}
	policy.Start, policy.End = "09:00", "17:00"
	for _, tc := range []struct {
		hour int
		tier string
	}{{0, "normal"}, {1, "off_peak"}, {9, "normal"}} {
		_, tier, _, err := selector.PriceAt(3, time.Date(2026, 10, 25, tc.hour, 0, 0, 0, time.UTC))
		if err != nil || tier != tc.tier {
			t.Fatalf("same-day half-open boundary hour=%d tier=%s err=%v", tc.hour, tier, err)
		}
	}
}

func TestP22SharedSalesPolicyRejectsInvalidRules(t *testing.T) {
	for i, policy := range []string{
		`{"timezone":"Unknown/Nowhere","start":"23:00","end":"06:00","multiplier":"0.5000"}`,
		`{"timezone":"Asia/Shanghai","start":"24:00","end":"06:00","multiplier":"0.5000"}`,
		`{"timezone":"Asia/Shanghai","start":"06:00","end":"06:00","multiplier":"0.5000"}`,
		`{"timezone":"Asia/Shanghai","start":"23:00","end":"06:00","multiplier":"0"}`,
		`{"timezone":"Asia/Shanghai","start":"23:00","end":"06:00","multiplier":"1.0001"}`,
		`{"timezone":"Asia/Shanghai","start":"23:00","end":"06:00","multiplier":"0.00001"}`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			service, _ := NewAdminPricingService(NewMemory())
			input := adminPricingTestInput(fmt.Sprintf("p22-invalid-policy-%d", i))
			raw, _ := json.Marshal(input)
			var payload map[string]json.RawMessage
			_ = json.Unmarshal(raw, &payload)
			payload["sales_policy"] = json.RawMessage(policy)
			raw, _ = json.Marshal(payload)
			if err := json.Unmarshal(raw, &input); err != nil {
				return
			}
			if _, err := service.Create(context.Background(), PricingActor{UserID: "admin", Role: "admin", Assurance: "step_up"}, input, "拒绝无效销售规则", fmt.Sprintf("p22-invalid-rule-%04d", i)); err == nil {
				t.Fatalf("invalid sales policy accepted: %s", policy)
			}
		})
	}
}
