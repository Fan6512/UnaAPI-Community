package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/delivery"
	apikeymysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/provision"
	apikeyredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/redisrepo"
	authmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	authredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/redisrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/channelmirror"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/gatewaycache"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	outboxmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	usercachemysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/mysqlrepo"
	usercacheredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/redisrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
	walletcachemysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/mysqlrepo"
	walletcacheredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/redisrepo"
)

func main() {
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run() error {
	dsn := strings.TrimSpace(os.Getenv("MYSQL_DSN"))
	redisURL := strings.TrimSpace(os.Getenv("REDIS_URL"))
	deliveryRedisURL := strings.TrimSpace(os.Getenv("API_KEY_DELIVERY_REDIS_URL"))
	deliveryKEKFile := strings.TrimSpace(os.Getenv("API_KEY_DELIVERY_KEK_FILE"))
	channelKEKFile := strings.TrimSpace(os.Getenv("ADMIN_CHANNEL_KEYRING_FILE"))
	hmacSecret := strings.TrimSpace(os.Getenv("UNAAPI_KEY_HMAC_SECRET"))
	hmacVersion := strings.TrimSpace(os.Getenv("UNAAPI_KEY_HMAC_VERSION"))
	newAPIBaseURL := strings.TrimSpace(os.Getenv("NEWAPI_INTERNAL_BASE_URL"))
	newAPICredential, err := readMachineCredential()
	if err != nil {
		return err
	}
	if dsn == "" || redisURL == "" || deliveryRedisURL == "" || deliveryKEKFile == "" || channelKEKFile == "" || len(hmacSecret) < 32 || hmacVersion == "" || newAPIBaseURL == "" || newAPICredential == "" {
		return errors.New("MYSQL_DSN, REDIS_URL, API_KEY_DELIVERY_REDIS_URL, API_KEY_DELIVERY_KEK_FILE, ADMIN_CHANNEL_KEYRING_FILE, UNAAPI_KEY_HMAC_SECRET, UNAAPI_KEY_HMAC_VERSION, NEWAPI_INTERNAL_BASE_URL, and a NewAPI machine credential env/file are required")
	}
	if redisURL == deliveryRedisURL {
		return errors.New("API_KEY_DELIVERY_REDIS_URL must be distinct from REDIS_URL")
	}
	if hmacSecret == newAPICredential {
		return errors.New("UNAAPI_KEY_HMAC_SECRET and NEWAPI_INTERNAL_MACHINE_CREDENTIAL must be distinct")
	}
	keyring, err := delivery.LoadKeyringFile(deliveryKEKFile, true)
	if err != nil {
		return fmt.Errorf("load API Key delivery keyring: %w", err)
	}
	channelKeyring, err := secretbox.LoadKeyringFile(channelKEKFile, true)
	if err != nil {
		return fmt.Errorf("load channel credential keyring: %w", err)
	}
	newAPITimeout := durationEnv("NEWAPI_INTERNAL_TIMEOUT", 5*time.Second)
	lockTimeout := durationEnv("OUTBOX_LOCK_TIMEOUT", 30*time.Second)
	if lockTimeout <= newAPITimeout+5*time.Second {
		return errors.New("OUTBOX_LOCK_TIMEOUT must exceed NEWAPI_INTERNAL_TIMEOUT by more than 5s")
	}
	protectiveQuota, err := requiredPositiveInt64Env("NEWAPI_TOKEN_PROTECTIVE_QUOTA")
	if err != nil {
		return err
	}
	newAPIAdapter, err := newapi.NewHTTPAdapter(newapi.HTTPAdapterConfig{
		BaseURL: newAPIBaseURL, MachineCredential: newAPICredential,
		OwnerUserID: intEnv("NEWAPI_OWNER_USER_ID", 0), Timeout: newAPITimeout,
	})
	if err != nil {
		return fmt.Errorf("configure NewAPI adapter: %w", err)
	}
	channelAdapter, err := newapi.NewChannelHTTPAdapter(newapi.ChannelHTTPAdapterConfig{
		BaseURL: newAPIBaseURL, MachineCredential: newAPICredential, Timeout: newAPITimeout,
	})
	if err != nil {
		return fmt.Errorf("configure NewAPI channel adapter: %w", err)
	}
	db, err := authmysql.Open(dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	client, err := authredis.NewClient(redisURL)
	if err != nil {
		return err
	}
	defer client.Close()
	deliveryClient, err := delivery.NewClient(deliveryRedisURL)
	if err != nil {
		return err
	}
	defer deliveryClient.Close()
	startupCtx, cancel := context.WithTimeout(context.Background(), durationEnv("WORKER_STARTUP_TIMEOUT", 5*time.Second))
	defer cancel()
	if err := db.PingContext(startupCtx); err != nil {
		return fmt.Errorf("ping mysql: %w", err)
	}
	if err := client.Ping(startupCtx).Err(); err != nil {
		return fmt.Errorf("ping redis: %w", err)
	}
	if err := deliveryClient.Ping(startupCtx).Err(); err != nil {
		return fmt.Errorf("ping API Key delivery redis: %w", err)
	}
	readyKey := env("REDIS_GATEWAY_READY_KEY", "una:gateway_cache:ready")
	// 先撤销旧实例的 ready，后续任一配置或全量协调失败都不会保留放行状态。
	if err := client.Del(startupCtx, readyKey).Err(); err != nil {
		return fmt.Errorf("mark gateway cache not ready: %w", err)
	}
	readiness, err := gatewaycache.New(
		client,
		readyKey,
		env("REDIS_GATEWAY_EPOCH_KEY", "una:gateway_cache:epoch"),
		env("REDIS_GATEWAY_READY_VALUE", "ready"),
	)
	if err != nil {
		return fmt.Errorf("configure gateway cache readiness: %w", err)
	}
	deliveryStore, err := delivery.NewStore(deliveryClient, keyring, delivery.Config{Logger: log.Default()})
	if err != nil {
		return fmt.Errorf("initialize API Key delivery store: %w", err)
	}
	gatewayStore := apikeyredis.New(client, env("REDIS_API_KEY_PREFIX", "una:{apikey}:lookup:"))
	apiKeyHandler, err := provision.NewHandler(provision.Config{
		Repository: apikeymysql.New(db), NewAPI: newAPIAdapter, Delivery: deliveryStore,
		Gateway:    gatewayStore,
		HMACSecret: []byte(hmacSecret), HMACVersion: hmacVersion,
		BcryptCost: intEnv("API_KEY_BCRYPT_COST", 12), DeliveryTTL: 15 * time.Minute, TokenQuota: protectiveQuota,
	})
	if err != nil {
		return err
	}

	walletTTL := durationEnv("WALLET_CACHE_TTL", 30*time.Second)
	walletInterval := durationEnv("WALLET_RECONCILE_INTERVAL", 10*time.Second)
	if walletInterval >= walletTTL {
		return fmt.Errorf("WALLET_RECONCILE_INTERVAL must be shorter than WALLET_CACHE_TTL")
	}
	userTTL := durationEnv("USER_STATUS_CACHE_TTL", 30*time.Second)
	userInterval := durationEnv("USER_STATUS_RECONCILE_INTERVAL", 10*time.Second)
	if userInterval >= userTTL {
		return fmt.Errorf("USER_STATUS_RECONCILE_INTERVAL must be shorter than USER_STATUS_CACHE_TTL")
	}

	walletSource := walletcachemysql.New(db)
	walletStore := walletcache.AuthoritativeStore{Source: walletSource, Cache: walletcacheredis.New(client, env("REDIS_WALLET_BALANCE_PREFIX", "una:wallet_balance:"), walletTTL)}
	walletReconciler := walletcache.Reconciler{Source: walletSource, Store: walletStore, PageSize: intEnv("WALLET_RECONCILE_PAGE_SIZE", 500)}
	userSource := usercachemysql.New(db)
	userStore := usercache.AuthoritativeStore{Source: userSource, Cache: usercacheredis.New(client, env("REDIS_USER_STATUS_PREFIX", "una:user_status:"), userTTL)}
	userReconciler := usercache.Reconciler{Source: userSource, Store: userStore, PageSize: intEnv("USER_STATUS_RECONCILE_PAGE_SIZE", 500)}
	apiKeyReconciler := apikey.GatewayReconciler{Source: apikeymysql.New(db), Store: gatewayStore, PageSize: intEnv("API_KEY_GATEWAY_RECONCILE_PAGE_SIZE", 500)}
	// Redis 快照使用整秒 EXPIRE，并将不足一秒的 TTL 提升到一秒。
	recoveryTTL := max(min(walletTTL, userTTL).Truncate(time.Second), time.Second)
	projections := &projectionRecovery{wallet: walletReconciler, user: userReconciler, key: apiKeyReconciler, readiness: readiness, ttl: recoveryTTL}
	if err := projections.rebuild(startupCtx); err != nil {
		return fmt.Errorf("初始网关投影重建失败: %w", err)
	}
	billingRepository := billingmysql.New(db)
	channelMirrorHandler := channelmirror.Handler{Repository: billingRepository, Adapter: channelAdapter, Keyring: channelKeyring}

	host, _ := os.Hostname()
	workerID := fmt.Sprintf("%s-%d", host, os.Getpid())
	dispatcher := &outbox.Dispatcher{
		Store: outboxmysql.New(db), Handlers: map[string]outbox.Handler{
			walletcache.EventTypeBalanceChanged: walletcache.Consumer{Store: walletStore},
			usercache.EventTypeStatusChanged:    usercache.Consumer{Store: userStore},
			channelmirror.EventTypeRequested:    channelMirrorHandler,
			channelmirror.PriceSwitchEvent:      channelmirror.PriceSwitchHandler{Repository: billingRepository},
			apikey.EventProvisionRequested:      apiKeyHandler,
			apikey.EventRecoveryRequested:       apiKeyHandler,
			apikey.EventRevokeRequested:         apiKeyHandler,
		}, WorkerID: workerID,
		BatchSize: intEnv("OUTBOX_BATCH_SIZE", 50), LockTimeout: lockTimeout, MaxAttempts: uint32(intEnv("OUTBOX_MAX_ATTEMPTS", 8)), BaseBackoff: durationEnv("OUTBOX_BASE_BACKOFF", time.Second), MaxBackoff: durationEnv("OUTBOX_MAX_BACKOFF", 5*time.Minute),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runtimeLoop(ctx, dispatcher.ProcessOnce, projections, durationEnv("OUTBOX_POLL_INTERVAL", 500*time.Millisecond), walletInterval, userInterval)
}

func readMachineCredential() (string, error) {
	if path := strings.TrimSpace(os.Getenv("NEWAPI_INTERNAL_MACHINE_CREDENTIAL_FILE")); path != "" {
		content, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read NewAPI machine credential file: %w", err)
		}
		credential := strings.TrimSpace(string(content))
		if credential == "" {
			return "", errors.New("NEWAPI_INTERNAL_MACHINE_CREDENTIAL_FILE is empty")
		}
		return credential, nil
	}
	return strings.TrimSpace(os.Getenv("NEWAPI_INTERNAL_MACHINE_CREDENTIAL")), nil
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func intEnv(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func durationEnv(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func requiredPositiveInt64Env(key string) (int64, error) {
	value := strings.TrimSpace(os.Getenv(key))
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed <= 0 || uint64(parsed) > uint64(^uint(0)>>1) {
		return 0, fmt.Errorf("%s must be a positive platform-sized integer", key)
	}
	return parsed, nil
}
