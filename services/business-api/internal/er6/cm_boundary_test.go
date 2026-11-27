package er6

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

// 只固定阻断反例；测试成功不代表Consumer已修复。
func cmFixture(t *testing.T, db *sql.DB, s secrets) (*billingmysql.Repository, secretbox.Keyring) {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	t.Cleanup(provider.Close)
	runSQL(t, db, `INSERT INTO upstream_channels(id,name,provider,adapter_type,base_url,settings) VALUES(?,'cm-boundary','fake','openai-compatible',?,'{"group":"default"}')`, channelID, provider.URL)
	if os.Getenv("CM_CONTRACT_R4") == "1" {
		runSQL(t, db, `INSERT INTO channel_mirror_state(channel_id,classification) VALUES(?,'ready')`, channelID)
	}
	ring, err := secretbox.NewKeyring("v1", map[string][]byte{"v1": s.KEK})
	must(t, err)
	sealed, err := ring.Seal([]byte(s.Channel), channeladmin.CredentialAAD(channelID))
	must(t, err)
	envelope, err := json.Marshal(channeladmin.SecretEnvelope{KEKVersion: sealed.KEKVersion, Nonce: sealed.Nonce, Ciphertext: sealed.Ciphertext})
	must(t, err)
	runSQL(t, db, `INSERT INTO channel_credentials(channel_id,secret_envelope,secret_kek_version,secret_fingerprint,version) VALUES(?,?,'v1',?,1)`, channelID, envelope, strings.Repeat("a", 64))
	return billingmysql.New(db), ring
}

func cmMapping(t *testing.T, db *sql.DB, repo *billingmysql.Repository, mid, model string) outbox.Event {
	t.Helper()
	runSQL(t, db, `INSERT INTO model_pricing(id,model,display_name,provider,type,pricing_unit,input_price,output_price,cost_input_price,cost_output_price,cost_cache_hit_ratio,serving) VALUES(?,?,'CM','fake','text','per_token',1,2,0.5,1,1,TRUE)`, id(), model)
	ratio, err := billing.ParseRatio("1.0000")
	must(t, err)
	_, err = repo.ApplyMappingMutation(ctx, channeladmin.MappingMutation{Create: true, Mapping: billing.ChannelMapping{ID: mid, ChannelID: channelID, Model: model, UpstreamModel: model, Weight: 1, CostRatio: ratio, Status: billing.MappingActive}, Actor: channeladmin.Actor{UserID: user, Role: "admin"}, Reason: "隔离反例", IdempotencyKey: id(), RequestHash: strings.Repeat("a", 64), At: time.Now().UTC().Add(-2 * time.Second)})
	must(t, err)
	var event outbox.Event
	must(t, db.QueryRow(`SELECT id,aggregate_type,aggregate_id,event_type,payload,created_at FROM outbox_events WHERE aggregate_id=?`, mid).Scan(&event.ID, &event.AggregateType, &event.AggregateID, &event.EventType, &event.Payload, &event.CreatedAt))
	return event
}

func cmAdapter(t *testing.T, base string, s secrets) *newapi.ChannelHTTPAdapter {
	t.Helper()
	a, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{BaseURL: base, MachineCredential: s.Machine})
	must(t, err)
	return a
}

func cmCommand(t *testing.T, repo *billingmysql.Repository, mid string, s secrets) newapi.ApplyChannelCommand {
	t.Helper()
	p, err := repo.GetMirrorProjection(ctx, mid)
	must(t, err)
	m, c := p.Mapping, p.Channel
	return newapi.ApplyChannelCommand{MappingID: m.ID, Model: m.Model, DesiredVersion: m.DesiredVersion, ChannelDesiredVersion: c.DesiredVersion, ChannelID: m.NewAPIChannelID, ChannelName: c.Name, Provider: c.Provider, AdapterType: c.AdapterType, BaseURL: c.BaseURL, Settings: c.Settings, Credential: s.Channel, UpstreamModel: m.UpstreamModel, Priority: m.Priority, Weight: m.Weight, CostRatio: m.CostRatio.String(), Enabled: p.Serving && c.Status == "active" && m.Status == billing.MappingActive}
}

func TestCMPartialConfirmationAndServingGap(t *testing.T) {
	guard(t)
	name, db, path, s := fresh(t, "cm_partial")
	repo, _ := cmFixture(t, db, s)
	base := rc1Fork(t, s.Machine)
	a := cmMapping(t, db, repo, mappingID, "cm-a")
	b := cmMapping(t, db, repo, id(), "cm-b")
	child(t, os.Args[0], name, path, "kill", channelmirror.EventTypeRequested, a.ID, base)
	assertState(t, db, a.ID, "processing", "1")
	p, err := repo.GetMirrorProjection(ctx, a.AggregateID)
	must(t, err)
	if p.Mapping.SyncedVersion == nil || *p.Mapping.SyncedVersion != 1 || p.Mapping.NewAPIChannelID == nil || p.Channel.SyncedVersion != nil {
		t.Fatal("未建立A已确认、B未确认的真实部分状态")
	}
	borrowed, err := repo.GetMirrorProjection(ctx, b.AggregateID)
	must(t, err)
	if borrowed.Mapping.NewAPIChannelID == nil || borrowed.Mapping.SyncedVersion != nil || scalar(t, db, `SELECT COUNT(*) FROM channel_mappings WHERE id=? AND newapi_channel_id IS NULL`, b.AggregateID) != "1" {
		t.Fatal("借用ID和本Mapping确认没有被区分")
	}
	ready(t, db, a.ID)
	child(t, os.Args[0], name, path, "dispatch", channelmirror.EventTypeRequested, a.ID, base)
	assertState(t, db, a.ID, "retry", "2")
	if scalar(t, db, `SELECT last_error FROM outbox_events WHERE id=?`, a.ID) != newapi.ErrConflict.Error() {
		t.Fatal("未复现部分确认后409")
	}
	child(t, os.Args[0], name, path, "dispatch", channelmirror.EventTypeRequested, b.ID, base)
	assertState(t, db, b.ID, "completed", "1")
	if scalar(t, db, `SELECT COUNT(DISTINCT newapi_channel_id) FROM channel_mappings WHERE channel_id=?`, channelID) != "1" {
		t.Fatal("部分确认后的B未复用远端渠道")
	}
	service, err := billing.NewAdminPricingService(repo)
	must(t, err)
	_, err = service.SetServing(ctx, billing.PricingActor{UserID: user, Role: "admin", Assurance: "step_up"}, "cm-a", 1, false, "隔离下架反例", id())
	var convergence *billing.ServingConvergenceError
	if !errors.As(err, &convergence) {
		t.Fatal("真实下架生产者未保留待收敛事件")
	}
	p, err = repo.GetMirrorProjection(ctx, a.AggregateID)
	must(t, err)
	if p.Serving || p.Mapping.DesiredVersion != 1 || p.Mapping.SyncedVersion == nil || *p.Mapping.SyncedVersion != 1 || p.Mapping.NewAPIChannelID == nil {
		t.Fatal("未复现版本已确认但Serving意图已变化")
	}
	adapter := cmAdapter(t, base, s)
	command := cmCommand(t, repo, a.AggregateID, s)
	// 保持首次nil身份，仅改变真实Serving产生的enabled，排除旧ID冲突的干扰。
	command.ChannelID = nil
	if _, err = adapter.ApplyChannel(ctx, command); !errors.Is(err, newapi.ErrConflict) {
		t.Fatal("同版本已变化的Serving语义未被真实fork拒绝")
	}
	wrong := uint64(999999)
	command.ChannelID = &wrong
	if _, err = adapter.ApplyChannel(ctx, command); !errors.Is(err, newapi.ErrConflict) {
		t.Fatal("错误渠道ID未被拒绝")
	}
	// 启动真正ordinary Worker，不更改事件、版本、游标或Consumer来制造成功。
	cmRunOrdinaryUntilDeadLetter(t, name, db, base, s, a.ID)
	noMoney(t, db)
	t.Log("BLOCKED：真实多映射部分确认后A重放409，B借用ID仍执行并确认；真实SetServing复用版本且改变enabled；ordinary Worker重试后dead_letter。简单synced==desired早退将错误吞掉下架。")
}

type cmLoseResponse struct {
	newapi.ChannelAdapter
	remoteID uint64
}

func (a *cmLoseResponse) ApplyChannel(c context.Context, command newapi.ApplyChannelCommand) (newapi.AppliedChannel, error) {
	result, err := a.ChannelAdapter.ApplyChannel(c, command)
	if err != nil {
		return result, err
	}
	a.remoteID = result.ChannelID
	return newapi.AppliedChannel{}, newapi.ErrUnavailable
}

func TestCMUnconfirmedWindowIdentityGap(t *testing.T) {
	guard(t)
	for _, shared := range []bool{false, true} {
		t.Run(map[bool]string{false: "stable-alone", true: "other-mapping-confirms"}[shared], func(t *testing.T) {
			_, db, _, s := fresh(t, "cm_lost")
			repo, ring := cmFixture(t, db, s)
			base := rc1Fork(t, s.Machine)
			adapter := cmAdapter(t, base, s)
			a := cmMapping(t, db, repo, mappingID, "cm-a")
			lost := &cmLoseResponse{ChannelAdapter: adapter}
			handler := channelmirror.Handler{Repository: repo, Adapter: lost, Keyring: ring}
			if err := handler.Handle(ctx, a); !errors.Is(err, newapi.ErrUnavailable) || lost.remoteID == 0 {
				t.Fatal("没有建立远端成功但Business未确认的真实窗口")
			}
			if scalar(t, db, `SELECT COUNT(*) FROM channel_mappings WHERE id=? AND synced_version IS NULL AND newapi_channel_id IS NULL`, a.AggregateID) != "1" {
				t.Fatal("丢失响应却写入了本地确认")
			}
			handler.Adapter = adapter
			if shared {
				b := cmMapping(t, db, repo, id(), "cm-b")
				must(t, handler.Handle(ctx, b))
				if scalar(t, db, `SELECT newapi_channel_id FROM channel_mappings WHERE id=?`, b.AggregateID) == scalarID(lost.remoteID) {
					t.Fatal("预期两个未共享身份的首次请求产生不同物理渠道")
				}
				if err := handler.Handle(ctx, a); !errors.Is(err, newapi.ErrConflict) {
					t.Fatal("借用新ID后未复现原nil请求的指纹冲突")
				}
				t.Log("BLOCKED：A真实远端提交但本地无确认；B首次同步创建第二个远端渠道；A重试借用B的ID返回409。缺少持久化首次请求身份/共同创建所有权。")
			} else {
				must(t, handler.Handle(ctx, a))
				if scalar(t, db, `SELECT newapi_channel_id FROM channel_mappings WHERE id=?`, a.AggregateID) != scalarID(lost.remoteID) {
					t.Fatal("未改变投影的响应丢失恢复创建了另一个渠道")
				}
				t.Log("PASS限稳定单Mapping：原nil请求完整重试恢复相同真实远端ID；不证明多Mapping交错安全。")
			}
			noMoney(t, db)
		})
	}
}

func scalarID(v uint64) string { return strconv.FormatUint(v, 10) }

func cmRunOrdinaryUntilDeadLetter(t *testing.T, name string, db *sql.DB, base string, s secrets, eventID string) {
	cmRunOrdinaryUntil(t, name, db, base, s, eventID, "dead_letter")
	if scalar(t, db, `SELECT last_error FROM outbox_events WHERE id=?`, eventID) != newapi.ErrConflict.Error() {
		t.Fatal("ordinary Worker死信不是预期409冲突")
	}
}

func cmRunOrdinaryUntil(t *testing.T, name string, db *sql.DB, base string, s secrets, eventID, status string) {
	t.Helper()
	binary := os.Getenv("CM_WORKER_BINARY")
	if binary == "" {
		t.Fatal("必须提供实际ordinary Worker二进制")
	}
	dir := t.TempDir()
	ring, err := json.Marshal(map[string]any{"current_version": "v1", "keys": map[string]string{"v1": base64.StdEncoding.EncodeToString(s.KEK)}})
	must(t, err)
	path := filepath.Join(dir, "channel.json")
	must(t, os.WriteFile(path, ring, 0600))
	deliveryPath := filepath.Join(dir, "delivery.json")
	deliveryRing, err := json.Marshal(map[string]any{"current_version": "v1", "keys": map[string]string{"v1": base64.StdEncoding.EncodeToString(s.HMAC)}})
	must(t, err)
	must(t, os.WriteFile(deliveryPath, deliveryRing, 0600))
	cmd := exec.Command(binary)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	cmd.Env = append(os.Environ(), "MYSQL_DSN=root@tcp(127.0.0.1:33414)/"+name+"?parseTime=true&loc=UTC", "REDIS_URL=redis://127.0.0.1:33415/3", "API_KEY_DELIVERY_REDIS_URL=redis://127.0.0.1:33415/4", "API_KEY_DELIVERY_KEK_FILE="+deliveryPath, "ADMIN_CHANNEL_KEYRING_FILE="+path, "UNAAPI_KEY_HMAC_SECRET="+base64.StdEncoding.EncodeToString(s.HMAC), "UNAAPI_KEY_HMAC_VERSION=v1", "NEWAPI_INTERNAL_BASE_URL="+base, "NEWAPI_INTERNAL_MACHINE_CREDENTIAL="+s.Machine, "NEWAPI_OWNER_USER_ID=1", "NEWAPI_TOKEN_PROTECTIVE_QUOTA=123", "NEWAPI_INTERNAL_TIMEOUT=1s", "OUTBOX_LOCK_TIMEOUT=7s", "OUTBOX_BASE_BACKOFF=100ms", "OUTBOX_MAX_ATTEMPTS=3", "OUTBOX_POLL_INTERVAL=30ms")
	must(t, cmd.Start())
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	deadline := time.Now().Add(15 * time.Second)
	for scalar(t, db, `SELECT status FROM outbox_events WHERE id=?`, eventID) != status {
		if time.Now().After(deadline) {
			t.Fatal("ordinary Worker没有到达已知反例终态；原始日志禁止上传")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
