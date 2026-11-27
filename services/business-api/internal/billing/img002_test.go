package billing

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"
)

func TestIMG002GatewayRequestBoundary(t *testing.T) {
	raw, err := os.ReadFile("../../../../deploy/openresty/lua/una_gateway.lua")
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(raw), "  if ngx.var.uri:sub(1, 11)")
	end := strings.Index(string(raw), "  ngx.var.una_user_id = result[2]")
	if start < 0 || end <= start {
		t.Fatal("gateway request boundary missing")
	}
	for _, tc := range []struct {
		name, fields, path, method string
		want                       int
	}{
		{"defaults", `model="sensenova-u1.5-lite",prompt="draw"`, "/v1/images/generations", "POST", 200},
		{"disk body", `model="sensenova-u1.5-lite",prompt="draw"`, "/v1/images/generations", "POST", 200},
		{"false flags", `model="sensenova-u1.5-lite",prompt="draw",n=1,watermark=false,prompt_extend=false,response_format="url"`, "/v1/images/generations", "POST", 200},
		{"multiple", `model="sensenova-u1.5-lite",prompt="draw",n=2`, "/v1/images/generations", "POST", 400},
		{"zero", `model="sensenova-u1.5-lite",prompt="draw",n=0`, "/v1/images/generations", "POST", 400},
		{"string count", `model="sensenova-u1.5-lite",prompt="draw",n="1"`, "/v1/images/generations", "POST", 400},
		{"unknown", `model="sensenova-u1.5-lite",prompt="draw",extra_fields={n=2}`, "/v1/images/generations", "POST", 400},
		{"stream", `model="sensenova-u1.5-lite",prompt="draw",stream=true`, "/v1/images/generations", "POST", 400},
		{"fast", `model="sensenova-u1.5-fast",prompt="draw"`, "/v1/images/generations", "POST", 200},
		{"empty prompt", `model="sensenova-u1.5-lite",prompt="  "`, "/v1/images/generations", "POST", 400},
		{"flag type", `model="sensenova-u1.5-lite",prompt="draw",watermark=0`, "/v1/images/generations", "POST", 400},
		{"format", `model="sensenova-u1.5-lite",prompt="draw",response_format="png"`, "/v1/images/generations", "POST", 400},
		{"method", ``, "/v1/images/generations", "GET", 405},
		{"edit", ``, "/v1/images/edits", "POST", 400},
		{"text", ``, "/v1/chat/completions", "POST", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := lua.NewState()
			defer l.Close()
			l.SetGlobal("path", lua.LString(tc.path))
			l.SetGlobal("method", lua.LString(tc.method))
			setup := `status=200; local payload={` + tc.fields + `}; package.preload["cjson.safe"]=function() return {decode=function() return payload end} end
ngx={var={uri=path},req={get_method=function() return method end,read_body=function() end,get_body_data=function() return "body" end}}
function reply(code) status=code end
function check()
`
			if tc.name == "disk body" {
				bodyPath := t.TempDir() + "/body.json"
				if err := os.WriteFile(bodyPath, []byte(`{"model":"sensenova-u1.5-lite","prompt":"draw"}`), 0600); err != nil {
					t.Fatal(err)
				}
				l.SetGlobal("body_path", lua.LString(bodyPath))
				setup = strings.Replace(setup, "function check()", `ngx.req.get_body_data=function() return nil end
ngx.req.get_body_file=function() return body_path end
function check()`, 1)
			}
			if err := l.DoString(setup + string(raw[start:end]) + "\nend\ncheck()"); err != nil {
				t.Fatal(err)
			}
			if got := int(l.GetGlobal("status").(lua.LNumber)); got != tc.want {
				t.Fatalf("status=%d want=%d", got, tc.want)
			}
		})
	}
}

func TestIMG002HistoricalImageSnapshot(t *testing.T) {
	input := adminPricingTestInput("sensenova-u1.5-lite")
	input.Type, input.Unit = TypeImage, PerImage
	input.InputPrice, input.OutputPrice, input.CostInputPrice, input.CostOutputPrice = nil, nil, nil, nil
	input.UnitPrice, input.CostUnitPrice = decimal("0.3"), decimal("0.1")
	service, _ := NewAdminPricingService(NewMemory())
	view, err := service.Create(context.Background(), PricingActor{UserID: "admin", Role: "admin", Assurance: "step_up"}, input, "synthetic IMG-002", "img002-create-0001")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	identity := RequestPriceIdentity{Version: 1, RequestID: "request-1", AcceptedAt: at, PublicModel: input.Model, PricingID: view.ID, PricingRevision: view.Revision, AcceptanceOperationID: "accept-1", GateGeneration: 1}
	execution := ExecutionIdentity{OperationID: "exec-1", MappingID: "mapping-1", MappingVersion: 1}
	snapshot, _, err := NewRequestPriceSnapshot(view, view, identity, execution, FullPrice)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.RequestPath = "/v1/images/generations"
	discountedPricing := view
	discountedPricing.SalesPolicy = &SalesPolicy{Timezone: "Asia/Shanghai", Start: "00:00", End: "23:59", Multiplier: "0.5000"}
	discounted, _, err := NewRequestPriceSnapshot(discountedPricing, view, identity, execution, FullPrice)
	if err != nil {
		t.Fatal(err)
	}
	discounted.RequestPath = snapshot.RequestPath
	contract := FixedImageContract{Version: 1, State: "confirmed", Scope: "real", Supplier: "synthetic", UpstreamModel: input.Model, ChannelID: "channel-1", BaseURL: "https://synthetic.invalid", CredentialFingerprint: strings.Repeat("a", 64), Currency: "CNY", Unit: PerImage, Operation: "generation", Size: "NOT_APPLICABLE", AllAllowedSizesConfirmed: true, PriceSource: "synthetic:test", RulesSource: "synthetic:test", ContractVersion: "test-1", EffectiveFrom: at.Add(-time.Hour), SuccessRule: "final_output", ZeroOutputRule: "confirmed_zero", FailureRule: "hold", TimeoutRule: "hold", PartialRule: "hold", InputImageRule: "NOT_APPLICABLE"}
	for _, tc := range []struct {
		name   string
		mutate func(*RequestLog)
		valid  bool
	}{
		{"complete", func(*RequestLog) {}, true},
		{"base sale", func(l *RequestLog) { l.ImageBillingSnapshot.Fixed.UnitPrice++ }, false},
		{"pricing ID", func(l *RequestLog) { l.ImageBillingSnapshot.Fixed.PricingID = "other-price" }, false},
		{"revision", func(l *RequestLog) { l.ImageBillingSnapshot.Fixed.Revision++ }, false},
		{"publication missing", func(l *RequestLog) { l.ImageBillingSnapshot.Fixed.PublishedAt = time.Time{} }, false},
		{"publication future", func(l *RequestLog) { l.ImageBillingSnapshot.Fixed.PublishedAt = at.Add(time.Second) }, false},
		{"execution revision drift", func(l *RequestLog) {
			l.RequestPriceSnapshot.CostPricing.Revision++
			l.RequestPriceSnapshot.CostPricing.UnitPrice = decimal("0.400000")
			l.ImageBillingSnapshot.Fixed.Revision++
			l.ImageBillingSnapshot.Fixed.UnitPrice = 400000
		}, true},
		{"accepted discount preserves base price", func(l *RequestLog) {
			*l.RequestPriceSnapshot = *discounted
			unit := Price(150000)
			l.UnitPriceSnapshot = &unit
			l.Cost = unit
			*l.GrossMargin = 50000
		}, true},
		{"cost", func(l *RequestLog) { l.ImageBillingSnapshot.Fixed.ProcurementPrice++ }, false},
		{"ratio", func(l *RequestLog) { l.ImageBillingSnapshot.Fixed.CostRatio++ }, false},
		{"path", func(l *RequestLog) { l.ImageBillingSnapshot.RequestPath = "/v1/images/edits" }, false},
		{"stream", func(l *RequestLog) { l.ImageBillingSnapshot.IsStream = true }, false},
		{"type", func(l *RequestLog) { l.RequestType = RequestChat }, false},
		{"unobserved", func(l *RequestLog) { l.ImageBillingSnapshot.Facts.ObservedItems = nil }, false},
		{"submitted", func(l *RequestLog) { n := int64(2); l.ImageBillingSnapshot.Facts.SubmittedCount = &n }, false},
		{"partial", func(l *RequestLog) { l.ImageBillingSnapshot.Facts.State = "incomplete" }, false},
		{"timeout", func(l *RequestLog) { l.Status = RequestTimeout }, false},
		{"zero", func(l *RequestLog) {
			n := int64(0)
			l.ImageBillingSnapshot.Facts.OutputCount = &n
			l.ImageBillingSnapshot.Facts.ObservedItems = &n
			l.ImageCount = &n
			l.Cost = 0
			*l.UpstreamCost = 0
			*l.GrossMargin = 0
			l.ImageBillingSnapshot.Decision = ImageDecision{State: ImageConfirmedZero}
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := int64(1)
			channel := uint64(1)
			sell, buy, margin := Price(300000), Price(100000), Price(200000)
			fixed := FixedImageSnapshot{PricingID: view.ID, Revision: view.Revision, PublishedAt: at.Add(-time.Second), Model: input.Model, UpstreamModel: input.Model, MappingID: execution.MappingID, MappingVersion: 1, ChannelID: channel, UnitPrice: sell, ProcurementPrice: buy, CostRatio: FullPrice, Supplier: "synthetic", Contract: contract}
			current := *snapshot
			facts := &ImageFacts{Version: 1, Operation: "generation", RequestedCount: 1, SubmittedCount: &n, OutputCount: &n, ObservedItems: &n, Source: "response_data", State: "complete", Submission: "responded", ResponseFormat: "url"}
			log := RequestLog{RequestType: RequestImage, Model: input.Model, UpstreamModel: input.Model, ChannelID: &channel, Status: RequestSuccess, CreatedAt: at, ImageCount: &n, UnitPriceSnapshot: &sell, Cost: sell, UpstreamCost: &buy, GrossMargin: &margin, RequestPriceSnapshot: snapshot, ImageBillingSnapshot: &ImageBillingSnapshot{Version: 3, Mode: "historical_revision", Fixed: &fixed, RequestID: identity.RequestID, Facts: facts, RequestPath: snapshot.RequestPath, Decision: ImageDecision{State: ImageBillable, Quantity: 1}}}
			log.RequestPriceSnapshot = &current
			tc.mutate(&log)
			if err := current.ValidateLog(log); (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
}
