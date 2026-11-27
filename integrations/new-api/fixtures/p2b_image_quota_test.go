package helper

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// 直接覆盖真实价格 helper 与每次执行前 quota 预留；不使用 Business 人民币合同。
func TestP2BImageNativeQuotaMissingPaidAndExplicitFree(t *testing.T) {
	if err := i18n.Init(); err != nil {
		t.Fatal(err)
	}
	previous := config.GlobalConfig.ExportAllConfigs()
	ratios, prices := ratio_setting.ModelRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	oldSelf := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = false
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = oldSelf
		if err := config.GlobalConfig.LoadFromDB(previous); err != nil {
			t.Error(err)
		}
		if err := ratio_setting.UpdateModelRatioByJSONString(ratios); err != nil {
			t.Error(err)
		}
		if err := ratio_setting.UpdateModelPriceByJSONString(prices); err != nil {
			t.Error(err)
		}
	})
	if err := config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": `{}`, "billing_setting.billing_expr": `{}`, "group_ratio_setting.group_ratio": `{"default":1}`}); err != nil {
		t.Fatal(err)
	}
	if err := ratio_setting.UpdateModelRatioByJSONString(`{}`); err != nil {
		t.Fatal(err)
	}
	if err := ratio_setting.UpdateModelPriceByJSONString(`{"p2b-native-paid":0.04,"p2b-native-free":0}`); err != nil {
		t.Fatal(err)
	}
	n := uint(3)
	for _, tc := range []struct {
		model   string
		missing bool
		want    int
	}{{"p2b-native-missing", true, 0}, {"p2b-native-paid", false, 60000}, {"p2b-native-free", false, 0}} {
		t.Run(tc.model, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			info := &relaycommon.RelayInfo{OriginModelName: tc.model, UserGroup: "default", UsingGroup: "default", Request: &dto.ImageRequest{Model: tc.model, N: &n}}
			price, err := ModelPriceHelper(ctx, info, 0, &types.TokenCountMeta{})
			if tc.missing {
				if err == nil {
					t.Fatal("missing native price accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if price.QuotaToPreConsume != tc.want {
				t.Fatalf("quota=%d want=%d", price.QuotaToPreConsume, tc.want)
			}
			if tc.want > 0 {
				info.Billing = &priceTestReservation{}
			}
			if err := service.PrepareImageBillingForRequest(ctx, info, 3); err != nil {
				t.Fatal(err)
			}
			if tc.want == 0 && info.Billing != nil {
				t.Fatal("explicit native zero forced a billing reservation")
			}
			if tc.want > 0 && info.Billing.GetPreConsumedQuota() != tc.want {
				t.Fatal("paid execution skipped reservation")
			}
		})
	}
}
