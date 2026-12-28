package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentFinancialAuditOutcomeSucceeded = "succeeded"
	AgentFinancialAuditOutcomeConflict  = "conflict"

	AgentFinancialAuditActionProviderStatementSubmit  = "agent.provider_statement.submit"
	AgentFinancialAuditActionProviderStatementApprove = "agent.provider_statement.approve"
	AgentFinancialAuditActionSettlementImportSubmit   = "agent.settlement_import.submit"
	AgentFinancialAuditActionSettlementImportApprove  = "agent.settlement_import.approve"
	AgentFinancialAuditActionAdjustmentImportSubmit   = "agent.adjustment_import.submit"
	AgentFinancialAuditActionAdjustmentImportApprove  = "agent.adjustment_import.approve"
	AgentFinancialAuditActionStripeAdjustmentApply    = "agent.stripe_adjustment.apply"
)

// AgentFinancialAuditEvent is the immutable primary-database audit ledger for
// maker/checker finance operations. Successful events are inserted in the same
// transaction as the state transition. Rejected conflicts are durably inserted
// before the model returns the conflict to HTTP.
type AgentFinancialAuditEvent struct {
	ID                   int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	EventKey             string `json:"event_key" gorm:"type:char(64);not null;uniqueIndex"`
	AuditVersion         int    `json:"audit_version" gorm:"not null"`
	Action               string `json:"action" gorm:"type:varchar(64);not null;index:idx_agent_financial_audit,priority:1"`
	Outcome              string `json:"outcome" gorm:"type:varchar(16);not null;index:idx_agent_financial_audit,priority:2"`
	Actor                string `json:"actor" gorm:"type:varchar(128);not null;index"`
	ResourceType         string `json:"resource_type" gorm:"type:varchar(64);not null"`
	ResourceID           int64  `json:"resource_id" gorm:"not null;index"`
	PaymentProvider      string `json:"payment_provider" gorm:"type:varchar(64);not null"`
	ProviderAccountScope string `json:"provider_account_scope" gorm:"type:varchar(128);not null"`
	Period               string `json:"period" gorm:"type:varchar(16);not null"`
	ContentSHA256        string `json:"content_sha256" gorm:"type:char(64);not null"`
	EvidenceSHA256       string `json:"evidence_sha256" gorm:"type:char(64);not null"`
	Maker                string `json:"maker" gorm:"type:varchar(128);not null"`
	Reviewer             string `json:"reviewer" gorm:"type:varchar(128);not null"`
	ConflictCode         string `json:"conflict_code" gorm:"type:varchar(64);not null"`
	RequestID            string `json:"request_id" gorm:"type:varchar(128);not null"`
	ClientIPHash         string `json:"client_ip_sha256" gorm:"column:client_ip_sha256;type:char(64);not null"`
	AuthMethod           string `json:"auth_method" gorm:"type:varchar(32);not null"`
	PayloadSHA256        string `json:"payload_sha256" gorm:"type:char(64);not null"`
	CreatedAt            string `json:"created_at" gorm:"type:varchar(40);not null;index:idx_agent_financial_audit,priority:3"`
}

func (AgentFinancialAuditEvent) TableName() string {
	return "agent_financial_audit_events"
}

type AgentFinancialAuditContext struct {
	RequestID  string
	ClientIP   string
	AuthMethod string
}

type agentFinancialAuditInput struct {
	Action               string
	Outcome              string
	Actor                string
	ResourceType         string
	ResourceID           int64
	PaymentProvider      string
	ProviderAccountScope string
	Period               string
	ContentSHA256        string
	EvidenceSHA256       string
	Maker                string
	Reviewer             string
	ConflictCode         string
	Context              AgentFinancialAuditContext
}

type agentFinancialAuditCanonical struct {
	AuditVersion         int    `json:"audit_version"`
	Action               string `json:"action"`
	Outcome              string `json:"outcome"`
	Actor                string `json:"actor"`
	ResourceType         string `json:"resource_type"`
	ResourceID           int64  `json:"resource_id"`
	PaymentProvider      string `json:"payment_provider"`
	ProviderAccountScope string `json:"provider_account_scope"`
	Period               string `json:"period"`
	ContentSHA256        string `json:"content_sha256"`
	EvidenceSHA256       string `json:"evidence_sha256"`
	Maker                string `json:"maker"`
	Reviewer             string `json:"reviewer"`
	ConflictCode         string `json:"conflict_code"`
	RequestID            string `json:"request_id"`
	ClientIPHash         string `json:"client_ip_sha256"`
	AuthMethod           string `json:"auth_method"`
}

func recordAgentFinancialAuditTx(tx *gorm.DB, input agentFinancialAuditInput) error {
	if tx == nil {
		return errors.New("agent financial audit transaction is missing")
	}
	canonical, err := normalizeAgentFinancialAudit(input)
	if err != nil {
		return err
	}
	semantic := canonical
	semantic.RequestID = ""
	semantic.ClientIPHash = ""
	semantic.AuthMethod = ""
	payload, err := common.Marshal(semantic)
	if err != nil {
		return err
	}
	payloadDigest := sha256.Sum256(payload)
	payloadSHA := hex.EncodeToString(payloadDigest[:])
	eventIdentity := sha256.Sum256([]byte(strings.Join([]string{
		"agent-financial-audit-v1", canonical.Action, canonical.Outcome, canonical.Actor,
		canonical.ResourceType, fmt.Sprintf("%d", canonical.ResourceID), canonical.PaymentProvider,
		canonical.ProviderAccountScope, canonical.Period, canonical.ContentSHA256, canonical.EvidenceSHA256,
		canonical.Maker, canonical.Reviewer, canonical.ConflictCode,
	}, "\x00")))
	event := AgentFinancialAuditEvent{
		EventKey: hex.EncodeToString(eventIdentity[:]), AuditVersion: canonical.AuditVersion,
		Action: canonical.Action, Outcome: canonical.Outcome, Actor: canonical.Actor,
		ResourceType: canonical.ResourceType, ResourceID: canonical.ResourceID,
		PaymentProvider: canonical.PaymentProvider, ProviderAccountScope: canonical.ProviderAccountScope,
		Period: canonical.Period, ContentSHA256: canonical.ContentSHA256, EvidenceSHA256: canonical.EvidenceSHA256,
		Maker: canonical.Maker, Reviewer: canonical.Reviewer, ConflictCode: canonical.ConflictCode,
		RequestID: canonical.RequestID, ClientIPHash: canonical.ClientIPHash, AuthMethod: canonical.AuthMethod,
		PayloadSHA256: payloadSHA, CreatedAt: utcMicrosecondText(time.Now()),
	}
	created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&event)
	if created.Error != nil {
		return created.Error
	}
	var stored AgentFinancialAuditEvent
	if err := tx.Where("event_key = ?", event.EventKey).First(&stored).Error; err != nil {
		return err
	}
	if stored.AuditVersion != event.AuditVersion || stored.Action != event.Action || stored.Outcome != event.Outcome ||
		stored.Actor != event.Actor || stored.ResourceType != event.ResourceType || stored.ResourceID != event.ResourceID ||
		stored.PaymentProvider != event.PaymentProvider || stored.ProviderAccountScope != event.ProviderAccountScope ||
		stored.Period != event.Period || stored.ContentSHA256 != event.ContentSHA256 ||
		stored.EvidenceSHA256 != event.EvidenceSHA256 || stored.Maker != event.Maker || stored.Reviewer != event.Reviewer ||
		stored.ConflictCode != event.ConflictCode {
		return errors.New("agent financial audit immutable event conflicts")
	}
	return nil
}

func persistAgentFinancialConflictAudit(input agentFinancialAuditInput) error {
	input.Outcome = AgentFinancialAuditOutcomeConflict
	return DB.Transaction(func(tx *gorm.DB) error {
		return recordAgentFinancialAuditTx(tx, input)
	})
}

func normalizeAgentFinancialAudit(input agentFinancialAuditInput) (agentFinancialAuditCanonical, error) {
	action := strings.TrimSpace(input.Action)
	outcome := strings.TrimSpace(input.Outcome)
	actor := strings.TrimSpace(input.Actor)
	resourceType := strings.TrimSpace(input.ResourceType)
	provider := strings.ToLower(strings.TrimSpace(input.PaymentProvider))
	scope := strings.TrimSpace(input.ProviderAccountScope)
	period := strings.TrimSpace(input.Period)
	contentSHA := strings.ToLower(strings.TrimSpace(input.ContentSHA256))
	evidenceSHA := strings.ToLower(strings.TrimSpace(input.EvidenceSHA256))
	maker := strings.TrimSpace(input.Maker)
	reviewer := strings.TrimSpace(input.Reviewer)
	conflictCode := strings.TrimSpace(input.ConflictCode)
	context := AgentFinancialAuditContext{
		RequestID:  strings.TrimSpace(input.Context.RequestID),
		ClientIP:   strings.TrimSpace(input.Context.ClientIP),
		AuthMethod: strings.TrimSpace(input.Context.AuthMethod),
	}
	clientIPHash := ""
	if context.ClientIP != "" {
		digest := sha256.Sum256([]byte(context.ClientIP))
		clientIPHash = hex.EncodeToString(digest[:])
	}
	if !validAgentFinancialAuditText(action, 64, false) ||
		(outcome != AgentFinancialAuditOutcomeSucceeded && outcome != AgentFinancialAuditOutcomeConflict) ||
		!validAgentFinancialAuditPrincipal(actor, false) || !validAgentFinancialAuditText(resourceType, 64, false) ||
		input.ResourceID < 0 || !agentCommissionPaymentProvider(provider) ||
		!validAgentFinancialAuditText(scope, 128, false) || !validAgentFinancialAuditText(period, 16, true) ||
		!lowerHexSHA256Pattern.MatchString(contentSHA) || !lowerHexSHA256Pattern.MatchString(evidenceSHA) ||
		!validAgentFinancialAuditPrincipal(maker, false) || !validAgentFinancialAuditPrincipal(reviewer, true) ||
		!validAgentFinancialAuditText(conflictCode, 64, true) ||
		!validAgentFinancialAuditText(context.RequestID, 128, true) ||
		!validAgentFinancialAuditText(context.ClientIP, 64, true) ||
		!validAgentFinancialAuditText(context.AuthMethod, 32, true) {
		return agentFinancialAuditCanonical{}, errors.New("agent financial audit input is invalid")
	}
	if outcome == AgentFinancialAuditOutcomeSucceeded && conflictCode != "" {
		return agentFinancialAuditCanonical{}, errors.New("successful agent financial audit cannot contain a conflict code")
	}
	if outcome == AgentFinancialAuditOutcomeConflict && conflictCode == "" {
		return agentFinancialAuditCanonical{}, errors.New("conflict agent financial audit requires a conflict code")
	}
	return agentFinancialAuditCanonical{
		AuditVersion: 1, Action: action, Outcome: outcome, Actor: actor,
		ResourceType: resourceType, ResourceID: input.ResourceID, PaymentProvider: provider,
		ProviderAccountScope: scope, Period: period, ContentSHA256: contentSHA,
		EvidenceSHA256: evidenceSHA, Maker: maker, Reviewer: reviewer,
		ConflictCode: conflictCode, RequestID: context.RequestID, ClientIPHash: clientIPHash,
		AuthMethod: context.AuthMethod,
	}, nil
}

func normalizeAgentFinancialAuditContext(values []AgentFinancialAuditContext) (AgentFinancialAuditContext, error) {
	if len(values) > 1 {
		return AgentFinancialAuditContext{}, errors.New("only one agent financial audit context is allowed")
	}
	if len(values) == 0 {
		return AgentFinancialAuditContext{}, nil
	}
	value := AgentFinancialAuditContext{
		RequestID:  strings.TrimSpace(values[0].RequestID),
		ClientIP:   strings.TrimSpace(values[0].ClientIP),
		AuthMethod: strings.TrimSpace(values[0].AuthMethod),
	}
	if !validAgentFinancialAuditText(value.RequestID, 128, true) ||
		!validAgentFinancialAuditText(value.ClientIP, 64, true) ||
		!validAgentFinancialAuditText(value.AuthMethod, 32, true) {
		return AgentFinancialAuditContext{}, errors.New("agent financial audit request context is invalid")
	}
	return value, nil
}

func validAgentFinancialAuditPrincipal(value string, allowEmpty bool) bool {
	if value == "" {
		return allowEmpty
	}
	return validAgentOperatorIdentity(value)
}

func validAgentFinancialAuditText(value string, maximum int, allowEmpty bool) bool {
	if value == "" {
		return allowEmpty
	}
	return len(value) <= maximum && strings.IndexFunc(value, unicode.IsControl) < 0
}
