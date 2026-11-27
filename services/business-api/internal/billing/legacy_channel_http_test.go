package billing

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestPricingLegacyChannelReadOnlyError(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	writeAdminPricingError(c, fmt.Errorf("wrapped: %w", ErrChannelLegacyReadOnly))
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != 409 || body.Code != "CHANNEL_LEGACY_READ_ONLY" {
		t.Fatalf("unexpected response: %d %s", w.Code, body.Code)
	}
}
