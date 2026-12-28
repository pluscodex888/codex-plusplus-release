package router

import (
	"fmt"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/pkg/errorregression"

	// Import oauth package to register providers via init()
	_ "github.com/QuantumNous/new-api/oauth"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func SetApiRouter(router *gin.Engine) {
	apiRouter := router.Group("/api")
	apiRouter.Use(middleware.RouteTag("api"))
	apiRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	apiRouter.Use(middleware.DisableCache())
	apiRouter.Use(middleware.BodyStorageCleanup()) // 清理请求体存储
	apiRouter.Use(regressionAPIRateLimit())
	regressions := apiRouter.Group("/error-regressions", regressionAuth())
	errorregression.Register(regressions.Group("/new-api"), func(c *gin.Context) string {
		if actor := errorregression.WorkerActor(c.Request); actor != "" {
			return actor
		}
		return fmt.Sprintf("admin:%d", c.GetInt("id"))
	})
	cpaRegressions := regressions.Group("/cpa")
	cpaRegressions.GET("", controller.ProxyCPAErrorRegressions)
	cpaRegressions.GET("/:id", controller.ProxyCPAErrorRegressions)
	cpaRegressions.GET("/:id/context", controller.ProxyCPAErrorRegressions)
	cpaRegressions.PATCH("/:id", controller.ProxyCPAErrorRegressions)
	anonymousRequestBodyLimit := middleware.AnonymousRequestBodyLimit()
	{
		router.GET("/user/1Mj3OC16/epay", controller.EpayNotify)
		router.POST("/user/1Mj3OC16/epay", anonymousRequestBodyLimit, controller.EpayNotify)
		router.GET("/user/1Mj3OC16/epay-return", controller.EpayReturn)
		router.POST("/user/1Mj3OC16/epay-return", anonymousRequestBodyLimit, controller.EpayReturn)

		apiRouter.GET("/setup", controller.GetSetup)
		apiRouter.POST("/setup", anonymousRequestBodyLimit, controller.PostSetup)
		apiRouter.GET("/status", controller.GetStatus)
		apiRouter.GET("/ai-challenge/admin", middleware.AdminAuth(), controller.AIChallengeAdministration)
		apiRouter.GET("/ai-challenge/admin/history", middleware.AdminAuth(), controller.AIChallengeAdministration)
		apiRouter.POST("/ai-challenge/admin", middleware.AdminAuth(), controller.AIChallengeAdministration)
		apiRouter.POST("/internal/game/vouchers/:action", controller.GameVouchers)
		fishingRoute := apiRouter.Group("/fishing", middleware.UserAuth())
		fishingRoute.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store"); c.Next() })
		fishingRoute.POST("/MakeFish", middleware.CriticalRateLimit(), controller.FishingDraw)
		fishingRoute.POST("/QueryResult", controller.FishingQuery)
		fishingRoute.POST("/TypeConfig", controller.FishingTypeConfig)
		fishingRoute.POST("/getUserMoney", controller.FishingBalance)
		fishingRoute.POST("/GetGift", controller.FishingGifts)
		fishingRoute.POST("/History", controller.FishingHistory)
		fishingRoute.GET("/bag", controller.FishingBag)
		fishingRoute.POST("/sell", middleware.CriticalRateLimit(), controller.FishingSell)
		fishingRoute.POST("/sale-result", controller.FishingSaleQuery)
		fishingRoute.POST("/buy-bait", middleware.CriticalRateLimit(), controller.FishingBuyBait)
		fishingRoute.POST("/purchase-result", controller.FishingPurchaseQuery)
		fishingRoute.POST("/Sort", controller.FishingRank)
		fishingRoute.POST("/GetActive", controller.FishingActivity)
		fishingRoute.POST("/Activelist", controller.FishingActivity)
		fishingAdmin := apiRouter.Group("/fishing-admin", middleware.AdminAuth())
		fishingAdmin.GET("/configuration/:pond", controller.GetFishingAdmin)
		fishingAdmin.PUT("/configuration", middleware.CriticalRateLimit(), controller.PutFishingAdmin)
		fishingAdmin.GET("/history", controller.FishingAdminHistory)
		fishingAdmin.GET("/jackpot", controller.FishingJackpotAdmin)
		apiRouter.GET("/v1/users/me/cli-proxy/routing-status", middleware.UserAuth(), controller.GetSelfRoutingStatus)
		apiRouter.POST("/v1/users/me/cli-proxy/sessions/:session_id/register", middleware.UserAuth(), controller.SelfSessionChannel("register"))
		apiRouter.GET("/v1/users/me/cli-proxy/sessions/:session_id/status", middleware.UserAuth(), controller.SelfSessionChannel("status"))
		apiRouter.POST("/v1/users/me/cli-proxy/sessions/:session_id/entries", middleware.UserAuth(), controller.SelfSessionChannel("entries"))
		apiRouter.GET("/v1/admin/user-levels/ranking", middleware.AdminAuth(), controller.GetUserLevelRanking)
		apiRouter.GET("/uptime/status", controller.GetUptimeKumaStatus)
		apiRouter.GET("/models", middleware.UserAuth(), controller.DashboardListModels)
		apiRouter.GET("/status/test", middleware.AdminAuth(), controller.TestStatus)
		apiRouter.GET("/notice", controller.GetNotice)
		apiRouter.GET("/timed-pool/today", middleware.UserAuth(), controller.GetTimedPoolToday)
		apiRouter.POST("/timed-pool/purchase", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.BuyTimedPool)
		apiRouter.POST("/timed-pool/checkout", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.CheckoutTimedPool)
		apiRouter.DELETE("/timed-pool/orders/:trade", middleware.UserAuth(), controller.CancelTimedPoolPayment)
		apiRouter.GET("/timed-pool/payment/notify", controller.TimedPoolPaymentNotify)
		apiRouter.POST("/timed-pool/payment/notify", controller.TimedPoolPaymentNotify)
		apiRouter.GET("/timed-pool/payment/return", controller.TimedPoolPaymentReturn)
		apiRouter.POST("/timed-pool/payment/return", controller.TimedPoolPaymentReturn)
		apiRouter.GET("/timed-pool/admin", middleware.AdminAuth(), controller.GetTimedPoolAdmin)
		apiRouter.PUT("/timed-pool/admin", middleware.AdminAuth(), controller.PutTimedPoolAdmin)
		apiRouter.PUT("/timed-pool/admin/days/:date", middleware.AdminAuth(), controller.PutTimedPoolDay)
		apiRouter.DELETE("/timed-pool/admin/days/:date", middleware.AdminAuth(), controller.DeleteTimedPoolDay)
		apiRouter.DELETE("/timed-pool/admin/days", middleware.AdminAuth(), controller.DeleteTimedPoolDays)
		apiRouter.GET("/user-agreement", controller.GetUserAgreement)
		apiRouter.GET("/privacy-policy", controller.GetPrivacyPolicy)
		apiRouter.GET("/about", controller.GetAbout)
		//apiRouter.GET("/midjourney", controller.GetMidjourney)
		apiRouter.GET("/home_page_content", controller.GetHomePageContent)
		apiRouter.GET("/pricing", middleware.AdminAuth(), controller.GetPricing)
		apiRouter.POST("/internal/pool-routing/price-catalog", controller.PostPoolPriceCatalog)
		apiRouter.POST("/internal/pool-routing/stages/propose", controller.PostPoolStageProposal)
		apiRouter.POST("/internal/pool-routing/stages/receipt", controller.PostPoolStageReceipt)
		apiRouter.POST("/internal/pool-routing/stages/receipt-recovery", controller.PostPoolStageReceiptRecovery)
		apiRouter.POST("/internal/pool-routing/stages/receipt-correction", controller.PostPoolStageReceiptCorrection)
		perfMetricsRoute := apiRouter.Group("/perf-metrics")
		perfMetricsRoute.Use(middleware.HeaderNavModulePublicOrUserAuth("pricing"))
		{
			perfMetricsRoute.GET("/summary", controller.GetPerfMetricsSummary)
			perfMetricsRoute.GET("", controller.GetPerfMetrics)
		}
		apiRouter.GET("/rankings", middleware.HeaderNavModuleAuth("rankings"), controller.GetRankings)
		apiRouter.GET("/verification", middleware.EmailVerificationRateLimit(), middleware.TurnstileCheck(), controller.SendEmailVerification)
		apiRouter.GET("/reset_password", middleware.CriticalRateLimit(), middleware.TurnstileCheck(), controller.SendPasswordResetEmail)
		apiRouter.POST("/user/reset", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.ResetPassword)
		// OAuth routes - specific routes must come before :provider wildcard
		apiRouter.GET("/oauth/state", middleware.CriticalRateLimit(), controller.GenerateOAuthCode)
		apiRouter.POST("/oauth/email/bind", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.EmailBind)
		// Non-standard OAuth (WeChat, Telegram) - keep original routes
		apiRouter.GET("/oauth/wechat", middleware.CriticalRateLimit(), controller.WeChatAuth)
		apiRouter.POST("/oauth/wechat/bind", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.WeChatBind)
		apiRouter.GET("/oauth/telegram/login", middleware.CriticalRateLimit(), controller.TelegramLogin)
		apiRouter.GET("/oauth/telegram/bind", middleware.CriticalRateLimit(), controller.TelegramBind)
		// Standard OAuth providers (GitHub, Discord, OIDC, LinuxDO) - unified route
		apiRouter.GET("/oauth/:provider", middleware.CriticalRateLimit(), controller.HandleOAuth)
		apiRouter.GET("/ratio_config", middleware.CriticalRateLimit(), controller.GetRatioConfig)

		apiRouter.POST("/stripe/webhook", anonymousRequestBodyLimit, controller.StripeWebhook)
		apiRouter.POST("/creem/webhook", anonymousRequestBodyLimit, controller.CreemWebhook)
		apiRouter.POST("/waffo/webhook", anonymousRequestBodyLimit, controller.WaffoWebhook)
		// :env separates test vs prod URLs so the operator can register each
		// in Pancake's matching webhook slot; handler enforces env match.
		apiRouter.POST("/waffo-pancake/webhook/:env", anonymousRequestBodyLimit, controller.WaffoPancakeWebhook)

		// Universal secure verification routes
		apiRouter.POST("/verify", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.UniversalVerify)

		userRoute := apiRouter.Group("/user")
		{
			userRoute.POST("/register", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Register)
			userRoute.POST("/login", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Login)
			userRoute.GET("/answer-token-login", middleware.CriticalRateLimit(), controller.AnswerTokenLogin)
			userRoute.POST("/answer-token-login", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.AnswerTokenLogin)
			userRoute.POST("/login/2fa", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.Verify2FALogin)
			userRoute.POST("/passkey/login/begin", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.PasskeyLoginBegin)
			userRoute.POST("/passkey/login/finish", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.PasskeyLoginFinish)
			//userRoute.POST("/tokenlog", middleware.CriticalRateLimit(), controller.TokenLog)
			userRoute.GET("/ai-challenge/launch", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.AIChallengeLaunch)
			userRoute.GET("/logout", controller.Logout)
			userRoute.POST("/epay/notify", anonymousRequestBodyLimit, controller.EpayNotify)
			userRoute.GET("/epay/notify", controller.EpayNotify)
			userRoute.POST("/epay/return", anonymousRequestBodyLimit, controller.EpayReturn)
			userRoute.GET("/epay/return", controller.EpayReturn)
			userRoute.GET("/groups", controller.GetUserGroups)

			selfRoute := userRoute.Group("/")
			selfRoute.Use(middleware.UserAuth())
			{
				selfRoute.GET("/self/groups", controller.GetUserGroups)
				selfRoute.GET("/self", controller.GetSelf)
				selfRoute.GET("/game-entries", controller.GameEntries)
				selfRoute.GET("/self/routing-level", controller.GetSelfRoutingLevel)
				selfRoute.GET("/enterprise/team-association", controller.GetEnterpriseTeamAssociation)
				selfRoute.POST("/enterprise/team-association/applications", middleware.CriticalRateLimit(), controller.ApplyEnterpriseTeamAssociation)
				selfRoute.POST("/enterprise/team-association/applications/:application_id/withdraw", middleware.CriticalRateLimit(), controller.WithdrawEnterpriseTeamAssociation)
				selfRoute.GET("/enterprise/quota-requests", controller.GetEnterpriseEmployeeQuotaRequests)
				selfRoute.POST("/enterprise/quota-requests", middleware.CriticalRateLimit(), controller.CreateEnterpriseEmployeeQuotaRequest)
				selfRoute.GET("/models", controller.GetUserModels)
				selfRoute.PUT("/self", middleware.CriticalRateLimit(), controller.UpdateSelf)
				selfRoute.DELETE("/self", controller.DeleteSelf)
				selfRoute.GET("/token", controller.GenerateAccessToken)
				selfRoute.GET("/passkey", controller.PasskeyStatus)
				selfRoute.POST("/passkey/register/begin", controller.PasskeyRegisterBegin)
				selfRoute.POST("/passkey/register/finish", controller.PasskeyRegisterFinish)
				selfRoute.POST("/passkey/verify/begin", controller.PasskeyVerifyBegin)
				selfRoute.POST("/passkey/verify/finish", controller.PasskeyVerifyFinish)
				selfRoute.DELETE("/passkey", controller.PasskeyDelete)
				selfRoute.GET("/aff", controller.GetAffCode)
				selfRoute.GET("/agent-referral", controller.GetAgentReferral)
				selfRoute.GET("/topup/info", controller.GetTopUpInfo)
				selfRoute.GET("/topup/self", controller.GetUserTopUps)
				selfRoute.GET("/wallet/details", controller.GetUserWalletDetails)
				selfRoute.GET("/wallet/membership", controller.GetWalletMembership)
				selfRoute.GET("/wallet/voucher-store", controller.GetWalletVoucherStore)
				selfRoute.POST("/wallet/voucher-store/exchange", controller.ExchangeWalletVoucherCard)
				selfRoute.GET("/wallet/checkin", controller.GetWalletCheckinCalendar)
				selfRoute.POST("/wallet/checkin", controller.ClaimWalletCheckin)
				selfRoute.GET("/codex-mobile/android-download", middleware.CriticalRateLimit(), controller.DownloadCodexMobileAndroid)
				selfRoute.POST("/topup", middleware.CriticalRateLimit(), controller.TopUp)
				selfRoute.POST("/pay", middleware.CriticalRateLimit(), controller.RequestEpay)
				selfRoute.POST("/amount", controller.RequestAmount)
				selfRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.RequestStripePay)
				selfRoute.POST("/stripe/amount", controller.RequestStripeAmount)
				selfRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.RequestCreemPay)
				selfRoute.POST("/waffo/amount", controller.RequestWaffoAmount)
				selfRoute.POST("/waffo/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPay)
				selfRoute.POST("/waffo-pancake/amount", controller.RequestWaffoPancakeAmount)
				selfRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPancakePay)
				selfRoute.POST("/aff_transfer", controller.TransferAffQuota)
				selfRoute.PUT("/setting", controller.UpdateUserSetting)

				// 2FA routes
				selfRoute.GET("/2fa/status", controller.Get2FAStatus)
				selfRoute.POST("/2fa/setup", controller.Setup2FA)
				selfRoute.POST("/2fa/enable", controller.Enable2FA)
				selfRoute.POST("/2fa/disable", controller.Disable2FA)
				selfRoute.POST("/2fa/backup_codes", controller.RegenerateBackupCodes)

				// Check-in routes
				selfRoute.GET("/checkin", controller.GetCheckinStatus)
				selfRoute.POST("/checkin", middleware.TurnstileCheck(), controller.DoCheckin)

				// Custom OAuth bindings
				selfRoute.GET("/oauth/bindings", controller.GetUserOAuthBindings)
				selfRoute.DELETE("/oauth/bindings/:provider_id", controller.UnbindCustomOAuth)
			}

			adminRoute := userRoute.Group("/")
			adminRoute.Use(middleware.AdminAuth())
			{
				adminRoute.GET("/", controller.GetAllUsers)
				adminRoute.GET("/topup", controller.GetAllTopUps)
				adminRoute.GET("/topup/stats", controller.GetBillingAdminStats)
				adminRoute.GET("/topup/quota-transactions", controller.GetQuotaTransactions)
				adminRoute.GET("/wallet/membership/permissions", controller.AdminWalletMembershipPermissions)
				adminRoute.PUT("/wallet/membership/permissions", controller.AdminWalletMembershipPermissions)
				adminRoute.POST("/wallet/membership/gift", controller.AdminGiftWalletMembership)
				adminRoute.POST("/topup/complete", controller.AdminCompleteTopUp)
				adminRoute.POST("/topup/epay/reconcile", controller.AdminReconcileEpayTopUp)
				adminRoute.GET("/search", controller.SearchUsers)
				adminRoute.GET("/levels/ranking", controller.GetUserLevelRanking)
				adminRoute.GET("/:id/oauth/bindings", controller.GetUserOAuthBindingsByAdmin)
				adminRoute.DELETE("/:id/oauth/bindings/:provider_id", controller.UnbindCustomOAuthByAdmin)
				adminRoute.GET("/:id/devices", controller.GetUserDevices)
				adminRoute.GET("/:id/devices/:terminal_id/logs", controller.GetUserDeviceLogs)
				adminRoute.GET("/:id/devices/:terminal_id/logs/download", controller.DownloadUserDeviceLogs)
				adminRoute.DELETE("/:id/bindings/:binding_type", controller.AdminClearUserBinding)
				adminRoute.GET("/:id", controller.GetUser)
				adminRoute.POST("/", controller.CreateUser)
				adminRoute.POST("/manage", controller.ManageUser)
				adminRoute.PUT("/", controller.UpdateUser)
				adminRoute.DELETE("/:id", controller.DeleteUser)
				adminRoute.DELETE("/:id/reset_passkey", controller.AdminResetPasskey)

				// Admin 2FA routes
				adminRoute.GET("/2fa/stats", controller.Admin2FAStats)
				adminRoute.DELETE("/:id/2fa", controller.AdminDisable2FA)
			}
		}

		// Subscription billing (plans, purchase, admin management)
		subscriptionRoute := apiRouter.Group("/subscription")
		subscriptionRoute.Use(middleware.UserAuth())
		{
			subscriptionRoute.GET("/plans", controller.GetSubscriptionPlans)
			subscriptionRoute.GET("/self", controller.GetSubscriptionSelf)
			subscriptionRoute.PUT("/self/preference", controller.UpdateSubscriptionPreference)
			subscriptionRoute.POST("/balance/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestBalancePay)
			subscriptionRoute.POST("/epay/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestEpay)
			subscriptionRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestStripePay)
			subscriptionRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestCreemPay)
			subscriptionRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestWaffoPancakePay)
		}
		subscriptionAdminRoute := apiRouter.Group("/subscription/admin")
		subscriptionAdminRoute.Use(middleware.AdminAuth())
		{
			subscriptionAdminRoute.GET("/plans", controller.AdminListSubscriptionPlans)
			subscriptionAdminRoute.POST("/plans", controller.AdminCreateSubscriptionPlan)
			subscriptionAdminRoute.PUT("/plans/:id", controller.AdminUpdateSubscriptionPlan)
			subscriptionAdminRoute.PATCH("/plans/:id", controller.AdminUpdateSubscriptionPlanStatus)
			subscriptionAdminRoute.POST("/bind", controller.AdminBindSubscription)

			// User subscription management (admin)
			subscriptionAdminRoute.GET("/users/:id/subscriptions", controller.AdminListUserSubscriptions)
			subscriptionAdminRoute.POST("/users/:id/subscriptions", controller.AdminCreateUserSubscription)
			subscriptionAdminRoute.POST("/user_subscriptions/:id/invalidate", controller.AdminInvalidateUserSubscription)
			subscriptionAdminRoute.DELETE("/user_subscriptions/:id", controller.AdminDeleteUserSubscription)
		}

		// Subscription payment callbacks (no auth)
		apiRouter.POST("/subscription/epay/notify", anonymousRequestBodyLimit, controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/notify", controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/return", controller.SubscriptionEpayReturn)
		apiRouter.POST("/subscription/epay/return", anonymousRequestBodyLimit, controller.SubscriptionEpayReturn)
		optionRoute := apiRouter.Group("/option")
		optionRoute.Use(middleware.RootAuth())
		{
			optionRoute.GET("/", controller.GetOptions)
			optionRoute.PUT("/", controller.UpdateOption)
			optionRoute.POST("/payment_compliance", controller.ConfirmPaymentCompliance)
			optionRoute.GET("/channel_affinity_cache", controller.GetChannelAffinityCacheStats)
			optionRoute.DELETE("/channel_affinity_cache", controller.ClearChannelAffinityCache)
			optionRoute.POST("/rest_model_ratio", controller.ResetModelRatio)
			optionRoute.POST("/migrate_console_setting", controller.MigrateConsoleSetting) // 用于迁移检测的旧键，下个版本会删除
			optionRoute.GET("/waffo-pancake/catalog", controller.ListWaffoPancakeCatalog)
			optionRoute.POST("/waffo-pancake/pair", controller.CreateWaffoPancakePair)
			optionRoute.POST("/waffo-pancake/save", controller.SaveWaffoPancake)
			optionRoute.POST("/waffo-pancake/subscription-product", controller.CreateWaffoPancakeSubscriptionProduct)
			optionRoute.GET("/waffo-pancake/subscription-product-options", controller.ListWaffoPancakeSubscriptionProductOptions)
		}

		// Custom OAuth provider management (root only)
		customOAuthRoute := apiRouter.Group("/custom-oauth-provider")
		customOAuthRoute.Use(middleware.RootAuth())
		{
			customOAuthRoute.POST("/discovery", controller.FetchCustomOAuthDiscovery)
			customOAuthRoute.GET("/", controller.GetCustomOAuthProviders)
			customOAuthRoute.GET("/:id", controller.GetCustomOAuthProvider)
			customOAuthRoute.POST("/", controller.CreateCustomOAuthProvider)
			customOAuthRoute.PUT("/:id", controller.UpdateCustomOAuthProvider)
			customOAuthRoute.DELETE("/:id", controller.DeleteCustomOAuthProvider)
		}
		performanceRoute := apiRouter.Group("/performance")
		apiRouter.GET("/context-compression/health", middleware.AdminAuth(), controller.GetContextCompressionHealth)
		performanceRoute.Use(middleware.RootAuth())
		{
			performanceRoute.GET("/stats", controller.GetPerformanceStats)
			performanceRoute.DELETE("/disk_cache", controller.ClearDiskCache)
			performanceRoute.POST("/reset_stats", controller.ResetPerformanceStats)
			performanceRoute.POST("/gc", controller.ForceGC)
			performanceRoute.GET("/logs", controller.GetLogFiles)
			performanceRoute.DELETE("/logs", controller.CleanupLogFiles)
		}
		relayPoolRoute := apiRouter.Group("/relay-pool")
		{
			relayPoolRoute.GET("/models", middleware.RootAuth(), controller.GetRelayPoolModels)
			relayPoolRoute.PUT("/:group/models", middleware.RootAuth(), controller.UpdateRelayPoolModel)
			relayPoolRoute.GET("/options", middleware.RelayPoolUserAuth(), controller.GetUserRelayPoolOptions)
			relayPoolRoute.POST("/switch", middleware.RelayPoolUserAuth(), controller.SwitchUserRelayPool)
			relayPoolRoute.GET("/health", middleware.RootAuth(), controller.GetRelayPoolHealth)
			relayPoolRoute.PUT("/:group", middleware.RootAuth(), controller.UpdateRelayPoolMetadata)
		}
		registerTeamBridgeReadRoutes(apiRouter)
		registerTeamRuntimeRoutes(apiRouter)
		teamRoute := apiRouter.Group("/team")
		teamRoute.Use(middleware.UserAuth())
		registerTeamDashboardRoutes(teamRoute)
		{
			teamRoute.GET("/templates", controller.ListTeamTemplates)
			teamRoute.GET("/templates/:template_key", controller.GetTeamTemplate)
			teamRoute.GET("/instances", controller.ListUserTeams)
			teamRoute.POST("/instances", middleware.CriticalRateLimit(), controller.CreateUserTeam)
			teamRoute.GET("/instances/:id", controller.GetUserTeam)
			teamRoute.GET("/instances/:id/usage", controller.GetTeamUsage)
			teamRoute.GET("/instances/:id/usage/steps", controller.GetTeamUsageSteps)
			teamRoute.POST("/instances/:id/usage/compare", middleware.CriticalRateLimit(), controller.CompareTeamUsage)
			teamRoute.POST("/instances/:id/evaluations", middleware.CriticalRateLimit(), controller.FreezeTeamEvaluation)
			teamRoute.GET("/instances/:id/evaluations/:evaluation_id", controller.GetTeamEvaluation)
			teamRoute.POST("/instances/:id/evaluations/:evaluation_id/results", middleware.CriticalRateLimit(), controller.CaptureTeamEvaluationResult)
			teamRoute.GET("/instances/:id/evaluations/:evaluation_id/results/:result_id", controller.GetTeamEvaluationResult)
			teamRoute.GET("/instances/:id/evaluations/:evaluation_id/results/:result_id/summary", controller.GetTeamEvaluationSummary)
			teamRoute.POST("/instances/:id/evaluations/:evaluation_id/results/:result_id/quality-reviews", middleware.CriticalRateLimit(), controller.SubmitTeamEvaluationQualityReview)
			teamRoute.GET("/instances/:id/evaluations/:evaluation_id/results/:result_id/quality-reviews/:review_id", controller.GetTeamEvaluationQualityReview)
			teamRoute.GET("/instances/:id/configuration-snapshot", controller.GetUserTeamExecutionSnapshot)
			teamRoute.PATCH("/instances/:id", middleware.CriticalRateLimit(), controller.UpdateUserTeam)
			teamRoute.POST("/instances/:id/template-upgrade", middleware.CriticalRateLimit(), controller.UpgradeUserTeamTemplate)
			teamRoute.PATCH("/instances/:id/roles/:role_key/model", middleware.CriticalRateLimit(), controller.UpdateUserTeamRoleModel)
			teamRoute.PATCH("/instances/:id/roles/:role_key/display-name", middleware.CriticalRateLimit(), controller.UpdateUserTeamRoleDisplayName)
		}
		ratioSyncRoute := apiRouter.Group("/ratio_sync")
		ratioSyncRoute.Use(middleware.RootAuth())
		{
			ratioSyncRoute.GET("/channels", controller.GetSyncableChannels)
			ratioSyncRoute.POST("/fetch", controller.FetchUpstreamRatios)
		}
		registerChannelRoutes(apiRouter)
		registerAuthzRoutes(apiRouter)
		answerInternalRoute := apiRouter.Group("/internal/answer")
		{
			answerInternalRoute.POST("/default-token", controller.AnswerProvisionDefaultToken)
			answerInternalRoute.POST("/balance", controller.AnswerRelayBalance)
			answerInternalRoute.POST("/user-routing", controller.AnswerUserRouting)
			answerInternalRoute.POST("/welfare-credit", controller.AnswerWelfareCredit)
			answerInternalRoute.POST("/welfare-redeem", controller.AnswerWelfareRedeem)
			answerInternalRoute.POST("/welfare-ledgers", controller.AnswerWelfareLedgers)
			answerInternalRoute.POST("/mobile-wallet/details", controller.AnswerMobileWalletDetails)
			answerInternalRoute.POST("/mobile-wallet/paid-orders", controller.AnswerMobileWalletPaidOrders)
			answerInternalRoute.POST("/mobile-wallet/topup-info", controller.AnswerMobileWalletTopUpInfo)
			answerInternalRoute.POST("/mobile-wallet/amount", controller.AnswerMobileWalletAmount)
			answerInternalRoute.POST("/mobile-wallet/checkout", controller.AnswerMobileWalletCheckout)
		}
		answerQuotaRedPacketRoute := apiRouter.Group("/answer-internal/quota-red-packets")
		{
			answerQuotaRedPacketRoute.POST("/credit", controller.AnswerQuotaRedPacketCredit)
			answerQuotaRedPacketRoute.POST("/balance-batch", controller.AnswerQuotaRedPacketBalanceBatch)
			answerQuotaRedPacketRoute.GET("/:source_key/ledger", controller.AnswerQuotaRedPacketLedger)
		}
		agentReconciliationRoute := apiRouter.Group("/internal/v1/agent-reconciliation")
		{
			agentReconciliationRoute.GET("/manifests/:manifest_id", controller.GetAgentPaymentPeriodManifest)
			agentReconciliationRoute.GET("/manifests/:manifest_id/orders", controller.GetAgentPaymentPeriodManifestRows)
		}
		agentQuotaCreditRoute := apiRouter.Group("/internal/agent/quota-credit")
		{
			agentQuotaCreditRoute.POST("", controller.AgentQuotaCredit)
			agentQuotaCreditRoute.GET("/:biz_key", controller.GetAgentQuotaCredit)
		}
		agentRedemptionCodeRoute := apiRouter.Group("/internal/agent/redemption-codes")
		{
			agentRedemptionCodeRoute.POST("", controller.AgentRedemptionCodeBatchImport)
			agentRedemptionCodeRoute.GET("/:biz_key", controller.GetAgentRedemptionCodeBatch)
		}
		enterpriseInternalRoute := apiRouter.Group("/internal/v1/enterprise")
		{
			enterpriseInternalRoute.PUT("/accounts/:enterprise_id", controller.EnterpriseEnsureAccount)
			enterpriseInternalRoute.GET("/accounts/:enterprise_id/wallet", controller.EnterpriseGetWallet)
			enterpriseInternalRoute.GET("/accounts/:enterprise_id/ledger", controller.EnterpriseGetWalletLedger)
			enterpriseInternalRoute.GET("/accounts/:enterprise_id/points", controller.EnterpriseGetPointsWallet)
			enterpriseInternalRoute.GET("/accounts/:enterprise_id/points/ledger", controller.EnterpriseGetPointsLedger)
			enterpriseInternalRoute.POST("/points/allocations", controller.EnterpriseAllocatePoints)
			enterpriseInternalRoute.GET("/recharge/packages", controller.EnterpriseListRechargePackages)
			enterpriseInternalRoute.POST("/recharge/preview", controller.EnterprisePreviewRecharge)
			enterpriseInternalRoute.POST("/recharge/orders", controller.EnterpriseCreateRechargeOrder)
			enterpriseInternalRoute.GET("/recharge/orders", controller.EnterpriseListRechargeOrders)
			enterpriseInternalRoute.GET("/recharge/orders/:order_id", controller.EnterpriseGetRechargeOrder)
			enterpriseInternalRoute.POST("/quota-transfers", controller.EnterpriseCreateQuotaTransfer)
			enterpriseInternalRoute.GET("/quota-transfers/:transfer_id", controller.EnterpriseGetQuotaTransfer)
			enterpriseInternalRoute.GET("/quota-transfers/:transfer_id/conversion-details", controller.EnterpriseGetQuotaTransferConversionDetails)
			enterpriseInternalRoute.POST("/member-projections", controller.EnterpriseApplyMemberProjection)
			enterpriseInternalRoute.POST("/member-projection-snapshots/start", controller.EnterpriseStartMemberProjectionSnapshot)
			enterpriseInternalRoute.PUT("/member-projection-snapshots/:snapshot_id/chunks/:chunk_no", controller.EnterprisePutMemberProjectionSnapshotChunk)
			enterpriseInternalRoute.POST("/member-projection-snapshots/:snapshot_id/complete", controller.EnterpriseCompleteMemberProjectionSnapshot)
		}
		// Manual wallet adjustments have a dedicated caller identity and must
		// never inherit the ordinary enterprise integration allowlist.
		enterpriseAdjustmentRoute := apiRouter.Group("/internal/v1/enterprise/wallet-adjustments")
		{
			enterpriseAdjustmentRoute.POST("", controller.EnterpriseApplyWalletAdjustment)
			enterpriseAdjustmentRoute.GET("/:adjustment_id", controller.EnterpriseGetWalletAdjustment)
		}
		tokenRoute := apiRouter.Group("/token")
		tokenRoute.Use(middleware.UserAuth())
		{
			tokenRoute.GET("/", controller.GetAllTokens)
			tokenRoute.GET("/search", middleware.SearchRateLimit(), controller.SearchTokens)
			tokenRoute.GET("/:id", controller.GetToken)
			tokenRoute.POST("/:id/key", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKey)
			tokenRoute.POST("/", controller.AddToken)
			tokenRoute.PUT("/", controller.UpdateToken)
			tokenRoute.DELETE("/:id", controller.DeleteToken)
			tokenRoute.POST("/batch", controller.DeleteTokenBatch)
			tokenRoute.POST("/batch/keys", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKeysBatch)
		}

		usageRoute := apiRouter.Group("/usage")
		usageRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			tokenUsageRoute := usageRoute.Group("/token")
			tokenUsageRoute.Use(middleware.TokenAuthReadOnly())
			{
				tokenUsageRoute.GET("/", controller.GetTokenUsage)
			}
		}

		rewardRoute := apiRouter.Group("/reward")
		rewardRoute.Use(middleware.CORS(), middleware.CriticalRateLimit(), middleware.TokenAuthReadOnly())
		{
			rewardRoute.GET("/device/identity", controller.GetDeviceRewardIdentity)
			rewardRoute.POST("/device/claim", controller.ClaimDeviceReward)
		}

		rewardAdminRoute := apiRouter.Group("/reward-admin")
		rewardAdminRoute.Use(middleware.AdminAuth())
		{
			rewardAdminRoute.GET("/settings", controller.GetRewardSettings)
			rewardAdminRoute.GET("/stats", controller.GetRewardStats)
			rewardAdminRoute.GET("/grants", controller.GetRewardGrants)
			rewardAdminRoute.GET("/device-attempts", controller.GetDeviceRewardAttempts)
		}

		cyberRiskAdminRoute := apiRouter.Group("/risk-admin")
		cyberRiskAdminRoute.Use(middleware.AdminAuth())
		{
			cyberRiskAdminRoute.GET("/events", controller.GetCyberRiskEvents)
			cyberRiskAdminRoute.POST("/events/:id/review", controller.ReviewCyberRiskEvent)
			cyberRiskAdminRoute.GET("/keywords", controller.GetCyberRiskKeywords)
			cyberRiskAdminRoute.POST("/keywords", controller.CreateCyberRiskKeyword)
			cyberRiskAdminRoute.PUT("/keywords/:id", controller.UpdateCyberRiskKeyword)
			cyberRiskAdminRoute.DELETE("/keywords/:id", controller.DeleteCyberRiskKeyword)
		}

		redemptionRoute := apiRouter.Group("/redemption")
		redemptionRoute.Use(middleware.AdminAuth())
		{
			redemptionRoute.GET("/", controller.GetAllRedemptions)
			redemptionRoute.GET("/search", controller.SearchRedemptions)
			redemptionRoute.GET("/:id", controller.GetRedemption)
			redemptionRoute.POST("/", controller.AddRedemption)
			redemptionRoute.PUT("/", controller.UpdateRedemption)
			redemptionRoute.DELETE("/invalid", controller.DeleteInvalidRedemption)
			redemptionRoute.DELETE("/:id", controller.DeleteRedemption)
		}
		logRoute := apiRouter.Group("/log")
		logRoute.GET("/", middleware.AdminAuth(), controller.GetAllLogs)
		// Legacy synchronous direct-delete route used only by the classic frontend.
		// TODO: remove once the classic frontend is removed; the default frontend uses /system-task/log-cleanup.
		logRoute.DELETE("/", middleware.RootAuth(), controller.DeleteHistoryLogs)
		logRoute.GET("/stat", middleware.AdminAuth(), controller.GetLogsStat)
		logRoute.GET("/context/:request_id", middleware.AdminAuth(), controller.GetRequestContextAudit)
		logRoute.GET("/self/stat", middleware.UserAuth(), controller.GetLogsSelfStat)
		logRoute.GET("/channel_affinity_usage_cache", middleware.AdminAuth(), controller.GetChannelAffinityUsageCacheStats)
		logRoute.GET("/search", middleware.AdminAuth(), controller.SearchAllLogs)
		logRoute.GET("/self", middleware.UserAuth(), controller.GetUserLogs)
		logRoute.GET("/self/search", middleware.UserAuth(), middleware.SearchRateLimit(), controller.SearchUserLogs)

		retentionRoute := apiRouter.Group("/retention-analysis")
		{
			retentionRoute.GET("/cohorts", middleware.AdminAuth(), controller.GetRetentionAnalysis)
			retentionRoute.GET("/nsis-install/daily", middleware.AdminAuth(), controller.GetNSISInstallDaily)
			retentionRoute.GET("/nsis-install/days/:date", middleware.AdminAuth(), controller.GetNSISInstallDay)
			retentionRoute.GET("/nsis-install/weekly", middleware.AdminAuth(), controller.GetNSISInstallWeekly)
			retentionRoute.GET("/cohort-users", middleware.AdminAuth(), controller.GetRetentionCohortUsers)
			retentionRoute.GET("/job-status", middleware.AdminAuth(), controller.GetRetentionAnalysisJob)
			retentionRoute.POST("/rebuild", middleware.RootAuth(), controller.RebuildRetentionAnalysis)
		}

		systemTaskRoute := apiRouter.Group("/system-task")
		systemTaskRoute.Use(middleware.RootAuth())
		{
			systemTaskRoute.POST("/log-cleanup", controller.CreateLogCleanupSystemTask)
			systemTaskRoute.GET("/list", controller.ListSystemTasks)
			systemTaskRoute.GET("/current", controller.GetCurrentSystemTask)
			systemTaskRoute.GET("/:task_id", controller.GetSystemTask)
		}
		systemInfoRoute := apiRouter.Group("/system-info")
		systemInfoRoute.Use(middleware.RootAuth())
		{
			systemInfoRoute.GET("/instances", controller.ListSystemInstances)
		}
		enterpriseReconciliationRoute := apiRouter.Group("/enterprise-reconciliation")
		enterpriseReconciliationRoute.Use(middleware.RootAuth())
		{
			enterpriseReconciliationRoute.POST("/cny-v3", middleware.CriticalRateLimit(), controller.AdminReconcileEnterpriseCNYV3)
		}
		pro20ProfitRoute := apiRouter.Group("/pro20-profit")
		pro20ProfitRoute.Use(middleware.RootAuth())
		{
			pro20ProfitRoute.GET("/report", controller.GetPro20ProfitReport)
			pro20ProfitRoute.POST("/scan", controller.RunPro20QuotaScan)
			pro20ProfitRoute.PATCH("/cards/:card_id/weight", controller.UpdatePro20CardWeight)
		}
		agentAccountingRoute := apiRouter.Group("/agent-accounting")
		agentAccountingRoute.Use(middleware.RootAuth())
		{
			agentAccountingRoute.GET("/provider-statements", controller.ListAgentProviderStatements)
			agentAccountingRoute.POST("/provider-statements", controller.SubmitAgentProviderStatement)
			agentAccountingRoute.POST(
				"/provider-statements/:id/approve",
				middleware.SecureVerificationRequired(),
				controller.ApproveAgentProviderStatement,
			)
			agentAccountingRoute.GET("/settlement-imports", controller.ListAgentSettlementImports)
			agentAccountingRoute.POST(
				"/settlement-imports",
				middleware.SecureVerificationRequired(),
				controller.SubmitAgentSettlementImport,
			)
			agentAccountingRoute.GET("/settlement-imports/:id", controller.GetAgentSettlementImport)
			agentAccountingRoute.POST(
				"/settlement-imports/:id/approve",
				middleware.SecureVerificationRequired(),
				controller.ApproveAgentSettlementImport,
			)
			agentAccountingRoute.GET("/adjustment-imports", controller.ListAgentAdjustmentImports)
			agentAccountingRoute.POST(
				"/adjustment-imports",
				middleware.SecureVerificationRequired(),
				controller.SubmitAgentAdjustmentImport,
			)
			agentAccountingRoute.GET("/adjustment-imports/:id", controller.GetAgentAdjustmentImport)
			agentAccountingRoute.POST(
				"/adjustment-imports/:id/approve",
				middleware.SecureVerificationRequired(),
				controller.ApproveAgentAdjustmentImport,
			)
		}

		dataRoute := apiRouter.Group("/data")
		dataRoute.GET("/", middleware.AdminAuth(), controller.GetAllQuotaDates)
		dataRoute.GET("/users", middleware.AdminAuth(), controller.GetQuotaDatesByUser)
		dataRoute.GET("/self", middleware.UserAuth(), controller.GetUserQuotaDates)
		dataRoute.GET("/flow", middleware.AdminAuth(), controller.GetAllFlowQuotaDates)
		dataRoute.GET("/flow/self", middleware.UserAuth(), controller.GetUserFlowQuotaDates)

		logRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			logRoute.GET("/token", middleware.TokenAuthReadOnly(), controller.GetLogByKey)
		}
		groupRoute := apiRouter.Group("/group")
		groupRoute.Use(middleware.AdminAuth())
		{
			groupRoute.GET("/", controller.GetGroups)
		}

		prefillGroupRoute := apiRouter.Group("/prefill_group")
		prefillGroupRoute.Use(middleware.AdminAuth())
		{
			prefillGroupRoute.GET("/", controller.GetPrefillGroups)
			prefillGroupRoute.POST("/", controller.CreatePrefillGroup)
			prefillGroupRoute.PUT("/", controller.UpdatePrefillGroup)
			prefillGroupRoute.DELETE("/:id", controller.DeletePrefillGroup)
		}

		mjRoute := apiRouter.Group("/mj")
		mjRoute.GET("/self", middleware.UserAuth(), controller.GetUserMidjourney)
		mjRoute.GET("/", middleware.AdminAuth(), controller.GetAllMidjourney)

		taskRoute := apiRouter.Group("/task")
		{
			taskRoute.GET("/self", middleware.UserAuth(), controller.GetUserTask)
			taskRoute.GET("/", middleware.AdminAuth(), controller.GetAllTask)
		}

		vendorRoute := apiRouter.Group("/vendors")
		vendorRoute.Use(middleware.AdminAuth())
		{
			vendorRoute.GET("/", controller.GetAllVendors)
			vendorRoute.GET("/search", controller.SearchVendors)
			vendorRoute.GET("/:id", controller.GetVendorMeta)
			vendorRoute.POST("/", controller.CreateVendorMeta)
			vendorRoute.PUT("/", controller.UpdateVendorMeta)
			vendorRoute.DELETE("/:id", controller.DeleteVendorMeta)
		}

		modelsRoute := apiRouter.Group("/models")
		modelsRoute.Use(middleware.AdminAuth())
		{
			modelsRoute.GET("/sync_upstream/preview", controller.SyncUpstreamPreview)
			modelsRoute.POST("/sync_upstream", controller.SyncUpstreamModels)
			modelsRoute.GET("/missing", controller.GetMissingModels)
			modelsRoute.GET("/", controller.GetAllModelsMeta)
			modelsRoute.GET("/search", controller.SearchModelsMeta)
			modelsRoute.GET("/:id", controller.GetModelMeta)
			modelsRoute.POST("/", controller.CreateModelMeta)
			modelsRoute.PUT("/", controller.UpdateModelMeta)
			modelsRoute.DELETE("/:id", controller.DeleteModelMeta)
		}

		// Deployments (model deployment management)
		deploymentsRoute := apiRouter.Group("/deployments")
		deploymentsRoute.Use(middleware.AdminAuth())
		{
			deploymentsRoute.GET("/settings", controller.GetModelDeploymentSettings)
			deploymentsRoute.POST("/settings/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/", controller.GetAllDeployments)
			deploymentsRoute.GET("/search", controller.SearchDeployments)
			deploymentsRoute.POST("/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/hardware-types", controller.GetHardwareTypes)
			deploymentsRoute.GET("/locations", controller.GetLocations)
			deploymentsRoute.GET("/available-replicas", controller.GetAvailableReplicas)
			deploymentsRoute.POST("/price-estimation", controller.GetPriceEstimation)
			deploymentsRoute.GET("/check-name", controller.CheckClusterNameAvailability)
			deploymentsRoute.POST("/", controller.CreateDeployment)

			deploymentsRoute.GET("/:id", controller.GetDeployment)
			deploymentsRoute.GET("/:id/logs", controller.GetDeploymentLogs)
			deploymentsRoute.GET("/:id/containers", controller.ListDeploymentContainers)
			deploymentsRoute.GET("/:id/containers/:container_id", controller.GetContainerDetails)
			deploymentsRoute.PUT("/:id", controller.UpdateDeployment)
			deploymentsRoute.PUT("/:id/name", controller.UpdateDeploymentName)
			deploymentsRoute.POST("/:id/extend", controller.ExtendDeployment)
			deploymentsRoute.DELETE("/:id", controller.DeleteDeployment)
		}
	}
}

// regressionAuth keeps the existing root-only dashboard access while allowing
// the fixed-secret worker to list, claim, fetch context, and update regression
// records through the dedicated regression namespace only.
func regressionAuth() gin.HandlerFunc {
	rootAuth := middleware.RootAuth()
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		workerPath := regressionWorkerPath(path)
		if workerPath && errorregression.WorkerSecretValid(c.Request) {
			c.Next()
			return
		}
		rootAuth(c)
	}
}
