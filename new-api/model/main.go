package model

import (
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/clickhouse"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var commonGroupCol string
var commonKeyCol string
var commonTrueVal string
var commonFalseVal string

var logKeyCol string
var logGroupCol string

func initCol() {
	// init common column names
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		commonGroupCol = `"group"`
		commonKeyCol = `"key"`
		commonTrueVal = "true"
		commonFalseVal = "false"
	} else {
		commonGroupCol = "`group`"
		commonKeyCol = "`key`"
		commonTrueVal = "1"
		commonFalseVal = "0"
	}
	switch common.LogDatabaseType() {
	case common.DatabaseTypePostgreSQL:
		logGroupCol = `"group"`
		logKeyCol = `"key"`
	default:
		logGroupCol = "`group`"
		logKeyCol = "`key`"
	}
}

var DB *gorm.DB

var LOG_DB *gorm.DB

func CheckSetup() {
	setup := GetSetup()
	if setup == nil {
		// No setup record exists, check if we have a root user
		if RootUserExists() {
			common.SysLog("system is not initialized, but root user exists")
			// Create setup record
			newSetup := Setup{
				Version:       common.Version,
				InitializedAt: time.Now().Unix(),
			}
			err := DB.Create(&newSetup).Error
			if err != nil {
				common.SysLog("failed to create setup record: " + err.Error())
			}
			constant.Setup = true
		} else {
			common.SysLog("system is not initialized and no root user exists")
			constant.Setup = false
		}
	} else {
		// Setup record exists, system is initialized
		common.SysLog("system is already initialized at: " + time.Unix(setup.InitializedAt, 0).String())
		constant.Setup = true
	}
}

func isClickHouseDSN(dsn string) bool {
	return strings.HasPrefix(dsn, "clickhouse://") ||
		strings.HasPrefix(dsn, "tcp://") ||
		strings.HasPrefix(dsn, "http://") ||
		strings.HasPrefix(dsn, "https://")
}

func normalizeClickHouseDSN(dsn string) string {
	parsed, err := url.Parse(dsn)
	if err != nil || parsed.Scheme != "https" {
		return dsn
	}
	query := parsed.Query()
	if _, ok := query["secure"]; !ok {
		query.Set("secure", "true")
		parsed.RawQuery = query.Encode()
	}
	return parsed.String()
}

func chooseDB(envName string, isLog bool) (*gorm.DB, common.DatabaseType, error) {
	dsn := os.Getenv(envName)
	if dsn != "" {
		if isClickHouseDSN(dsn) {
			if !isLog {
				return nil, "", fmt.Errorf("%s does not support ClickHouse; use SQLite, MySQL, or PostgreSQL for the primary database and LOG_SQL_DSN for ClickHouse logs", envName)
			}
			common.SysLog("using ClickHouse as log database")
			db, err := gorm.Open(clickhouse.Open(normalizeClickHouseDSN(dsn)), &gorm.Config{
				PrepareStmt: false,
			})
			return db, common.DatabaseTypeClickHouse, err
		}
		if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
			// Use PostgreSQL
			common.SysLog("using PostgreSQL as database")
			db, err := gorm.Open(postgres.New(postgres.Config{
				DSN:                  dsn,
				PreferSimpleProtocol: true, // disables implicit prepared statement usage
			}), &gorm.Config{
				PrepareStmt: true, // precompile SQL
			})
			return db, common.DatabaseTypePostgreSQL, err
		}
		if strings.HasPrefix(dsn, "local") {
			common.SysLog("SQL_DSN not set, using SQLite as database")
			db, err := gorm.Open(sqlite.Open(common.SQLitePath), &gorm.Config{
				PrepareStmt: true, // precompile SQL
			})
			return db, common.DatabaseTypeSQLite, err
		}
		// Use MySQL
		common.SysLog("using MySQL as database")
		// check parseTime
		if !strings.Contains(dsn, "parseTime") {
			if strings.Contains(dsn, "?") {
				dsn += "&parseTime=true"
			} else {
				dsn += "?parseTime=true"
			}
		}
		db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
			PrepareStmt: true, // precompile SQL
		})
		return db, common.DatabaseTypeMySQL, err
	}
	// Use SQLite
	common.SysLog("SQL_DSN not set, using SQLite as database")
	db, err := gorm.Open(sqlite.Open(common.SQLitePath), &gorm.Config{
		PrepareStmt: true, // precompile SQL
	})
	return db, common.DatabaseTypeSQLite, err
}

func InitDB() (err error) {
	db, dbType, err := chooseDB("SQL_DSN", false)
	if err == nil {
		common.SetMainDatabaseType(dbType)
		if os.Getenv("LOG_SQL_DSN") == "" {
			common.SetLogDatabaseType(dbType)
		}
		initCol()
		if common.DebugEnabled {
			db = db.Debug()
		}
		DB = db
		// MySQL charset/collation startup check: ensure Chinese-capable charset
		if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
			if err := checkMySQLChineseSupport(DB); err != nil {
				panic(err)
			}
		}
		if err := InitAnswerIdentity(); err != nil {
			return err
		}
		sqlDB, err := DB.DB()
		if err != nil {
			return err
		}
		sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100))
		sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 1000))
		sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60)))

		if !common.IsMasterNode {
			return nil
		}
		if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
			//_, _ = sqlDB.Exec("ALTER TABLE channels MODIFY model_mapping TEXT;") // TODO: delete this line when most users have upgraded
		}
		common.SysLog("database migration started")
		err = migrateDB()
		return err
	} else {
		common.FatalLog(err)
	}
	return err
}

func InitLogDB() (err error) {
	if os.Getenv("LOG_SQL_DSN") == "" {
		LOG_DB = DB
		common.SetLogDatabaseType(common.MainDatabaseType())
		initCol()
		return
	}
	db, dbType, err := chooseDB("LOG_SQL_DSN", true)
	if err == nil {
		common.SetLogDatabaseType(dbType)
		initCol()
		if common.DebugEnabled {
			db = db.Debug()
		}
		LOG_DB = db
		// If log DB is MySQL, also ensure Chinese-capable charset
		if common.UsingLogDatabase(common.DatabaseTypeMySQL) {
			if err := checkMySQLChineseSupport(LOG_DB); err != nil {
				panic(err)
			}
		}
		sqlDB, err := LOG_DB.DB()
		if err != nil {
			return err
		}
		sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100))
		sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 1000))
		sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60)))

		if !common.IsMasterNode {
			return nil
		}
		common.SysLog("database migration started")
		err = migrateLOGDB()
		return err
	} else {
		common.FatalLog(err)
	}
	return err
}

func migrateDB() error {
	// Migrate price_amount column from float/double to decimal for existing tables
	migrateSubscriptionPlanPriceAmount()
	if err := migratePaymentOrderMoneyColumns(); err != nil {
		return err
	}
	// Migrate model_limits column from varchar to text for existing tables
	if err := migrateTokenModelLimitsToText(); err != nil {
		return err
	}

	err := DB.AutoMigrate(
		&Channel{},
		&Token{},
		&User{},
		&PasskeyCredential{},
		&Option{},
		&Redemption{},
		&AgentRedemptionBindingOutbox{},
		&AgentRedemptionCodeBatch{},
		&Ability{},
		&Log{},
		&Midjourney{},
		&TopUp{},
		&TopUpRefund{},
		&EpayOrderReconciliation{},
		&AgentAccountingSequence{},
		&AgentPaymentOrderSequence{},
		&AgentPaymentSourceSequence{},
		&AgentPaymentPeriodCloseReservation{},
		&AgentPaymentReconciliation{},
		&AgentPaymentAdjustment{},
		&AgentPaymentAdjustmentReportBinding{},
		&AgentPaymentAdjustmentImportReport{},
		&AgentPaymentAdjustmentImportTotal{},
		&AgentPaymentAdjustmentImportLine{},
		&AgentPaymentSignedAdjustment{},
		&AgentPaymentCorrectionRequest{},
		&AgentPaymentEvidenceClaim{},
		&AgentPaymentReportArtifact{},
		&AgentFinancialAuditEvent{},
		&AgentStripeAdjustmentNotice{},
		&AgentStripeAdjustmentEvidenceSet{},
		&AgentStripeAdjustmentArtifact{},
		&AgentStripeAdjustmentEvidenceMember{},
		&AgentEventOutbox{},
		&AgentPaymentExclusion{},
		&AgentPaymentPeriodCloseState{},
		&AgentPaymentPeriodManifest{},
		&AgentPaymentPeriodManifestRow{},
		&AgentPaymentProviderStatement{},
		&AgentPaymentSettlementReportBinding{},
		&AgentPaymentSettlementImportBatch{},
		&AgentPaymentSettlementImportLine{},
		&AgentManifestNonce{},
		&AgentQuotaCreditReceipt{},
		&AgentQuotaCreditNonce{},
		&TeamTemplate{},
		&TeamTemplateRole{},
		&Team{},
		&TeamRole{},
		&TeamExecutionSnapshot{},
		&TeamProject{},
		&TeamProjectRepositoryBinding{},
		&TeamProjectProgressSnapshot{},
		&TeamProjectArchivePreparationItem{},
		&TeamProjectFactCapture{},
		&TeamProjectFactCaptureHead{},
		&TeamProjectFactCaptureSource{},
		&TeamProjectFactPage{},
		&TeamProjectExecutionIndex{},
		&TeamProjectExecutionIndexPage{},
		&TeamProjectExecutionIndexFailure{},
		&TeamProjectExecutionArchivePage{},
		&TeamProjectExecutionArchiveFailure{},
		&TeamProjectExecutionGit{},
		&TeamProjectExecutionGitStep{},
		&TeamProjectExecutionGitFailure{},
		&TeamProjectRecordGit{},
		&TeamProjectRecordGitStep{},
		&TeamProjectRecordGitFailure{},
		&TeamProjectRecordLookup{},
		&TeamProjectRecordObject{},
		&TeamProjectRecordLookupFailure{},
		&TeamTaskResultReviewEpisode{},
		&TeamLoopWorkflow{},
		&TeamLoopEventCursor{},
		&TeamLoopObservationRecord{},
		&TeamLoopCheckReceipt{},
		&TeamLoopPersistentFinding{},
		&TeamPatrolActivity{},
		&TeamProjectDocumentVersion{},
		&TeamProjectBlobObject{},
		&TeamProjectBlobChunk{},
		&TeamProjectGitInventory{},
		&TeamProjectGitInventoryPage{},
		&TeamProjectGitTreeSpool{},
		&TeamWorkspaceBinding{},
		&TeamCommandRuntimeRegistration{},
		&TeamWaitRecord{},
		&TeamTaskBudgetDecision{},
		&TeamWaitScanCursor{},
		&TeamTaskReadyFact{},
		&TeamContextReceipt{},
		&ContextSummarySession{},
		&SessionCreationIdentity{},
		&SessionCreationQuota{},
		&ContextSummaryCompactionLock{},
		&ClientHistoryMetadata{},
		&ClientHistoryInvocation{},
		&ContextCompressionEvaluation{},
		&ContextSummarySnapshot{},
		&ContextSummaryJob{},
		&ContextSummaryInvocation{},
		&ContextSummarySourceEvent{},
		&ContextSummaryNativeCheckpoint{},
		&ContextSummaryBlock{},
		&ContextSummaryBlockMember{},
		&ContextSummaryProjection{},
		&ContextSummaryCheckpointImport{},
		&TeamVisualDesignCandidate{},
		&TeamVisualGatewayNonce{},
		&TeamVisualDecisionScope{},
		&TeamVisualDisplayChallenge{},
		&TeamVisualDecisionRecord{},
		&TeamVisualStateAuthorization{},
		&TeamVisualProtectionRevision{},
		&TeamVisualProtectionPath{},
		&TeamVisualGrantBinding{},
		&TeamToolOperationStart{},
		&TeamSessionBridgeIntent{},
		&TeamSessionBridgeHistory{},
		&TeamRun{},
		&TeamRunTurn{},
		&TeamTask{},
		&TeamTaskDependency{},
		&TeamRunEvent{},
		&TeamDispatchRecord{},
		&TeamDispatchEvent{},
		&TeamGoalPatrolReport{},
		&TeamGoalPatrolCheck{},
		&TeamGoalPatrolAttempt{},
		&TeamGrant{},
		&TeamModelStep{},
		&TeamEvaluationPlan{},
		&TeamEvaluationResult{},
		&TeamEvaluationQualityReview{},
		&TeamToolOperation{},
		&TeamHandoffCandidate{},
		&TeamContextContinuation{},
		&TeamRoleBundleRecord{},
		&TeamReportCorrection{},
		&TeamRoleTransportRecovery{},
		&TeamRoleTransportRecoveryLease{},
		&TeamReportCorrectionRenewal{},
		&TeamReportCorrectionConsumption{},
		&TeamReportCorrectionSuccessor{},
		&TeamRoleSubmission{},
		&TeamGap{},
		&TeamCoordinatorTransition{},
		&TeamSemanticAcceptance{},
		&TeamPlannerAttempt{},
		&TeamRoleRelayAttempt{},
		&TeamRoleQuote{},
		&TeamImageArtifact{},
		&TeamIssue{},
		&TeamIssueAttempt{},
		&TeamExpertEscalation{},
		&RewardGrant{},
		&RewardNonce{},
		&RewardIPGrantSlot{},
		&DeviceRewardAttempt{},
		&DeviceBinding{},
		&GiftCredit{},
		&WalletMembership{},
		&WalletMembershipSlot{},
		&WalletMembershipGrant{},
		&WalletMembershipModelPermission{},
		&WalletMembershipFreeWindow{},
		&WalletVoucherLotState{},
		&WalletDoubleCard{},
		&GameVoucherHold{},
		&GameVoucherRound{},
		&FishingPond{}, &FishingPool{}, &FishingStats{}, &FishingDraw{}, &FishingAudit{}, &FishingBaitLot{}, &FishingInventory{}, &FishingSale{}, &FishingJackpot{}, &FishingJackpotEntry{}, &FishingProfit{},
		&FishingPurchase{},
		&WalletPointsCredit{},
		&WalletPointsCarry{},
		&WalletPointsMigration{},
		&QuotaTransaction{},
		&QuotaDebit{},
		&QuotaUsageAllocation{},
		&QuotaUsageOperation{},
		&EnterpriseWallet{},
		&EnterprisePointsWallet{},
		&EnterprisePointsTransaction{},
		&EnterpriseWalletTransaction{},
		&EnterpriseCreditLot{},
		&EnterpriseCreditLotConversionOverlay{},
		&EnterpriseCapacityReservation{},
		&EnterpriseRechargeOrder{},
		&EnterpriseRechargeQuote{},
		&EnterpriseQuotaTransfer{},
		&EnterpriseWalletAdjustment{},
		&EnterpriseWalletAdjustmentHTTPClaim{},
		&EnterpriseWalletAdjustmentLotAllocation{},
		&EnterpriseWalletAdjustmentAudit{},
		&EnterpriseLotAllocation{},
		&EnterpriseFXCorrection{},
		&EnterpriseEventSequence{},
		&EnterpriseEventOutbox{},
		&EnterpriseInternalNonce{},
		&EnterpriseMemberProjection{},
		&EnterpriseMemberProjectionInbox{},
		&EnterpriseMemberProjectionState{},
		&EnterpriseMemberProjectionSnapshot{},
		&EnterpriseMemberProjectionSnapshotItem{},
		&EnterpriseMemberProjectionSnapshotChunk{},
		&RequestContextAudit{},
		&CyberRiskKeyword{},
		&CyberRiskEvent{},
		&CyberRiskUserState{},
		&CyberRiskCardState{},
		&QuotaData{},
		&Task{},
		&Model{},
		&Vendor{},
		&PrefillGroup{},
		&Setup{},
		&TwoFA{},
		&TwoFABackupCode{},
		&Checkin{},
		&SubscriptionOrder{},
		&UserSubscription{},
		&SubscriptionPreConsumeRecord{},
		&PoolStageRequest{},
		&PoolBillingStage{},
		&PoolStageAmountOperation{},
		&PoolManagedModel{},
		&CustomOAuthProvider{},
		&UserOAuthBinding{},
		&PerfMetric{},
		&SystemInstance{},
		&SystemTask{},
		&SystemTaskLock{},
		&Pro20QuotaSnapshot{},
		&TimedPoolConfig{}, &TimedPoolDay{}, &TimedPoolPass{}, &TimedPoolOrder{},
		&ReferralGiftEligibility{},
		&UserLevelBatch{},
		&UserLevelFrozenInput{},
		&UserLevelSnapshot{},
		&RetentionUserProfile{},
		&NewcomerRechargeEligibility{},
		&RetentionRiskAssessment{},
		&RetentionUserActivityDaily{},
		&RetentionUsageEvent{},
		&RetentionUsageDaily{},
		&RetentionCohortDailySnapshot{},
		&RetentionPaymentCohortDailySnapshot{},
		&CasbinRule{},
		&AuthzRole{},
	)
	if err != nil {
		return err
	}
	if err := MigrateTeamReportCorrectionKinds(DB); err != nil {
		return err
	}
	if err := EnsureBuiltInTeamTemplates(); err != nil {
		return err
	}
	if err := DB.AutoMigrate(TeamProjectFactStagingModels()...); err != nil {
		return err
	}
	if err := EnsureCyberRiskKeywords(); err != nil {
		return err
	}
	if err := ensureTopUpMemberDaySchemaDefaults(); err != nil {
		return err
	}
	if err := migrateEnterpriseAccountingTraceability(); err != nil {
		return err
	}
	if err := migrateEnterpriseWalletAdjustmentReceipts(); err != nil {
		return err
	}
	// Enterprise CNY v3 reconciliation is intentionally not run during
	// startup. Schema creation above is non-destructive; historical quota
	// corrections require an explicit privileged dry-run followed by apply.
	// Existing installations historically stored one undifferentiated balance.
	// Preserve it as permanent paid quota exactly once; all new promotional
	// grants are recorded in GiftCredit and expire after 30 days.
	if err := DB.Model(&User{}).
		Where("quota > 0 AND paid_quota = 0 AND gift_quota = 0").
		Update("paid_quota", gorm.Expr("quota")).Error; err != nil {
		return err
	}
	if err := migrateAgentPaymentEvidenceClaims(); err != nil {
		return err
	}
	if err := migrateAgentPaymentPeriodStateInvariants(); err != nil {
		return err
	}
	if err := migrateAgentPaymentAccountingSnapshots(); err != nil {
		return err
	}
	if err := migratePro20QuotaSnapshots(); err != nil {
		return err
	}
	if err := ensureRewardTicketUniqueIndex(); err != nil {
		return err
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if err := ensureSubscriptionPlanTableSQLite(); err != nil {
			return err
		}
	} else {
		if err := DB.AutoMigrate(&SubscriptionPlan{}); err != nil {
			return err
		}
	}
	return nil
}

// ensureTopUpMemberDaySchemaDefaults makes the member-day schema compatible
// with the previous application release. A rollback binary does not include
// member_day_bonus_granted in its INSERT statements, so the column must keep a
// database-level false default. GORM's AutoMigrate adds a newly introduced
// column, but it does not reliably repair a default on an already-created
// MySQL/PostgreSQL column.
func ensureTopUpMemberDaySchemaDefaults() error {
	if DB == nil || !DB.Migrator().HasTable(&TopUp{}) {
		return nil
	}
	if !DB.Migrator().HasColumn(&TopUp{}, "MemberDayBonusGranted") {
		return errors.New("top_ups.member_day_bonus_granted is missing after migration")
	}

	columnTypes, err := DB.Migrator().ColumnTypes(&TopUp{})
	if err != nil {
		return fmt.Errorf("inspect top-up member-day schema: %w", err)
	}
	for _, columnType := range columnTypes {
		if !strings.EqualFold(columnType.Name(), "member_day_bonus_granted") {
			continue
		}
		if value, ok := columnType.DefaultValue(); ok {
			normalized := strings.Trim(strings.ToLower(value), "'() ")
			if normalized == "0" || normalized == "false" {
				return nil
			}
		}
		break
	}

	switch {
	case common.UsingMainDatabase(common.DatabaseTypeMySQL):
		if err := DB.Exec("ALTER TABLE `top_ups` ALTER COLUMN `member_day_bonus_granted` SET DEFAULT 0").Error; err != nil {
			return fmt.Errorf("set MySQL top-up member-day rollback default: %w", err)
		}
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		if err := DB.Exec(`ALTER TABLE "top_ups" ALTER COLUMN "member_day_bonus_granted" SET DEFAULT FALSE`).Error; err != nil {
			return fmt.Errorf("set PostgreSQL top-up member-day rollback default: %w", err)
		}
	case common.UsingMainDatabase(common.DatabaseTypeSQLite):
		// New SQLite tables are created from the model tag above. SQLite cannot
		// add a column default in place without rebuilding the table, so avoid a
		// startup-wide table copy for a development-only compatibility case.
		return nil
	default:
		return errors.New("unsupported database type for top-up member-day default migration")
	}
	return nil
}

// migrateEnterpriseAccountingTraceability leaves ordinary legacy identifiers
// NULL, avoiding duplicate empty strings under unique indexes. A historical
// successful enterprise transfer is different: its already-published receipt
// contains authoritative transaction IDs, so an unambiguous source row is
// backfilled to those exact values and an absent/ambiguous mapping fails closed.
func migrateEnterpriseAccountingTraceability() error {
	if DB == nil || !DB.Migrator().HasTable(&QuotaTransaction{}) ||
		!DB.Migrator().HasTable(&EnterpriseLotAllocation{}) {
		return nil
	}
	for _, column := range []struct {
		model any
		name  string
	}{
		{&QuotaTransaction{}, "TransactionID"},
		{&QuotaTransaction{}, "EnterpriseTransferID"},
		{&EnterpriseWalletTransaction{}, "EnterpriseTransferID"},
		{&EnterpriseQuotaTransfer{}, "ConversionReceiptKey"},
		{&EnterpriseLotAllocation{}, "QuotaConversionPolicyVersion"},
	} {
		if !DB.Migrator().HasColumn(column.model, column.name) {
			return fmt.Errorf("enterprise accounting migration is missing column %s", column.name)
		}
	}
	for _, index := range []struct {
		model any
		name  string
	}{
		{&QuotaTransaction{}, "ux_quota_transactions_transaction_id"},
		{&QuotaTransaction{}, "ux_quota_transactions_enterprise_transfer_id"},
		{&EnterpriseWalletTransaction{}, "ux_enterprise_wallet_transfer"},
		{&EnterpriseWalletTransaction{}, "ux_enterprise_wallet_source"},
		{&EnterpriseQuotaTransfer{}, "ux_enterprise_conversion_receipt"},
		{&EnterpriseQuotaTransfer{}, "ux_enterprise_transfer_source"},
		{&EnterpriseLotAllocation{}, "ux_enterprise_transfer_sequence"},
	} {
		if !DB.Migrator().HasIndex(index.model, index.name) {
			return fmt.Errorf("enterprise accounting migration is missing unique index %s", index.name)
		}
	}
	if !DB.Migrator().HasTable(&EnterpriseCreditLot{}) {
		return fmt.Errorf("enterprise accounting migration is missing credit lots")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		lotVersion := gorm.Expr("(SELECT quota_conversion_policy_version FROM enterprise_credit_lots WHERE enterprise_credit_lots.id = enterprise_lot_allocations.credit_lot_id)")
		if err := tx.Model(&EnterpriseLotAllocation{}).
			Where("(quota_conversion_policy_version IS NULL OR quota_conversion_policy_version <= 0) AND EXISTS (SELECT 1 FROM enterprise_credit_lots WHERE enterprise_credit_lots.id = enterprise_lot_allocations.credit_lot_id)").
			UpdateColumn("quota_conversion_policy_version", lotVersion).Error; err != nil {
			return fmt.Errorf("backfill enterprise allocation conversion version: %w", err)
		}
		var invalid int64
		if err := tx.Model(&EnterpriseLotAllocation{}).
			Where("quota_conversion_policy_version IS NULL OR quota_conversion_policy_version <= 0").Count(&invalid).Error; err != nil {
			return err
		}
		if invalid != 0 {
			return fmt.Errorf("enterprise accounting migration left %d allocation rows without a conversion version", invalid)
		}

		var transfers []EnterpriseQuotaTransfer
		if err := tx.Where("status = ?", "SUCCEEDED").Find(&transfers).Error; err != nil {
			return err
		}
		for _, transfer := range transfers {
			if transfer.EmployeeQuotaTransactionID == "" || transfer.EnterpriseTransactionID == "" ||
				transfer.ConversionReceiptID == "" {
				return fmt.Errorf("successful enterprise transfer %s has an incomplete receipt", transfer.ID)
			}
			var quotaRows []QuotaTransaction
			if err := tx.Where("source_type = ? AND source_key = ?", "enterprise_transfer", transfer.ID).
				Limit(2).Find(&quotaRows).Error; err != nil {
				return err
			}
			if len(quotaRows) != 1 {
				return fmt.Errorf("successful enterprise transfer %s has %d employee quota source rows", transfer.ID, len(quotaRows))
			}
			quotaRow := quotaRows[0]
			if quotaRow.TransactionID != nil && *quotaRow.TransactionID != transfer.EmployeeQuotaTransactionID {
				return fmt.Errorf("successful enterprise transfer %s has a conflicting employee transaction ID", transfer.ID)
			}
			if quotaRow.EnterpriseTransferID != nil && *quotaRow.EnterpriseTransferID != transfer.ID {
				return fmt.Errorf("successful enterprise transfer %s has a conflicting employee source mapping", transfer.ID)
			}
			if err := tx.Model(&QuotaTransaction{}).Where("id = ?", quotaRow.Id).Updates(map[string]any{
				"transaction_id": transfer.EmployeeQuotaTransactionID, "enterprise_transfer_id": transfer.ID,
			}).Error; err != nil {
				return fmt.Errorf("backfill employee transaction for enterprise transfer %s: %w", transfer.ID, err)
			}

			var walletRows []EnterpriseWalletTransaction
			if err := tx.Where("source_type = ? AND source_id = ?", "QUOTA_TRANSFER", transfer.ID).
				Limit(2).Find(&walletRows).Error; err != nil {
				return err
			}
			if len(walletRows) != 1 || walletRows[0].ID != transfer.EnterpriseTransactionID {
				return fmt.Errorf("successful enterprise transfer %s has an absent or conflicting wallet source row", transfer.ID)
			}
			if walletRows[0].EnterpriseTransferID != nil && *walletRows[0].EnterpriseTransferID != transfer.ID {
				return fmt.Errorf("successful enterprise transfer %s has a conflicting wallet source mapping", transfer.ID)
			}
			if err := tx.Model(&EnterpriseWalletTransaction{}).Where("id = ?", walletRows[0].ID).
				Update("enterprise_transfer_id", transfer.ID).Error; err != nil {
				return fmt.Errorf("backfill wallet transaction for enterprise transfer %s: %w", transfer.ID, err)
			}
			if transfer.ConversionReceiptKey != nil && *transfer.ConversionReceiptKey != transfer.ConversionReceiptID {
				return fmt.Errorf("successful enterprise transfer %s has a conflicting conversion receipt", transfer.ID)
			}
			if err := tx.Model(&EnterpriseQuotaTransfer{}).Where("id = ?", transfer.ID).
				Update("conversion_receipt_key", transfer.ConversionReceiptID).Error; err != nil {
				return fmt.Errorf("backfill conversion receipt for enterprise transfer %s: %w", transfer.ID, err)
			}
		}
		return nil
	})
}

func ensureRewardTicketUniqueIndex() error {
	if DB.Migrator().HasIndex(&RewardGrant{}, "idx_reward_ticket") {
		return nil
	}
	statement := "CREATE UNIQUE INDEX idx_reward_ticket ON reward_grants(ticket_id)"
	if DB.Dialector.Name() == "postgres" {
		statement = "CREATE UNIQUE INDEX IF NOT EXISTS idx_reward_ticket ON reward_grants(ticket_id)"
	}
	return DB.Exec(statement).Error
}

// migrateAgentPaymentAccountingSnapshots initializes transactional counters
// from already explicit mappings. It deliberately never rewrites a delivered
// or attempted outbox payload. Enabling manifests over legacy unsequenced
// rows therefore fails closed in ValidateAgentPaymentManifestSequenceReadiness
// until an explicit bilateral cutover baseline is performed.
func migrateAgentPaymentAccountingSnapshots() error {
	if DB == nil || !DB.Migrator().HasTable(&AgentAccountingSequence{}) {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		for _, item := range []struct {
			name  string
			model any
		}{
			{agentPaymentOrderSequenceName, &AgentPaymentOrderSequence{}},
			{agentEventSourceSequenceName, &AgentPaymentSourceSequence{}},
		} {
			var maximum int64
			if err := tx.Model(item.model).Select("COALESCE(MAX(id), 0)").Scan(&maximum).Error; err != nil {
				return err
			}
			if item.name == agentEventSourceSequenceName && tx.Migrator().HasTable(&AgentPaymentPeriodCloseReservation{}) {
				var reservedMaximum int64
				if err := tx.Model(&AgentPaymentPeriodCloseReservation{}).
					Select("COALESCE(MAX(source_sequence), 0)").Scan(&reservedMaximum).Error; err != nil {
					return err
				}
				if reservedMaximum > maximum {
					maximum = reservedMaximum
				}
			}
			seed := &AgentAccountingSequence{Name: item.name, Value: maximum, UpdatedAt: common.GetTimestamp()}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(seed).Error; err != nil {
				return err
			}
			var counter AgentAccountingSequence
			if err := tx.Where("name = ?", item.name).First(&counter).Error; err != nil {
				return err
			}
			if counter.Value < maximum {
				if err := tx.Model(&AgentAccountingSequence{}).Where("name = ? AND value = ?", item.name, counter.Value).
					Updates(map[string]any{"value": maximum, "updated_at": common.GetTimestamp()}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func migratePro20QuotaSnapshots() error {
	if DB == nil || !DB.Migrator().HasTable(&Pro20QuotaSnapshot{}) {
		return nil
	}
	updates := map[string]any{
		"card_id":   gorm.Expr("?", "channel:"),
		"card_name": gorm.Expr("channel_name"),
	}
	if DB.Dialector.Name() == "postgres" {
		updates["card_id"] = gorm.Expr("? || channel_id", "channel:")
	} else {
		updates["card_id"] = gorm.Expr("CONCAT(?, channel_id)", "channel:")
		if DB.Dialector.Name() == "sqlite" {
			updates["card_id"] = gorm.Expr("? || channel_id", "channel:")
		}
	}
	return DB.Model(&Pro20QuotaSnapshot{}).
		Where("card_id = ? AND channel_id > 0", "").
		Updates(updates).Error
}

func migrateDBFast() error {
	if err := migratePaymentOrderMoneyColumns(); err != nil {
		return err
	}

	var wg sync.WaitGroup

	migrations := []struct {
		model interface{}
		name  string
	}{
		{&Channel{}, "Channel"},
		{&TeamProject{}, "TeamProject"},
		{&TeamTask{}, "TeamTask"},
		{&TeamProjectRepositoryBinding{}, "TeamProjectRepositoryBinding"},
		{&TeamProjectProgressSnapshot{}, "TeamProjectProgressSnapshot"},
		{&TeamProjectArchivePreparationItem{}, "TeamProjectArchivePreparationItem"},
		{&TeamProjectFactCapture{}, "TeamProjectFactCapture"},
		{&TeamProjectFactCaptureHead{}, "TeamProjectFactCaptureHead"},
		{&TeamProjectFactCaptureSource{}, "TeamProjectFactCaptureSource"},
		{&TeamProjectFactPage{}, "TeamProjectFactPage"},
		{&TeamProjectExecutionIndex{}, "TeamProjectExecutionIndex"},
		{&TeamProjectExecutionIndexPage{}, "TeamProjectExecutionIndexPage"},
		{&TeamProjectExecutionIndexFailure{}, "TeamProjectExecutionIndexFailure"},
		{&TeamProjectExecutionArchivePage{}, "TeamProjectExecutionArchivePage"},
		{&TeamProjectExecutionArchiveFailure{}, "TeamProjectExecutionArchiveFailure"},
		{&TeamProjectExecutionGit{}, "TeamProjectExecutionGit"},
		{&TeamProjectExecutionGitStep{}, "TeamProjectExecutionGitStep"},
		{&TeamProjectExecutionGitFailure{}, "TeamProjectExecutionGitFailure"},
		{&TeamProjectRecordGit{}, "TeamProjectRecordGit"},
		{&TeamProjectRecordGitStep{}, "TeamProjectRecordGitStep"},
		{&TeamProjectRecordGitFailure{}, "TeamProjectRecordGitFailure"},
		{&TeamProjectRecordLookup{}, "TeamProjectRecordLookup"},
		{&TeamProjectRecordObject{}, "TeamProjectRecordObject"},
		{&TeamProjectRecordLookupFailure{}, "TeamProjectRecordLookupFailure"},
		{&TeamTaskResultReviewEpisode{}, "TeamTaskResultReviewEpisode"},
		{&TeamLoopWorkflow{}, "TeamLoopWorkflow"},
		{&TeamLoopEventCursor{}, "TeamLoopEventCursor"},
		{&TeamLoopObservationRecord{}, "TeamLoopObservationRecord"},
		{&TeamLoopCheckReceipt{}, "TeamLoopCheckReceipt"},
		{&TeamLoopPersistentFinding{}, "TeamLoopPersistentFinding"},
		{&TeamPatrolActivity{}, "TeamPatrolActivity"},
		{&TeamProjectDocumentVersion{}, "TeamProjectDocumentVersion"},
		{&TeamProjectBlobObject{}, "TeamProjectBlobObject"},
		{&TeamProjectBlobChunk{}, "TeamProjectBlobChunk"},
		{&TeamProjectGitInventory{}, "TeamProjectGitInventory"},
		{&TeamProjectGitInventoryPage{}, "TeamProjectGitInventoryPage"},
		{&TeamProjectGitTreeSpool{}, "TeamProjectGitTreeSpool"},
		{&Token{}, "Token"},
		{&User{}, "User"},
		{&PasskeyCredential{}, "PasskeyCredential"},
		{&Option{}, "Option"},
		{&Redemption{}, "Redemption"},
		{&AgentRedemptionBindingOutbox{}, "AgentRedemptionBindingOutbox"},
		{&AgentRedemptionCodeBatch{}, "AgentRedemptionCodeBatch"},
		{&Ability{}, "Ability"},
		{&Log{}, "Log"},
		{&Midjourney{}, "Midjourney"},
		{&TopUp{}, "TopUp"},
		{&TopUpRefund{}, "TopUpRefund"},
		{&EpayOrderReconciliation{}, "EpayOrderReconciliation"},
		{&AgentAccountingSequence{}, "AgentAccountingSequence"},
		{&AgentPaymentOrderSequence{}, "AgentPaymentOrderSequence"},
		{&AgentPaymentSourceSequence{}, "AgentPaymentSourceSequence"},
		{&AgentPaymentPeriodCloseReservation{}, "AgentPaymentPeriodCloseReservation"},
		{&AgentPaymentReconciliation{}, "AgentPaymentReconciliation"},
		{&AgentPaymentAdjustment{}, "AgentPaymentAdjustment"},
		{&AgentPaymentAdjustmentReportBinding{}, "AgentPaymentAdjustmentReportBinding"},
		{&AgentPaymentAdjustmentImportReport{}, "AgentPaymentAdjustmentImportReport"},
		{&AgentPaymentAdjustmentImportTotal{}, "AgentPaymentAdjustmentImportTotal"},
		{&AgentPaymentAdjustmentImportLine{}, "AgentPaymentAdjustmentImportLine"},
		{&AgentPaymentSignedAdjustment{}, "AgentPaymentSignedAdjustment"},
		{&AgentPaymentCorrectionRequest{}, "AgentPaymentCorrectionRequest"},
		{&AgentPaymentEvidenceClaim{}, "AgentPaymentEvidenceClaim"},
		{&AgentPaymentReportArtifact{}, "AgentPaymentReportArtifact"},
		{&AgentFinancialAuditEvent{}, "AgentFinancialAuditEvent"},
		{&AgentStripeAdjustmentNotice{}, "AgentStripeAdjustmentNotice"},
		{&AgentStripeAdjustmentEvidenceSet{}, "AgentStripeAdjustmentEvidenceSet"},
		{&AgentStripeAdjustmentArtifact{}, "AgentStripeAdjustmentArtifact"},
		{&AgentStripeAdjustmentEvidenceMember{}, "AgentStripeAdjustmentEvidenceMember"},
		{&AgentEventOutbox{}, "AgentEventOutbox"},
		{&AgentPaymentExclusion{}, "AgentPaymentExclusion"},
		{&AgentPaymentPeriodCloseState{}, "AgentPaymentPeriodCloseState"},
		{&AgentPaymentPeriodManifest{}, "AgentPaymentPeriodManifest"},
		{&AgentPaymentPeriodManifestRow{}, "AgentPaymentPeriodManifestRow"},
		{&AgentPaymentProviderStatement{}, "AgentPaymentProviderStatement"},
		{&AgentPaymentSettlementReportBinding{}, "AgentPaymentSettlementReportBinding"},
		{&AgentPaymentSettlementImportBatch{}, "AgentPaymentSettlementImportBatch"},
		{&AgentPaymentSettlementImportLine{}, "AgentPaymentSettlementImportLine"},
		{&AgentManifestNonce{}, "AgentManifestNonce"},
		{&AgentQuotaCreditReceipt{}, "AgentQuotaCreditReceipt"},
		{&AgentQuotaCreditNonce{}, "AgentQuotaCreditNonce"},
		{&QuotaData{}, "QuotaData"},
		{&CyberRiskKeyword{}, "CyberRiskKeyword"},
		{&CyberRiskEvent{}, "CyberRiskEvent"},
		{&CyberRiskUserState{}, "CyberRiskUserState"},
		{&CyberRiskCardState{}, "CyberRiskCardState"},
		{&GiftCredit{}, "GiftCredit"},
		{&WalletMembership{}, "WalletMembership"},
		{&WalletMembershipSlot{}, "WalletMembershipSlot"},
		{&WalletMembershipGrant{}, "WalletMembershipGrant"},
		{&WalletMembershipModelPermission{}, "WalletMembershipModelPermission"},
		{&WalletMembershipFreeWindow{}, "WalletMembershipFreeWindow"},
		{&WalletVoucherLotState{}, "WalletVoucherLotState"},
		{&WalletDoubleCard{}, "WalletDoubleCard"},
		{&GameVoucherHold{}, "GameVoucherHold"},
		{&GameVoucherRound{}, "GameVoucherRound"},
		{&FishingPond{}, "FishingPond"},
		{&FishingPool{}, "FishingPool"},
		{&FishingStats{}, "FishingStats"},
		{&FishingDraw{}, "FishingDraw"},
		{&FishingAudit{}, "FishingAudit"},
		{&FishingBaitLot{}, "FishingBaitLot"},
		{&FishingInventory{}, "FishingInventory"},
		{&FishingSale{}, "FishingSale"},
		{&FishingJackpot{}, "FishingJackpot"},
		{&FishingJackpotEntry{}, "FishingJackpotEntry"},
		{&FishingProfit{}, "FishingProfit"},
		{&FishingPurchase{}, "FishingPurchase"},
		{&WalletPointsCredit{}, "WalletPointsCredit"},
		{&WalletPointsCarry{}, "WalletPointsCarry"},
		{&WalletPointsMigration{}, "WalletPointsMigration"},
		{&QuotaTransaction{}, "QuotaTransaction"},
		{&QuotaDebit{}, "QuotaDebit"},
		{&QuotaUsageAllocation{}, "QuotaUsageAllocation"},
		{&QuotaUsageOperation{}, "QuotaUsageOperation"},
		{&Task{}, "Task"},
		{&Model{}, "Model"},
		{&Vendor{}, "Vendor"},
		{&PrefillGroup{}, "PrefillGroup"},
		{&Setup{}, "Setup"},
		{&TwoFA{}, "TwoFA"},
		{&TwoFABackupCode{}, "TwoFABackupCode"},
		{&Checkin{}, "Checkin"},
		{&SubscriptionOrder{}, "SubscriptionOrder"},
		{&UserSubscription{}, "UserSubscription"},
		{&SubscriptionPreConsumeRecord{}, "SubscriptionPreConsumeRecord"},
		{&CustomOAuthProvider{}, "CustomOAuthProvider"},
		{&UserOAuthBinding{}, "UserOAuthBinding"},
		{&PerfMetric{}, "PerfMetric"},
		{&ContextCompressionEvaluation{}, "ContextCompressionEvaluation"},
		{&SystemInstance{}, "SystemInstance"},
		{&SystemTask{}, "SystemTask"},
		{&SystemTaskLock{}, "SystemTaskLock"},
		{&Pro20QuotaSnapshot{}, "Pro20QuotaSnapshot"},
		{&TimedPoolConfig{}, "TimedPoolConfig"}, {&TimedPoolDay{}, "TimedPoolDay"}, {&TimedPoolPass{}, "TimedPoolPass"}, {&TimedPoolOrder{}, "TimedPoolOrder"},
		{&ReferralGiftEligibility{}, "ReferralGiftEligibility"},
		{&UserLevelBatch{}, "UserLevelBatch"},
		{&UserLevelSnapshot{}, "UserLevelSnapshot"},
		{&SessionCreationIdentity{}, "SessionCreationIdentity"},
		{&SessionCreationQuota{}, "SessionCreationQuota"},
	}
	// 动态计算migration数量，确保errChan缓冲区足够大
	errChan := make(chan error, len(migrations))

	for _, m := range migrations {
		wg.Add(1)
		go func(model interface{}, name string) {
			defer wg.Done()
			if err := DB.AutoMigrate(model); err != nil {
				errChan <- fmt.Errorf("failed to migrate %s: %v", name, err)
			}
		}(m.model, m.name)
	}

	// Wait for all migrations to complete
	wg.Wait()
	close(errChan)

	// Check for any errors
	for err := range errChan {
		if err != nil {
			return err
		}
	}
	if err := DB.AutoMigrate(TeamProjectFactStagingModels()...); err != nil {
		return err
	}
	if err := EnsureCyberRiskKeywords(); err != nil {
		return err
	}
	if err := migrateAgentPaymentEvidenceClaims(); err != nil {
		return err
	}
	if err := migrateAgentPaymentPeriodStateInvariants(); err != nil {
		return err
	}
	if err := migrateAgentPaymentAccountingSnapshots(); err != nil {
		return err
	}
	if err := migratePro20QuotaSnapshots(); err != nil {
		return err
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if err := ensureSubscriptionPlanTableSQLite(); err != nil {
			return err
		}
	} else {
		if err := DB.AutoMigrate(&SubscriptionPlan{}); err != nil {
			return err
		}
	}
	common.SysLog("database migrated")
	return nil
}

func migrateLOGDB() error {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return migrateClickHouseLogDB()
	}
	return LOG_DB.AutoMigrate(&Log{})
}

func migrateClickHouseLogDB() error {
	ttlDays := clickHouseLogTTLDays()
	if err := LOG_DB.Exec(clickHouseLogCreateTableSQL(ttlDays)).Error; err != nil {
		return err
	}
	return syncClickHouseLogTTL(ttlDays)
}

func clickHouseLogTTLDays() int {
	ttlDays := common.GetEnvOrDefault("LOG_SQL_CLICKHOUSE_TTL_DAYS", 0)
	if ttlDays < 0 {
		return 0
	}
	return ttlDays
}

func clickHouseLogTTLExpression(ttlDays int) string {
	if ttlDays <= 0 {
		return ""
	}
	return fmt.Sprintf("toDateTime(created_at) + INTERVAL %d DAY DELETE", ttlDays)
}

func clickHouseLogTTLClause(ttlDays int) string {
	expression := clickHouseLogTTLExpression(ttlDays)
	if expression == "" {
		return ""
	}
	return "\nTTL " + expression
}

func clickHouseLogCreateTableSQL(ttlDays int) string {
	return fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS logs (
	id Int64 DEFAULT 0,
	user_id Int32 DEFAULT 0,
	created_at Int64 DEFAULT 0,
	type Int32 DEFAULT 0,
	content String DEFAULT '',
	username String DEFAULT '',
	token_name String DEFAULT '',
	model_name String DEFAULT '',
	quota Int32 DEFAULT 0,
	prompt_tokens Int32 DEFAULT 0,
	completion_tokens Int32 DEFAULT 0,
	use_time Int32 DEFAULT 0,
	is_stream UInt8 DEFAULT 0,
	channel_id Int32 DEFAULT 0,
	token_id Int32 DEFAULT 0,
	`+"`group`"+` String DEFAULT '',
	ip String DEFAULT '',
	request_id String DEFAULT '',
	upstream_request_id String DEFAULT '',
	other String DEFAULT ''
)
ENGINE = MergeTree()
PARTITION BY toYYYYMM(toDateTime(created_at))
ORDER BY (created_at, request_id)%s`, clickHouseLogTTLClause(ttlDays))
}

func syncClickHouseLogTTL(ttlDays int) error {
	expression := clickHouseLogTTLExpression(ttlDays)
	if expression != "" {
		return LOG_DB.Exec("ALTER TABLE logs MODIFY TTL " + expression).Error
	}

	hasTTL, err := clickHouseLogTableHasTTL()
	if err != nil {
		return err
	}
	if !hasTTL {
		return nil
	}
	return LOG_DB.Exec("ALTER TABLE logs REMOVE TTL").Error
}

func clickHouseLogTableHasTTL() (bool, error) {
	var createTableSQL string
	if err := LOG_DB.Raw("SHOW CREATE TABLE logs").Scan(&createTableSQL).Error; err != nil {
		return false, err
	}
	return clickHouseCreateTableHasTTL(createTableSQL), nil
}

func clickHouseCreateTableHasTTL(createTableSQL string) bool {
	upperSQL := strings.ToUpper(createTableSQL)
	return strings.Contains(upperSQL, "\nTTL ") || strings.Contains(upperSQL, " TTL ")
}

type sqliteColumnDef struct {
	Name string
	DDL  string
}

func ensureSubscriptionPlanTableSQLite() error {
	if !common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return nil
	}
	tableName := "subscription_plans"
	if !DB.Migrator().HasTable(tableName) {
		createSQL := `CREATE TABLE ` + "`" + tableName + "`" + ` (
` + "`id`" + ` integer,
` + "`title`" + ` varchar(128) NOT NULL,
` + "`subtitle`" + ` varchar(255) DEFAULT '',
` + "`price_amount`" + ` decimal(10,6) NOT NULL,
` + "`currency`" + ` varchar(8) NOT NULL DEFAULT 'USD',
` + "`duration_unit`" + ` varchar(16) NOT NULL DEFAULT 'month',
` + "`duration_value`" + ` integer NOT NULL DEFAULT 1,
` + "`custom_seconds`" + ` bigint NOT NULL DEFAULT 0,
` + "`enabled`" + ` numeric DEFAULT 1,
` + "`sort_order`" + ` integer DEFAULT 0,
` + "`allow_balance_pay`" + ` numeric DEFAULT 1,
` + "`allow_wallet_overflow`" + ` numeric DEFAULT 1,
` + "`stripe_price_id`" + ` varchar(128) DEFAULT '',
` + "`creem_product_id`" + ` varchar(128) DEFAULT '',
` + "`waffo_pancake_product_id`" + ` varchar(128) DEFAULT '',
` + "`max_purchase_per_user`" + ` integer DEFAULT 0,
` + "`upgrade_group`" + ` varchar(64) DEFAULT '',
` + "`downgrade_group`" + ` varchar(64) DEFAULT '',
` + "`total_amount`" + ` bigint NOT NULL DEFAULT 0,
` + "`quota_reset_period`" + ` varchar(16) DEFAULT 'never',
` + "`quota_reset_custom_seconds`" + ` bigint DEFAULT 0,
` + "`created_at`" + ` bigint,
` + "`updated_at`" + ` bigint,
PRIMARY KEY (` + "`id`" + `)
)`
		return DB.Exec(createSQL).Error
	}
	var cols []struct {
		Name string `gorm:"column:name"`
	}
	if err := DB.Raw("PRAGMA table_info(`" + tableName + "`)").Scan(&cols).Error; err != nil {
		return err
	}
	existing := make(map[string]struct{}, len(cols))
	for _, c := range cols {
		existing[c.Name] = struct{}{}
	}
	required := []sqliteColumnDef{
		{Name: "title", DDL: "`title` varchar(128) NOT NULL"},
		{Name: "subtitle", DDL: "`subtitle` varchar(255) DEFAULT ''"},
		{Name: "price_amount", DDL: "`price_amount` decimal(10,6) NOT NULL"},
		{Name: "currency", DDL: "`currency` varchar(8) NOT NULL DEFAULT 'USD'"},
		{Name: "duration_unit", DDL: "`duration_unit` varchar(16) NOT NULL DEFAULT 'month'"},
		{Name: "duration_value", DDL: "`duration_value` integer NOT NULL DEFAULT 1"},
		{Name: "custom_seconds", DDL: "`custom_seconds` bigint NOT NULL DEFAULT 0"},
		{Name: "enabled", DDL: "`enabled` numeric DEFAULT 1"},
		{Name: "sort_order", DDL: "`sort_order` integer DEFAULT 0"},
		{Name: "allow_balance_pay", DDL: "`allow_balance_pay` numeric DEFAULT 1"},
		{Name: "allow_wallet_overflow", DDL: "`allow_wallet_overflow` numeric DEFAULT 1"},
		{Name: "stripe_price_id", DDL: "`stripe_price_id` varchar(128) DEFAULT ''"},
		{Name: "creem_product_id", DDL: "`creem_product_id` varchar(128) DEFAULT ''"},
		{Name: "waffo_pancake_product_id", DDL: "`waffo_pancake_product_id` varchar(128) DEFAULT ''"},
		{Name: "max_purchase_per_user", DDL: "`max_purchase_per_user` integer DEFAULT 0"},
		{Name: "upgrade_group", DDL: "`upgrade_group` varchar(64) DEFAULT ''"},
		{Name: "downgrade_group", DDL: "`downgrade_group` varchar(64) DEFAULT ''"},
		{Name: "total_amount", DDL: "`total_amount` bigint NOT NULL DEFAULT 0"},
		{Name: "quota_reset_period", DDL: "`quota_reset_period` varchar(16) DEFAULT 'never'"},
		{Name: "quota_reset_custom_seconds", DDL: "`quota_reset_custom_seconds` bigint DEFAULT 0"},
		{Name: "created_at", DDL: "`created_at` bigint"},
		{Name: "updated_at", DDL: "`updated_at` bigint"},
	}
	for _, col := range required {
		if _, ok := existing[col.Name]; ok {
			continue
		}
		if err := DB.Exec("ALTER TABLE `" + tableName + "` ADD COLUMN " + col.DDL).Error; err != nil {
			return err
		}
	}
	return nil
}

// migrateTokenModelLimitsToText migrates model_limits column from varchar(1024) to text
// This is safe to run multiple times - it checks the column type first
func migrateTokenModelLimitsToText() error {
	// SQLite uses type affinity, so TEXT and VARCHAR are effectively the same — no migration needed
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return nil
	}

	tableName := "tokens"
	columnName := "model_limits"

	if !DB.Migrator().HasTable(tableName) {
		return nil
	}

	if !DB.Migrator().HasColumn(&Token{}, columnName) {
		return nil
	}

	var alterSQL string
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		var dataType string
		if err := DB.Raw(`SELECT data_type FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`,
			tableName, columnName).Scan(&dataType).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
		} else if dataType == "text" {
			return nil
		}
		alterSQL = fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN %s TYPE text`, tableName, columnName)
	} else if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		var columnType string
		if err := DB.Raw(`SELECT COLUMN_TYPE FROM information_schema.columns
				WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`,
			tableName, columnName).Scan(&columnType).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
		} else if strings.ToLower(columnType) == "text" {
			return nil
		}
		alterSQL = fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s text", tableName, columnName)
	} else {
		return nil
	}

	if alterSQL != "" {
		if err := DB.Exec(alterSQL).Error; err != nil {
			return fmt.Errorf("failed to migrate %s.%s to text: %w", tableName, columnName, err)
		}
		common.SysLog(fmt.Sprintf("Successfully migrated %s.%s to text", tableName, columnName))
	}
	return nil
}

// migrateSubscriptionPlanPriceAmount migrates price_amount column from float/double to decimal(10,6)
// This is safe to run multiple times - it checks the column type first
func migrateSubscriptionPlanPriceAmount() {
	// SQLite doesn't support ALTER COLUMN, and its type affinity handles this automatically
	// Skip early to avoid GORM parsing the existing table DDL which may cause issues
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return
	}

	tableName := "subscription_plans"
	columnName := "price_amount"

	// Check if table exists first
	if !DB.Migrator().HasTable(tableName) {
		return
	}

	// Check if column exists
	if !DB.Migrator().HasColumn(&SubscriptionPlan{}, columnName) {
		return
	}

	var alterSQL string
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		// PostgreSQL: Check if already decimal/numeric
		var dataType string
		if err := DB.Raw(`SELECT data_type FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`,
			tableName, columnName).Scan(&dataType).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
		} else if dataType == "numeric" {
			return // Already decimal/numeric
		}
		alterSQL = fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN %s TYPE decimal(10,6) USING %s::decimal(10,6)`,
			tableName, columnName, columnName)
	} else if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		// MySQL: Check if already decimal
		var columnType string
		if err := DB.Raw(`SELECT COLUMN_TYPE FROM information_schema.columns
				WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`,
			tableName, columnName).Scan(&columnType).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
		} else if strings.HasPrefix(strings.ToLower(columnType), "decimal") {
			return // Already decimal
		}
		alterSQL = fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s decimal(10,6) NOT NULL DEFAULT 0",
			tableName, columnName)
	} else {
		return
	}

	if alterSQL != "" {
		if err := DB.Exec(alterSQL).Error; err != nil {
			common.SysLog(fmt.Sprintf("Warning: failed to migrate %s.%s to decimal: %v", tableName, columnName, err))
		} else {
			common.SysLog(fmt.Sprintf("Successfully migrated %s.%s to decimal(10,6)", tableName, columnName))
		}
	}
}

// migratePaymentOrderMoneyColumns converts the two legacy float-backed order
// columns to fixed-point storage before AutoMigrate adds the authoritative
// provider snapshots and outbox. Legacy values remain compatibility data only;
// payment events never derive their amount from these converted values.
func migratePaymentOrderMoneyColumns() error {
	if DB == nil || common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return nil
	}

	for _, tableName := range []string{"top_ups", "subscription_orders"} {
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			var metadata struct {
				DataType  string
				Precision int
				Scale     int
			}
			query := DB.Raw(`SELECT data_type, COALESCE(numeric_precision, 0) AS precision, COALESCE(numeric_scale, 0) AS scale
				FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = ? AND column_name = 'money'`, tableName).
				Scan(&metadata)
			if query.Error != nil {
				return fmt.Errorf("inspect %s.money: %w", tableName, query.Error)
			}
			if query.RowsAffected == 0 {
				continue
			}
			if metadata.DataType == "numeric" && metadata.Precision == 24 && metadata.Scale == 6 {
				continue
			}
			statement := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN money TYPE decimal(24,6) USING money::decimal(24,6)", tableName)
			if err := DB.Exec(statement).Error; err != nil {
				return fmt.Errorf("migrate %s.money to decimal(24,6): %w", tableName, err)
			}
			continue
		}

		if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
			var metadata struct {
				ColumnType string
			}
			query := DB.Raw(`SELECT COLUMN_TYPE AS column_type FROM information_schema.columns
				WHERE table_schema = DATABASE() AND table_name = ? AND column_name = 'money'`, tableName).
				Scan(&metadata)
			if query.Error != nil {
				return fmt.Errorf("inspect %s.money: %w", tableName, query.Error)
			}
			if query.RowsAffected == 0 {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(metadata.ColumnType), "decimal(24,6)") {
				continue
			}
			statement := fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN money decimal(24,6) NOT NULL DEFAULT 0", tableName)
			if err := DB.Exec(statement).Error; err != nil {
				return fmt.Errorf("migrate %s.money to decimal(24,6): %w", tableName, err)
			}
		}
	}
	return nil
}

func closeDB(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	err = sqlDB.Close()
	return err
}

func CloseDB() error {
	if LOG_DB != DB {
		err := closeDB(LOG_DB)
		if err != nil {
			return err
		}
	}
	return closeDB(DB)
}

// checkMySQLChineseSupport ensures the MySQL connection and current schema
// default charset/collation can store Chinese characters. It allows common
// Chinese-capable charsets (utf8mb4, utf8, gbk, big5, gb18030) and panics otherwise.
func checkMySQLChineseSupport(db *gorm.DB) error {
	// 仅检测：当前库默认字符集/排序规则 + 各表的排序规则（隐含字符集）

	// Read current schema defaults
	var schemaCharset, schemaCollation string
	err := db.Raw("SELECT DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = DATABASE()").Row().Scan(&schemaCharset, &schemaCollation)
	if err != nil {
		return fmt.Errorf("读取当前库默认字符集/排序规则失败 / Failed to read schema default charset/collation: %v", err)
	}

	toLower := func(s string) string { return strings.ToLower(s) }
	// Allowed charsets that can store Chinese text
	allowedCharsets := map[string]string{
		"utf8mb4": "utf8mb4_",
		"utf8":    "utf8_",
		"gbk":     "gbk_",
		"big5":    "big5_",
		"gb18030": "gb18030_",
	}
	isChineseCapable := func(cs, cl string) bool {
		csLower := toLower(cs)
		clLower := toLower(cl)
		if prefix, ok := allowedCharsets[csLower]; ok {
			if clLower == "" {
				return true
			}
			return strings.HasPrefix(clLower, prefix)
		}
		// 如果仅提供了排序规则，尝试按排序规则前缀判断
		for _, prefix := range allowedCharsets {
			if strings.HasPrefix(clLower, prefix) {
				return true
			}
		}
		return false
	}

	// 1) 当前库默认值必须支持中文
	if !isChineseCapable(schemaCharset, schemaCollation) {
		return fmt.Errorf("当前库默认字符集/排序规则不支持中文：schema(%s/%s)。请将库设置为 utf8mb4/utf8/gbk/big5/gb18030 / Schema default charset/collation is not Chinese-capable: schema(%s/%s). Please set to utf8mb4/utf8/gbk/big5/gb18030",
			schemaCharset, schemaCollation, schemaCharset, schemaCollation)
	}

	// 2) 所有物理表的排序规则（隐含字符集）必须支持中文
	type tableInfo struct {
		Name      string
		Collation *string
	}
	var tables []tableInfo
	if err := db.Raw("SELECT TABLE_NAME, TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE'").Scan(&tables).Error; err != nil {
		return fmt.Errorf("读取表排序规则失败 / Failed to read table collations: %v", err)
	}

	var badTables []string
	for _, t := range tables {
		// NULL 或空表示继承库默认设置，已在上面校验库默认，视为通过
		if t.Collation == nil || *t.Collation == "" {
			continue
		}
		cl := *t.Collation
		// 仅凭排序规则判断是否中文可用
		ok := false
		lower := strings.ToLower(cl)
		for _, prefix := range allowedCharsets {
			if strings.HasPrefix(lower, prefix) {
				ok = true
				break
			}
		}
		if !ok {
			badTables = append(badTables, fmt.Sprintf("%s(%s)", t.Name, cl))
		}
	}

	if len(badTables) > 0 {
		// 限制输出数量以避免日志过长
		maxShow := 20
		shown := badTables
		if len(shown) > maxShow {
			shown = shown[:maxShow]
		}
		return fmt.Errorf(
			"存在不支持中文的表，请修复其排序规则/字符集。示例（最多展示 %d 项）：%v / Found tables not Chinese-capable. Please fix their collation/charset. Examples (showing up to %d): %v",
			maxShow, shown, maxShow, shown,
		)
	}
	return nil
}

var (
	lastPingTime time.Time
	pingMutex    sync.Mutex
)

func PingDB() error {
	pingMutex.Lock()
	defer pingMutex.Unlock()

	if time.Since(lastPingTime) < time.Second*10 {
		return nil
	}

	sqlDB, err := DB.DB()
	if err != nil {
		log.Printf("Error getting sql.DB from GORM: %v", err)
		return err
	}

	err = sqlDB.Ping()
	if err != nil {
		log.Printf("Error pinging DB: %v", err)
		return err
	}

	lastPingTime = time.Now()
	common.SysLog("Database pinged successfully")
	return nil
}
