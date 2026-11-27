package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminaudit"
	adminauditmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminaudit/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	adminmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth/mysqlrepo"
	adminredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth/redisrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminops"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/delivery"
	apikeymysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth/redisrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	billingmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	paymentmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	referralmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
	riskmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk/mysqlrepo"
	riskredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk/redisrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/taskadmin"
	taskadminmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/taskadmin/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/useradmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	walletmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet/mysqlrepo"
	"github.com/redis/go-redis/v9"
)

type authStores struct {
	mysqlDB         *sql.DB
	rateLimitClient redis.UniversalClient
	adminAccounts   adminauth.AccountRepository
	adminSettings   adminauth.AdminAccountRepository
	adminAudit      adminaudit.Repository
	adminTasks      taskadmin.Repository
	adminMFA        adminauth.Repository
	adminState      adminauth.StateRepository
	adminOps        adminops.Repository
	users           auth.UserRepository
	identities      auth.ExternalIdentityRepository
	userAdmin       useradmin.Repository
	sessions        auth.SessionRepository
	wechatStates    auth.WeChatStateRepository
	verification    auth.VerificationRepository
	riskRules       risk.RuleRepository
	riskCounters    risk.CounterRepository
	riskEvents      risk.EventRepository
	riskAdmin       risk.AdminRepository
	apiKeys         apikey.Repository
	apiKeyDelivery  apikey.DeliveryStore
	referrals       referral.Repository
	wallets         wallet.Repository
	payments        payment.Repository
	pricing         billing.PricingRepository
	adminPricing    billing.AdminPricingRepository
	channels        channeladmin.Repository
	capabilities    billing.CapabilitiesRepository
	close           func() error
}

type persistentStoreConfig struct {
	mysqlDSN               string
	redisURL               string
	apiKeyDeliveryRedisURL string
	apiKeyDeliveryKEKFile  string
	legacyChannelSchema    string
}

func openAuthStores() (authStores, error) {
	// 持久化是安全默认值；本地内存模式必须显式声明，避免漏配 APP_ENV 时静默丢会话。
	mode := strings.ToLower(env("AUTH_STORE", "mysql-redis"))
	if strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production") && mode == "memory" {
		return authStores{}, errors.New("AUTH_STORE=memory is forbidden in production")
	}
	switch mode {
	case "memory":
		store := auth.NewMemoryStore()
		adminStore := adminauth.NewMemoryStore()
		riskStore := risk.NewMemoryStore()
		apiKeyRepo := apikey.NewMemoryRepository()
		walletRepo := wallet.NewMemoryRepository()
		referralRepo := referral.NewMemoryStore(walletRepo)
		paymentRepo := payment.NewMemoryRepository(walletRepo)
		billingRepo := billing.NewMemory()
		return authStores{adminAccounts: adminStore, adminSettings: adminStore, adminAudit: adminaudit.NewMemory(), adminTasks: taskadmin.NewMemory(), adminMFA: adminStore, adminState: adminStore, users: store, identities: auth.NewMemoryIdentityRepository(), sessions: store, wechatStates: auth.NewMemoryWeChatStateRepository(), verification: store, riskRules: riskStore, riskCounters: riskStore, riskEvents: riskStore, riskAdmin: riskStore, apiKeys: apiKeyRepo, apiKeyDelivery: apikey.UnavailableDeliveryStore{}, referrals: referralRepo, wallets: walletRepo, payments: paymentRepo, pricing: billingRepo, adminPricing: billingRepo, adminOps: adminops.NewMemory(), userAdmin: useradmin.NewMemory(), channels: channeladmin.NewMemory(), capabilities: billingRepo, close: func() error { return nil }}, nil
	case "mysql-redis":
		return openPersistentAuthStores()
	default:
		return authStores{}, fmt.Errorf("unsupported AUTH_STORE %q", mode)
	}
}

func readPersistentStoreConfig() (persistentStoreConfig, error) {
	config := persistentStoreConfig{
		mysqlDSN:               strings.TrimSpace(os.Getenv("MYSQL_DSN")),
		redisURL:               strings.TrimSpace(os.Getenv("REDIS_URL")),
		apiKeyDeliveryRedisURL: strings.TrimSpace(os.Getenv("API_KEY_DELIVERY_REDIS_URL")),
		apiKeyDeliveryKEKFile:  strings.TrimSpace(os.Getenv("API_KEY_DELIVERY_KEK_FILE")),
		legacyChannelSchema:    strings.TrimSpace(os.Getenv("CHANNEL_ADOPTION_NEWAPI_SCHEMA")),
	}
	// Current paired deployment uses new_api on the same MySQL instance.
	if strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production") && config.legacyChannelSchema != "" && config.legacyChannelSchema != "new_api" {
		return persistentStoreConfig{}, errors.New("production channel adoption source must be new_api")
	}
	if config.mysqlDSN == "" || config.redisURL == "" || config.apiKeyDeliveryRedisURL == "" || config.apiKeyDeliveryKEKFile == "" {
		return persistentStoreConfig{}, errors.New("MYSQL_DSN, REDIS_URL, API_KEY_DELIVERY_REDIS_URL, and API_KEY_DELIVERY_KEK_FILE are required for AUTH_STORE=mysql-redis")
	}
	if config.redisURL == config.apiKeyDeliveryRedisURL {
		return persistentStoreConfig{}, errors.New("API_KEY_DELIVERY_REDIS_URL must be distinct from REDIS_URL")
	}
	return config, nil
}

func openPersistentAuthStores() (authStores, error) {
	config, err := readPersistentStoreConfig()
	if err != nil {
		return authStores{}, err
	}
	// 密钥环必须在连接外部依赖前通过格式与文件权限校验。
	keyring, err := delivery.LoadKeyringFile(config.apiKeyDeliveryKEKFile, true)
	if err != nil {
		return authStores{}, fmt.Errorf("load API Key delivery keyring: %w", err)
	}
	db, err := mysqlrepo.Open(config.mysqlDSN)
	if err != nil {
		return authStores{}, err
	}
	db.SetMaxOpenConns(intEnv("MYSQL_MAX_OPEN_CONNS", 25))
	db.SetMaxIdleConns(intEnv("MYSQL_MAX_IDLE_CONNS", 10))
	db.SetConnMaxLifetime(durationEnv("MYSQL_CONN_MAX_LIFETIME", 30*time.Minute))
	db.SetConnMaxIdleTime(durationEnv("MYSQL_CONN_MAX_IDLE_TIME", 5*time.Minute))

	client, err := redisrepo.NewClient(config.redisURL)
	if err != nil {
		_ = db.Close()
		return authStores{}, err
	}
	deliveryClient, err := delivery.NewClient(config.apiKeyDeliveryRedisURL)
	if err != nil {
		_ = client.Close()
		_ = db.Close()
		return authStores{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), durationEnv("STORE_STARTUP_TIMEOUT", 5*time.Second))
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = deliveryClient.Close()
		_ = client.Close()
		_ = db.Close()
		return authStores{}, fmt.Errorf("ping mysql: %w", err)
	}
	if err := client.Ping(ctx).Err(); err != nil {
		_ = deliveryClient.Close()
		_ = client.Close()
		_ = db.Close()
		return authStores{}, fmt.Errorf("ping redis: %w", err)
	}
	if err := deliveryClient.Ping(ctx).Err(); err != nil {
		_ = deliveryClient.Close()
		_ = client.Close()
		_ = db.Close()
		return authStores{}, fmt.Errorf("ping API Key delivery redis: %w", err)
	}
	deliveryStore, err := delivery.NewStore(deliveryClient, keyring, delivery.Config{Logger: log.Default()})
	if err != nil {
		_ = deliveryClient.Close()
		_ = client.Close()
		_ = db.Close()
		return authStores{}, fmt.Errorf("initialize API Key delivery store: %w", err)
	}
	redisRepository := redisrepo.New(client, env("REDIS_AUTH_PREFIX", "una:{auth}:"))
	riskMySQLRepository := riskmysql.New(db)
	riskRedisRepository := riskredis.New(client, env("REDIS_RISK_PREFIX", "una:{risk}:"))
	apiKeyMySQLRepository := apikeymysql.New(db)
	referralMySQLRepository := referralmysql.New(db)
	walletMySQLRepository := walletmysql.New(db)
	paymentMySQLRepository := paymentmysql.New(db)
	billingMySQLRepository := billingmysql.New(db)
	if err := billingMySQLRepository.ConfigureLegacyChannelSource(config.legacyChannelSchema); err != nil {
		_ = client.Close()
		_ = deliveryClient.Close()
		_ = db.Close()
		return authStores{}, err
	}
	adminMySQLRepository := adminmysql.New(db)
	adminRedisRepository := adminredis.New(client, env("REDIS_ADMIN_AUTH_PREFIX", "una:{admin}:auth:"))
	adminAuditRepository := adminauditmysql.New(db)
	adminTaskRepository := taskadminmysql.New(db)
	return authStores{
		mysqlDB:         db,
		rateLimitClient: client,
		adminAccounts:   adminMySQLRepository, adminSettings: adminMySQLRepository, adminAudit: adminAuditRepository, adminTasks: adminTaskRepository, adminMFA: adminMySQLRepository, adminState: adminRedisRepository,
		users: mysqlrepo.New(db), identities: mysqlrepo.New(db), sessions: redisRepository, wechatStates: redisRepository, verification: redisRepository,
		riskRules: riskMySQLRepository, riskCounters: riskRedisRepository, riskEvents: riskMySQLRepository, riskAdmin: riskMySQLRepository,
		apiKeys: apiKeyMySQLRepository, apiKeyDelivery: deliveryStore, referrals: referralMySQLRepository, wallets: walletMySQLRepository, payments: paymentMySQLRepository,
		pricing: billingMySQLRepository, adminPricing: billingMySQLRepository, adminOps: billingMySQLRepository, userAdmin: mysqlrepo.New(db), channels: billingMySQLRepository, capabilities: billingMySQLRepository,
		close: func() error { return errors.Join(deliveryClient.Close(), client.Close(), db.Close()) },
	}, nil
}
