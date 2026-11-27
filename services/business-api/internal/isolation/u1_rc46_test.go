package isolation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
)

// 真实隔离 Fork + Redis 验证缓存预热后的停用，不访问外部模型或持久业务库。
func TestU1RealForkTokenRecoveryWithRedis(t *testing.T) {
	if os.Getenv("UNA_AB_ISOLATED") != "1" {
		t.Skip("isolated Linux runner required")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux isolation required")
	}
	base := os.Getenv("UNA_AB_FORK8_URL")
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatal("loopback fork required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("mysql", "root@tcp(127.0.0.1:3306)/una_ab_fork?parseTime=true")
	must(t, err)
	defer db.Close()
	identity := fmt.Sprintf("u1%d", time.Now().UnixNano())
	r, err := db.ExecContext(ctx, "INSERT INTO users(username,password,display_name,role,status,quota,`group`,aff_code,setting) VALUES(?,?,?,1,1,10000000,'default',?,'{}')", identity, "synthetic-password", identity, identity)
	must(t, err)
	owner, err := r.LastInsertId()
	must(t, err)
	adapter, err := newapi.NewHTTPAdapter(newapi.HTTPAdapterConfig{BaseURL: base, MachineCredential: "una-ab-isolated-internal-token-20261021", OwnerUserID: int(owner)})
	must(t, err)
	command := newapi.CreateTokenCommand{IdempotencyKey: identity, UnaUserID: identity, Name: "u1-redis-token", Quota: 1000000}
	created, err := adapter.CreateToken(ctx, command)
	must(t, err)
	replayed, err := adapter.CreateToken(ctx, command)
	must(t, err)
	recovered, err := adapter.RecoverToken(ctx, command)
	must(t, err)
	if created != replayed || created != recovered {
		t.Fatal("token replay/recovery identity changed")
	}
	probe := func() int {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models", nil)
		must(t, e)
		req.Header.Set("Authorization", "Bearer "+created.RawKey)
		response, e := http.DefaultClient.Do(req)
		must(t, e)
		defer response.Body.Close()
		return response.StatusCode
	}
	if probe() != http.StatusOK || probe() != http.StatusOK {
		t.Fatal("native token auth/cache warmup failed")
	}
	bad := command
	bad.Name = "changed"
	if _, err := adapter.CreateToken(ctx, bad); !errors.Is(err, newapi.ErrConflict) {
		t.Fatal("same-key drift must conflict")
	}
	must(t, adapter.DisableToken(ctx, created.ExternalID))
	must(t, adapter.DisableToken(ctx, created.ExternalID))
	if probe() != http.StatusUnauthorized {
		t.Fatal("disabled token accepted after Redis warmup")
	}
	var count, status int
	must(t, db.QueryRowContext(ctx, "SELECT COUNT(*),MAX(status) FROM tokens WHERE user_id=?", owner).Scan(&count, &status))
	if count != 1 || status != 2 {
		t.Fatalf("token count=%d status=%d", count, status)
	}
	t.Log("real MySQL/Redis token create+replay+recover identity stable; drift conflicts; warm-cache disable rejects auth; one stored token")
}
