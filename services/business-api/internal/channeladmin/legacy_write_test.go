package channeladmin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestLegacyReadOnlyHTTPError(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{ErrLegacyReadOnly, 409, "CHANNEL_LEGACY_READ_ONLY"},
		{fmt.Errorf("wrapped: %w", ErrLegacyReadOnly), 409, "CHANNEL_LEGACY_READ_ONLY"},
		{ErrAdoptionBlocked, 409, "CHANNEL_ADOPTION_BLOCKED"},
		{errors.New("synthetic database read failure"), 500, "INTERNAL_ERROR"},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		writeError(c, tt.err)
		var body struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != tt.status || body.Code != tt.code {
			t.Fatalf("unexpected rejection: %d %s", w.Code, body.Code)
		}
	}
}
