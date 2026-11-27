package useradmin

import (
	"github.com/Fan6512/UnaAPI/services/business-api/internal/wallet"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMissingWalletIsExplicitNotFound(t *testing.T) {
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	writeUserError(c, wallet.ErrNotFound)
	if response.Code != http.StatusNotFound {
		t.Fatalf("status=%d", response.Code)
	}
}
