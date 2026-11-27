package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminaudit"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminops"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest"
	ingestmysql "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing/ingest/mysqlrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/captcha"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/channeladmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/config"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/imageapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/metrics"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
	paymenthttp "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment/http"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/ratelimit"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/rechargecode"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/referral"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/risk"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/taskadmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/useradmin"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
	"github.com/gin-gonic/gin"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	secret := os.Getenv("JWT_SECRET")
	accessTTL := durationEnv("ACCESS_TOKEN_TTL", 15*time.Minute)
	refreshTTL := durationEnv("REFRESH_TOKEN_TTL", 30*24*time.Hour)
	cost := intEnv("BCRYPT_COST", 12)
	stores, err := openAuthStores()
	if err != nil {
		log.Fatal(err)
	}
	referralService, err := referral.NewService(stores.referrals)
	if err != nil {
		log.Fatal("initialize referral service: ", err)
	}
	mailer, err := openMailer()
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		if err := stores.close(); err != nil {
			log.Printf("close authentication stores: %v", err)
		}
	}()
	production := strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production")
	riskSecret := strings.TrimSpace(os.Getenv("RISK_HMAC_SECRET"))
	if riskSecret == "" && !production {
		riskSecret = secret
	}
	bffMetadataSecret := strings.TrimSpace(os.Getenv("BFF_METADATA_SECRET"))
	adminBFFMetadataSecret := strings.TrimSpace(os.Getenv("ADMIN_BFF_METADATA_SECRET"))
	adminEnabled := boolEnv("ADMIN_AUTH_ENABLED", false)
	if err := validateProductionRiskSecrets(production, secret, riskSecret, bffMetadataSecret); err != nil {
		log.Fatal(err)
	}
	captchaEnforced := boolEnv("CAPTCHA_ENFORCEMENT_ENABLED", false)
	captchaProvider, err := openCaptchaProvider(production, captchaEnforced)
	if err != nil {
		log.Fatal("initialize captcha provider: ", err)
	}
	disposableDomains, err := openDisposableDomains(production, os.Getenv("DISPOSABLE_EMAIL_DOMAINS_FILE"))
	if err != nil {
		log.Fatal("load disposable email domains: ", err)
	}
	riskService, err := risk.NewService(stores.riskRules, stores.riskCounters, stores.riskEvents, risk.Config{
		HMACSecret: []byte(riskSecret), EnforceCaptcha: captchaEnforced, DisposableDomains: disposableDomains,
	})
	if err != nil {
		log.Fatal("initialize risk service: ", err)
	}
	service, err := auth.NewService(stores.users, stores.sessions, auth.Config{
		Issuer: env("JWT_ISSUER", "unaapi-business-api"), Secret: []byte(secret), AccessTTL: accessTTL, RefreshTTL: refreshTTL, BcryptCost: cost,
		RequireEmailVerification: boolEnv("EMAIL_VERIFICATION_REQUIRED", production),
		VerificationSecret:       []byte(os.Getenv("AUTH_CODE_SECRET")),
		VerificationCodeTTL:      durationEnv("EMAIL_VERIFY_TTL", 5*time.Minute),
		VerificationCooldown:     durationEnv("EMAIL_VERIFY_COOLDOWN", time.Minute),
		VerificationAttempts:     intEnv("EMAIL_VERIFY_MAX_ATTEMPTS", 5),
		VerificationLockout:      durationEnv("EMAIL_VERIFY_LOCKOUT", 10*time.Minute),
		PasswordResetTTL:         durationEnv("PASSWORD_RESET_TTL", 30*time.Minute),
		PasswordResetCooldown:    durationEnv("PASSWORD_RESET_COOLDOWN", time.Minute),
		EnumerationMinDelay:      durationEnv("AUTH_ENUMERATION_MIN_DELAY", 250*time.Millisecond),
		EnumerationJitter:        durationEnv("AUTH_ENUMERATION_JITTER", 150*time.Millisecond),
		ConsoleBaseURL:           env("CONSOLE_BASE_URL", "http://localhost:3000"),
		Verification:             stores.verification, Mailer: mailer, Risk: riskService, Referral: referralService,
		ExternalIdentities: stores.identities, WeChatState: stores.wechatStates,
		WeChat: openWeChatClient(), WeChatLoginEnabled: boolEnv("WECHAT_LOGIN_ENABLED", false),
	})
	if err != nil {
		log.Fatal("initialize authentication service: ", err)
	}
	var adminHandler *adminauth.Handler
	var channelHandler *channeladmin.Handler
	var channelService *channeladmin.Service
	var channelServiceErr error
	var adminOpsHandler *adminops.Handler
	var riskAdminHandler *risk.AdminHandler
	var taskAdminHandler *taskadmin.Handler
	var auditAdminHandler *adminaudit.Handler
	var adminSettingsHandler *adminauth.AdminSettingsHandler
	if err := validateProductionAdminSecrets(production, adminEnabled, secret, riskSecret, bffMetadataSecret, adminBFFMetadataSecret, os.Getenv("ADMIN_JWT_SECRET"), os.Getenv("ADMIN_CHALLENGE_HMAC_SECRET"), os.Getenv("ADMIN_RECOVERY_HMAC_SECRET")); err != nil {
		log.Fatal(err)
	}
	if adminEnabled {
		adminKeyring, loadErr := secretbox.LoadKeyringFile(strings.TrimSpace(os.Getenv("ADMIN_MFA_KEYRING_FILE")), production)
		if loadErr != nil {
			log.Fatal("load admin MFA keyring: ", loadErr)
		}
		adminService, serviceErr := adminauth.NewService(stores.adminAccounts, stores.adminMFA, stores.adminState, adminauth.Config{
			Issuer:        env("ADMIN_JWT_ISSUER", "unaapi-admin"),
			JWTSecret:     []byte(os.Getenv("ADMIN_JWT_SECRET")),
			ChallengeHMAC: []byte(os.Getenv("ADMIN_CHALLENGE_HMAC_SECRET")),
			RecoveryHMAC:  []byte(os.Getenv("ADMIN_RECOVERY_HMAC_SECRET")),
			Keyring:       adminKeyring,
			AccessTTL:     durationEnv("ADMIN_ACCESS_TOKEN_TTL", 10*time.Minute),
			RefreshTTL:    durationEnv("ADMIN_REFRESH_TOKEN_TTL", 12*time.Hour),
			ChallengeTTL:  durationEnv("ADMIN_CHALLENGE_TTL", 5*time.Minute),
			StepUpTTL:     durationEnv("ADMIN_STEP_UP_TTL", 5*time.Minute),
			BcryptCost:    cost,
		})
		if serviceErr != nil {
			log.Fatal("initialize admin authentication service: ", serviceErr)
		}
		adminHandler = adminauth.NewHandler(adminService, stores.adminSettings.(adminauth.PermissionRepository))
		settingsService, settingsErr := adminauth.NewAdminSettingsService(adminService, stores.adminSettings)
		if settingsErr != nil {
			log.Fatal("initialize admin settings service: ", settingsErr)
		}
		adminSettingsHandler = adminauth.NewAdminSettingsHandler(settingsService)
		riskAdminService, riskAdminErr := risk.NewAdminService(stores.riskAdmin, stores.riskEvents)
		if riskAdminErr != nil {
			log.Fatal("initialize risk admin service: ", riskAdminErr)
		}
		riskAdminHandler = risk.NewAdminHandler(riskAdminService)
		taskAdminService, taskAdminErr := taskadmin.NewService(stores.adminTasks)
		if taskAdminErr != nil {
			log.Fatal("initialize task admin service: ", taskAdminErr)
		}
		taskAdminHandler = taskadmin.NewHandler(taskAdminService)
		auditAdminService, auditAdminErr := adminaudit.NewService(stores.adminAudit)
		if auditAdminErr != nil {
			log.Fatal("initialize admin audit service: ", auditAdminErr)
		}
		auditAdminHandler = adminaudit.NewHandler(auditAdminService)
		channelKeyring, channelKeyErr := secretbox.LoadKeyringFile(strings.TrimSpace(os.Getenv("ADMIN_CHANNEL_KEYRING_FILE")), production)
		if channelKeyErr != nil {
			log.Fatal("load admin channel keyring: ", channelKeyErr)
		}
		allowedHosts := splitCSV(os.Getenv("ADMIN_CHANNEL_ALLOWED_HOSTS"))
		channelService, channelServiceErr = channeladmin.NewService(stores.channels, channelKeyring, channeladmin.ConnectionTester{
			Policy:  channeladmin.TargetPolicy{AllowedHosts: allowedHosts, AllowHTTP: !production && boolEnv("ADMIN_CHANNEL_ALLOW_HTTP", false)},
			Timeout: durationEnv("ADMIN_CHANNEL_TEST_TIMEOUT", 3*time.Second),
		})
		if channelServiceErr != nil {
			log.Fatal("initialize channel admin service: ", channelServiceErr)
		}
		channelHandler = channeladmin.NewHandler(channelService)
		adminOpsService, adminOpsErr := adminops.NewService(stores.adminOps)
		if adminOpsErr != nil {
			log.Fatal("initialize admin operations service: ", adminOpsErr)
		}
		adminOpsHandler = adminops.NewHandler(adminOpsService)
	}

	apiKeyService, err := apikey.NewService(stores.apiKeys, stores.apiKeyDelivery)
	if err != nil {
		log.Fatal("initialize API Key service: ", err)
	}

	walletService, err := wallet.NewService(stores.wallets)
	if err != nil {
		log.Fatal("initialize wallet service: ", err)
	}
	var userAdminHandler *useradmin.Handler
	if adminHandler != nil {
		userAdminService, userAdminErr := useradmin.NewService(stores.userAdmin, apiKeyService, walletService)
		if userAdminErr != nil {
			log.Fatal("initialize user admin service: ", userAdminErr)
		}
		userAdminHandler = useradmin.NewHandler(userAdminService)
	}
	paymentGateways, paymentDefaults, err := openPaymentGateways(production)
	if err != nil {
		log.Fatal("initialize payment gateways: ", err)
	}
	catalogService, err := billing.NewCatalogService(stores.pricing, stores.capabilities)
	if err != nil {
		log.Fatal("initialize model catalog service: ", err)
	}
	adminPricingService, err := billing.NewAdminPricingService(stores.adminPricing, channelService)
	if err != nil {
		log.Fatal("initialize admin pricing service: ", err)
	}
	compatibilityRepository, ok := stores.adminPricing.(billing.CompatibilityRepository)
	if !ok {
		log.Fatal("initialize compatibility repository: billing store does not implement compatibility contract")
	}
	compatibilityService, err := billing.NewCompatibilityService(compatibilityRepository)
	if err != nil {
		log.Fatal("initialize compatibility service: ", err)
	}
	paymentService, err := payment.NewService(stores.payments, paymentDefaults, paymentGateways...)
	if err != nil {
		log.Fatal("initialize payment service: ", err)
	}

	if production {
		gin.SetMode(gin.ReleaseMode)
	}
	router := gin.New()
	requestMetrics := metrics.NewCollector()
	metricsContext, stopMetrics := context.WithCancel(context.Background())
	defer stopMetrics()
	businessMetrics := metrics.NewBusinessSnapshotCache(metrics.NewBusinessSnapshotProvider(stores.mysqlDB, 2*time.Second), 2*time.Minute)
	go businessMetrics.Run(metricsContext, time.Minute)
	if err := configureTrustedProxies(router, os.Getenv("TRUSTED_PROXY_CIDRS")); err != nil {
		log.Fatal("configure trusted proxies: ", err)
	}
	router.Use(requestID(), trustedClientMetadata(bffMetadataSecret, adminBFFMetadataSecret), structuredRequestLogger(logger, []byte(riskSecret)), gin.Recovery(), securityHeaders(), cors(env("CONSOLE_ORIGIN", "http://localhost:3000")), requestMetrics.Middleware())
	if forkURL := strings.TrimSpace(os.Getenv("UNA_IMAGE_RESERVATION_FORK_URL")); forkURL != "" {
		if production || boolEnv("UNA_IMAGE_API_ENABLED", false) {
			log.Fatal("isolated image reservations cannot run with production or commercial images")
		}
		imageHandler, imageErr := imageapi.NewIsolatedHandler(stores.mysqlDB, forkURL, os.Getenv("UNAAPI_KEY_HMAC_SECRET"), os.Getenv("UNAAPI_KEY_HMAC_VERSION"))
		if imageErr != nil {
			log.Fatal("initialize isolated image reservations: ", imageErr)
		}
		router.Any("/v1/images/generations", gin.WrapH(imageHandler))
	} else if boolEnv("UNA_IMAGE_API_ENABLED", false) {
		imageHandler, imageErr := imageapi.NewCommercialHandler(stores.mysqlDB, os.Getenv("UNAAPI_KEY_HMAC_SECRET"), os.Getenv("UNAAPI_KEY_HMAC_VERSION"),
			os.Getenv("UNAAPI_KEY_HMAC_PREVIOUS_SECRET"), os.Getenv("UNAAPI_KEY_HMAC_PREVIOUS_VERSION"))
		if imageErr != nil {
			log.Fatal("initialize commercial image reservations: ", imageErr)
		}
		router.Any("/v1/images/generations", gin.WrapH(imageHandler))
	}
	billing.NewCatalogHandler(catalogService).RegisterRoutes(router.Group("/api/v1/models"))
	router.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "unaapi-business-api"}) })
	metrics.NewPrometheusHandler(requestMetrics, metrics.NewResourceSnapshotProvider(stores.mysqlDB), businessMetrics.Snapshot).RegisterRoutes(router)
	authHandler := auth.NewHandler(service, captchaProvider)
	authHandler.RegisterRoutes(router.Group("/api/v1/auth"))
	referralHandler := referral.NewHandler(referralService)
	referralHandler.RegisterRoutes(router.Group("/api/v1"), authHandler.RequireUser())
	if adminHandler != nil {
		adminHandler.RegisterRoutes(router.Group("/api/v1/admin/auth"))
		referralHandler.RegisterAdminReadRoutes(router.Group("/api/v1/admin"), adminHandler.Require("admin", false))
		referralHandler.RegisterAdminRoutes(router.Group("/api/v1/admin"), adminHandler.Require("admin", false), adminHandler.Require("admin", true))
		metrics.NewAdminHandler(requestMetrics, metrics.NewResourceSnapshotProvider(stores.mysqlDB)).RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermMetricsRead))
		ingestStatusService, ingestStatusErr := ingest.NewAdminStatusService(ingestmysql.New(stores.mysqlDB))
		if ingestStatusErr != nil {
			log.Fatal("initialize billing ingest status service: ", ingestStatusErr)
		}
		ingest.NewAdminStatusHandler(ingestStatusService).RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermBillingRead))
		billing.NewAdminPricingHandler(adminPricingService).RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermBillingRead), adminHandler.RequirePermissionStepUp(adminauth.PermPricingWrite))
		billing.NewCompatibilityHandler(compatibilityService).RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermBillingRead), adminHandler.RequirePermissionStepUp(adminauth.PermModelManage))
		channelHandler.RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermChannelRead), adminHandler.RequirePermissionStepUp(adminauth.PermChannelOperate))
		channelHandler.RegisterBatchRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermissionStepUp(adminauth.PermChannelOperate))
		adminOpsHandler.RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermLogsRead))
		userAdminHandler.RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermUserRead), adminHandler.RequirePermissionStepUp(adminauth.PermUserManage))
		riskAdminHandler.RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermLogsRead), adminHandler.RequirePermissionStepUp(adminauth.PermRiskWrite))
		taskAdminHandler.RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermLogsRead))
		auditAdminHandler.RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.RequirePermission(adminauth.PermLogsRead))
		adminSettingsHandler.RegisterRoutes(router.Group("/api/v1/admin"), adminHandler.Require("admin", false), adminHandler.Require("admin", true))
	}
	userRateLimit := func(c *gin.Context) { c.Next() }
	if boolEnv("BUSINESS_API_RATE_LIMIT_ENABLED", false) && stores.rateLimitClient != nil {
		limiter, limitErr := ratelimit.New(stores.rateLimitClient, env("REDIS_RATE_LIMIT_PREFIX", "una:ratelimit:v1"))
		if limitErr != nil {
			log.Fatal("initialize rate limiter: ", limitErr)
		}
		limitCount := intEnv("BUSINESS_API_RATE_LIMIT", 120)
		limitWindow := durationEnv("BUSINESS_API_RATE_LIMIT_DURATION", time.Minute)
		if limitCount <= 0 || limitWindow < time.Second {
			log.Fatal("invalid BUSINESS_API_RATE_LIMIT or BUSINESS_API_RATE_LIMIT_DURATION: values must be positive and duration at least 1s")
		}
		userRateLimit = ratelimit.Middleware(limiter, limitCount, int64(limitWindow/time.Second), func(c *gin.Context) string {
			return "user:" + c.GetString("user_id")
		})
	}
	userProtected := func(path string) *gin.RouterGroup {
		return router.Group(path, authHandler.RequireUser(), userRateLimit)
	}
	apikey.NewHandler(apiKeyService).RegisterRoutes(userProtected("/api/v1/api-keys"), func(c *gin.Context) { c.Next() })
	wallet.NewHandler(walletService).RegisterRoutes(userProtected("/api/v1/wallet"), func(c *gin.Context) { c.Next() })
	selfUsageRepo, ok := stores.pricing.(billing.SelfUsageRepository)
	if !ok {
		log.Fatal("initialize user usage: billing store does not implement self usage contract")
	}
	billing.NewSelfUsageHandler(selfUsageRepo).RegisterRoutes(userProtected("/api/v1/wallet"), func(c *gin.Context) { c.Next() })
	modelStatusRepo, ok := stores.pricing.(billing.ModelAvailabilityRepository)
	if !ok {
		log.Fatal("initialize model status: pricing store does not implement availability contract")
	}
	billing.NewModelAvailabilityHandler(modelStatusRepo).RegisterRoutes(userProtected("/api/v1"), func(c *gin.Context) { c.Next() })
	paymentHandler := paymenthttp.NewHandler(paymentService)
	paymentHandler.RegisterRoutes(userProtected("/api/v1/payments"), func(c *gin.Context) { c.Next() })
	paymentHandler.RegisterCallbackRoutes(router.Group("/api/v1/payment-callbacks"))
	if stores.mysqlDB != nil {
		codeHandler := rechargecode.NewHandler(rechargecode.New(stores.mysqlDB), paymentService)
		codeHandler.RegisterOwner(userProtected("/api/v1/recharge-code"))
		// Anonymous writes always require Redis, independently of user limiter config.
		publicLimit := func(c *gin.Context) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "SERVICE_UNAVAILABLE", "message": "充值码服务暂不可用"})
		}
		if stores.rateLimitClient != nil {
			limiter, err := ratelimit.New(stores.rateLimitClient, env("REDIS_RATE_LIMIT_PREFIX", "una:ratelimit:v1"))
			if err != nil {
				log.Fatal(err)
			}
			publicLimit = ratelimit.Middleware(limiter, 60, 60, func(c *gin.Context) string {
				ip := c.GetString("client_ip")
				if ip == "" {
					ip = c.ClientIP()
				}
				return "public-recharge:" + ip
			})
		}
		codeHandler.RegisterPublic(router.Group("/api/v1/public/recharge", publicLimit))
	}

	addr := env("HTTP_ADDR", ":8081")
	log.Printf("UnaAPI Business API listening on %s", addr)
	if err := serveHTTP(router, addr); err != nil {
		log.Printf("serve Business API: %v", err)
	}
}

// serveHTTP 在收到 SIGINT/SIGTERM 后停止接收新请求，并给正在处理的请求最多 30 秒完成。
func serveHTTP(handler http.Handler, addr string) error {
	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errorsCh := make(chan error, 1)
	go func() { errorsCh <- server.ListenAndServe() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-errorsCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful HTTP shutdown: %w", err)
		}
		if err := <-errorsCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func securityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		c.Next()
	}
}
func cors(origin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Origin") == origin {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Vary", "Origin")
			c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Client, X-Request-ID, X-Una-Device-ID")
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		}
		if c.Request.Method == http.MethodOptions {
			c.Status(http.StatusNoContent)
			c.Abort()
			return
		}
		c.Next()
	}
}
func env(key, fallback string) string {
	return config.String(key, fallback)
}
func durationEnv(key string, fallback time.Duration) time.Duration {
	value := config.String(key, "")
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		log.Fatalf("invalid %s: %v", key, err)
	}
	return parsed
}
func intEnv(key string, fallback int) int {
	parsed, err := config.Int(key, fallback)
	if err != nil {
		log.Fatalf("invalid %s: %v", key, err)
	}
	return parsed
}

func configureTrustedProxies(router *gin.Engine, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return router.SetTrustedProxies(nil)
	}
	parts := strings.Split(raw, ",")
	proxies := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			proxies = append(proxies, value)
		}
	}
	return router.SetTrustedProxies(proxies)
}

func requestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := strings.TrimSpace(c.GetHeader("X-Request-ID"))
		if len(id) > 64 || !safeRequestID(id) {
			id = newRequestID()
		}
		c.Set("request_id", id)
		c.Header("X-Request-ID", id)
		c.Next()
	}
}

func safeRequestID(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func newRequestID() string {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(value)
}

func trustedClientMetadata(secrets ...string) gin.HandlerFunc {
	trustedSecrets := make([][]byte, 0, len(secrets))
	for _, secret := range secrets {
		if value := strings.TrimSpace(secret); len(value) >= 32 {
			trustedSecrets = append(trustedSecrets, []byte(value))
		}
	}
	return func(c *gin.Context) {
		timestamp := strings.TrimSpace(c.GetHeader("X-Una-Metadata-Timestamp"))
		requestID := strings.TrimSpace(c.GetString("request_id"))
		ip := strings.TrimSpace(c.GetHeader("X-Una-Client-IP"))
		userAgent := c.GetHeader("X-Una-Client-User-Agent")
		deviceID := c.GetHeader("X-Una-Client-Device-ID")
		signature := strings.TrimSpace(c.GetHeader("X-Una-Metadata-Signature"))
		valid := validMetadataTimestamp(timestamp) && validClientIP(ip) && len(userAgent) <= 512 && len(deviceID) <= 256
		for _, secret := range trustedSecrets {
			if valid && validMetadataSignature(secret, timestamp, requestID, ip, userAgent, deviceID, signature) {
				if ip != "" {
					c.Set("client_ip", ip)
				}
				c.Set("client_user_agent", userAgent)
				c.Set("client_device_id", deviceID)
				break
			}
		}
		c.Next()
	}
}

func validMetadataTimestamp(value string) bool {
	stamp, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return false
	}
	delta := time.Now().Unix() - stamp
	return delta >= -10 && delta <= 60
}

func validClientIP(value string) bool { return value == "" || net.ParseIP(value) != nil }

func validMetadataSignature(secret []byte, timestamp, requestID, ip, userAgent, deviceID, signature string) bool {
	decoded, err := hex.DecodeString(signature)
	if err != nil || len(decoded) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(strings.Join([]string{timestamp, requestID, ip, userAgent, deviceID}, "\n")))
	return hmac.Equal(decoded, mac.Sum(nil))
}

func validateProductionAdminSecrets(production, enabled bool, secrets ...string) error {
	if !production || !enabled {
		return nil
	}
	if len(secrets) != 7 {
		return errors.New("invalid administrator secret configuration")
	}
	names := []string{"JWT_SECRET", "RISK_HMAC_SECRET", "BFF_METADATA_SECRET", "ADMIN_BFF_METADATA_SECRET", "ADMIN_JWT_SECRET", "ADMIN_CHALLENGE_HMAC_SECRET", "ADMIN_RECOVERY_HMAC_SECRET"}
	seen := make(map[string]string, len(secrets))
	for index, raw := range secrets {
		value := strings.TrimSpace(raw)
		if len(value) < 32 {
			return errors.New(names[index] + " must contain at least 32 bytes when administrator authentication is enabled in production")
		}
		if previous, exists := seen[value]; exists {
			return errors.New(names[index] + " must be distinct from " + previous + " in production")
		}
		seen[value] = names[index]
	}
	return nil
}

func validateProductionRiskSecrets(production bool, jwtSecret, riskSecret, metadataSecret string) error {
	if !production {
		return nil
	}
	if len(riskSecret) < 32 {
		return errors.New("RISK_HMAC_SECRET must contain at least 32 bytes in production")
	}
	if len(metadataSecret) < 32 {
		return errors.New("BFF_METADATA_SECRET must contain at least 32 bytes in production")
	}
	if riskSecret == jwtSecret || metadataSecret == jwtSecret || riskSecret == metadataSecret {
		return errors.New("JWT_SECRET, RISK_HMAC_SECRET, and BFF_METADATA_SECRET must be distinct in production")
	}
	return nil
}

func openCaptchaProvider(production, enforced bool) (captcha.Provider, error) {
	provider := strings.ToLower(env("CAPTCHA_PROVIDER", "disabled"))
	if !enforced {
		return captcha.DisabledProvider{}, nil
	}
	if provider != "turnstile" {
		return nil, errors.New("CAPTCHA_PROVIDER must be turnstile when CAPTCHA_ENFORCEMENT_ENABLED=true")
	}
	hostnames := splitCSV(os.Getenv("CAPTCHA_ALLOWED_HOSTNAMES"))
	if production && len(hostnames) == 0 {
		return nil, errors.New("CAPTCHA_ALLOWED_HOSTNAMES is required in production")
	}
	return captcha.NewTurnstileProvider(captcha.TurnstileConfig{
		Secret: os.Getenv("CAPTCHA_SECRET"), VerifyURL: env("CAPTCHA_VERIFY_URL", "https://challenges.cloudflare.com/turnstile/v0/siteverify"),
		AllowedHostnames: hostnames, Timeout: durationEnv("CAPTCHA_TIMEOUT", 5*time.Second),
	})
}

func splitCSV(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			result = append(result, value)
		}
	}
	return result
}

func openDisposableDomains(production bool, path string) (risk.DisposableDomainPolicy, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		if production {
			return nil, errors.New("DISPOSABLE_EMAIL_DOMAINS_FILE is required in production")
		}
		return risk.EmptyDomainSet(), nil
	}
	set, err := risk.LoadDomainSet(path)
	if err != nil {
		return nil, err
	}
	if production && set.Count() == 0 {
		return nil, errors.New("disposable email domain file must not be empty in production")
	}
	return set, nil
}
