package model

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentAccountingArtifactMaximumDecodedBytes = 1024 * 1024

	AgentAccountingArtifactKindSettlement = "settlement_success"
	AgentAccountingArtifactKindAdjustment = "signed_adjustment"

	agentAccountingArtifactEncryptionKeyFileEnv = "AGENT_ACCOUNTING_ARTIFACT_ENCRYPTION_KEY_FILE"
	agentAccountingArtifactEncryptionAlgorithm  = "aes-256-gcm-v1"
)

var allowedAgentAccountingArtifactContentTypes = map[string]struct{}{
	"application/json":     {},
	"application/x-ndjson": {},
	"text/csv":             {},
	"text/plain":           {},
}

// AgentPaymentReportArtifact stores the exact provider export encrypted in the
// primary database. It is intentionally absent from API JSON responses.
type AgentPaymentReportArtifact struct {
	ID                   int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	ArtifactKind         string `json:"-" gorm:"type:varchar(32);not null;uniqueIndex:ux_agent_report_artifact_id,priority:1;uniqueIndex:ux_agent_report_artifact_sha,priority:1"`
	PaymentProvider      string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:ux_agent_report_artifact_id,priority:2;uniqueIndex:ux_agent_report_artifact_sha,priority:2"`
	ProviderAccountScope string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_report_artifact_id,priority:3;uniqueIndex:ux_agent_report_artifact_sha,priority:3"`
	ProviderReportID     string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_report_artifact_id,priority:4"`
	OriginalSHA256       string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_agent_report_artifact_sha,priority:4"`
	ContentType          string `json:"-" gorm:"type:varchar(64);not null"`
	TransportEncoding    string `json:"-" gorm:"type:varchar(16);not null"`
	PlaintextSize        int64  `json:"-" gorm:"not null"`
	EncryptionAlgorithm  string `json:"-" gorm:"type:varchar(32);not null"`
	EncryptionKeyID      string `json:"-" gorm:"type:char(16);not null"`
	Nonce                []byte `json:"-" gorm:"not null"`
	Ciphertext           []byte `json:"-" gorm:"not null"`
	CreatedBy            string `json:"-" gorm:"type:varchar(128);not null"`
	CreatedAt            string `json:"-" gorm:"type:varchar(40);not null"`
}

func (AgentPaymentReportArtifact) TableName() string {
	return "agent_payment_report_artifacts"
}

type AgentPaymentReportArtifactInput struct {
	ContentType       string
	TransportEncoding string
	Bytes             []byte
}

type agentPaymentPreparedReportArtifact struct {
	record    AgentPaymentReportArtifact
	plaintext []byte
	key       []byte
	keyID     string
}

type agentPaymentArtifactRowBinding struct {
	Locator string
	Offset  int64
	Length  int64
	SHA256  string
}

func prepareAgentPaymentReportArtifact(
	kind string,
	provider string,
	accountScope string,
	reportID string,
	createdBy string,
	input AgentPaymentReportArtifactInput,
) (*agentPaymentPreparedReportArtifact, error) {
	if kind != AgentAccountingArtifactKindSettlement && kind != AgentAccountingArtifactKindAdjustment {
		return nil, errors.New("agent accounting artifact kind is invalid")
	}
	contentType := strings.ToLower(strings.TrimSpace(input.ContentType))
	if _, ok := allowedAgentAccountingArtifactContentTypes[contentType]; !ok {
		return nil, errors.New("agent accounting artifact content type is not allowed")
	}
	transportEncoding := strings.ToLower(strings.TrimSpace(input.TransportEncoding))
	if transportEncoding != "base64" {
		return nil, errors.New("agent accounting artifact transport encoding is not allowed")
	}
	if len(input.Bytes) == 0 || len(input.Bytes) > AgentAccountingArtifactMaximumDecodedBytes {
		return nil, errors.New("agent accounting artifact decoded size is invalid")
	}
	if !utf8.Valid(input.Bytes) || bytes.IndexByte(input.Bytes, 0) >= 0 {
		return nil, errors.New("agent accounting artifact must be NUL-free UTF-8")
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	accountScope = strings.TrimSpace(accountScope)
	reportID = strings.TrimSpace(reportID)
	createdBy = strings.TrimSpace(createdBy)
	if !agentManualSettlementImportProvider(provider) || !validProviderReference(accountScope) ||
		!validProviderReference(reportID) || !validAgentSettlementRootIdentity(createdBy) {
		return nil, errors.New("agent accounting artifact identity is invalid")
	}
	key, keyID, err := loadAgentAccountingArtifactEncryptionKey()
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(input.Bytes)
	record := AgentPaymentReportArtifact{
		ArtifactKind: kind, PaymentProvider: provider, ProviderAccountScope: accountScope,
		ProviderReportID: reportID, OriginalSHA256: hex.EncodeToString(digest[:]),
		ContentType: contentType, TransportEncoding: transportEncoding,
		PlaintextSize: int64(len(input.Bytes)), EncryptionAlgorithm: agentAccountingArtifactEncryptionAlgorithm,
		EncryptionKeyID: keyID, CreatedBy: createdBy, CreatedAt: utcMicrosecondText(time.Now()),
	}
	return &agentPaymentPreparedReportArtifact{
		record: record, plaintext: append([]byte(nil), input.Bytes...), key: key, keyID: keyID,
	}, nil
}

func storeAgentPaymentReportArtifactTx(tx *gorm.DB, prepared *agentPaymentPreparedReportArtifact) (*AgentPaymentReportArtifact, error) {
	if tx == nil || prepared == nil || len(prepared.plaintext) == 0 || len(prepared.key) != 32 {
		return nil, errors.New("agent accounting artifact is not prepared")
	}
	block, err := aes.NewCipher(prepared.key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	record := prepared.record
	record.Nonce = nonce
	record.Ciphertext = aead.Seal(nil, nonce, prepared.plaintext, agentPaymentReportArtifactAAD(&record))
	created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
	if created.Error != nil {
		return nil, created.Error
	}

	var byID AgentPaymentReportArtifact
	if err := tx.Where(
		"artifact_kind = ? AND payment_provider = ? AND provider_account_scope = ? AND provider_report_id = ?",
		record.ArtifactKind, record.PaymentProvider, record.ProviderAccountScope, record.ProviderReportID,
	).First(&byID).Error; err != nil {
		return nil, err
	}
	var bySHA AgentPaymentReportArtifact
	if err := tx.Where(
		"artifact_kind = ? AND payment_provider = ? AND provider_account_scope = ? AND original_sha256 = ?",
		record.ArtifactKind, record.PaymentProvider, record.ProviderAccountScope, record.OriginalSHA256,
	).First(&bySHA).Error; err != nil {
		return nil, err
	}
	if byID.ID != bySHA.ID || byID.ProviderReportID != record.ProviderReportID ||
		byID.OriginalSHA256 != record.OriginalSHA256 || byID.ContentType != record.ContentType ||
		byID.TransportEncoding != record.TransportEncoding || byID.PlaintextSize != record.PlaintextSize {
		return nil, errors.New("agent accounting artifact report id/hash binding conflicts")
	}
	plaintext, err := decryptAgentPaymentReportArtifact(&byID)
	if err != nil || !bytes.Equal(plaintext, prepared.plaintext) {
		return nil, errors.New("agent accounting artifact immutable bytes conflict")
	}
	return &byID, nil
}

func loadAndVerifyAgentPaymentReportArtifactTx(
	tx *gorm.DB,
	artifactID int64,
	kind string,
	provider string,
	accountScope string,
	reportID string,
	expectedSHA string,
	expectedContentType string,
	expectedSize int64,
	lock bool,
) (*AgentPaymentReportArtifact, []byte, error) {
	if tx == nil || artifactID <= 0 {
		return nil, nil, errors.New("agent accounting artifact reference is invalid")
	}
	var artifact AgentPaymentReportArtifact
	query := tx.Where("id = ?", artifactID)
	if lock && tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.First(&artifact).Error; err != nil {
		return nil, nil, err
	}
	if artifact.ArtifactKind != kind || artifact.PaymentProvider != provider ||
		artifact.ProviderAccountScope != accountScope || artifact.ProviderReportID != reportID ||
		artifact.OriginalSHA256 != expectedSHA || artifact.ContentType != expectedContentType ||
		artifact.TransportEncoding != "base64" || artifact.PlaintextSize != expectedSize ||
		artifact.EncryptionAlgorithm != agentAccountingArtifactEncryptionAlgorithm ||
		!lowerHexSHA256Pattern.MatchString(artifact.OriginalSHA256) ||
		artifact.PlaintextSize <= 0 || artifact.PlaintextSize > AgentAccountingArtifactMaximumDecodedBytes {
		return nil, nil, errors.New("agent accounting artifact immutable metadata conflicts")
	}
	plaintext, err := decryptAgentPaymentReportArtifact(&artifact)
	if err != nil {
		return nil, nil, err
	}
	digest := sha256.Sum256(plaintext)
	if int64(len(plaintext)) != artifact.PlaintextSize || hex.EncodeToString(digest[:]) != artifact.OriginalSHA256 {
		return nil, nil, errors.New("agent accounting artifact plaintext verification failed")
	}
	return &artifact, plaintext, nil
}

func verifyAgentPaymentArtifactRowBindings(plaintext []byte, rows []agentPaymentArtifactRowBinding) error {
	seenRanges := make(map[string]struct{}, len(rows))
	ordered := append([]agentPaymentArtifactRowBinding(nil), rows...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Offset == ordered[j].Offset {
			return ordered[i].Length < ordered[j].Length
		}
		return ordered[i].Offset < ordered[j].Offset
	})
	var previousEnd int64
	for index, row := range ordered {
		if !validAgentAdjustmentImportText(row.Locator, 191) || row.Offset < 0 || row.Length <= 0 ||
			row.Offset > int64(len(plaintext)) || row.Length > int64(len(plaintext))-row.Offset ||
			!lowerHexSHA256Pattern.MatchString(row.SHA256) {
			return fmt.Errorf("artifact row %q byte range is invalid", row.Locator)
		}
		rangeKey := fmt.Sprintf("%d:%d", row.Offset, row.Length)
		if _, duplicate := seenRanges[rangeKey]; duplicate {
			return fmt.Errorf("artifact row %q reuses a byte range", row.Locator)
		}
		seenRanges[rangeKey] = struct{}{}
		end := row.Offset + row.Length
		if index > 0 && row.Offset < previousEnd {
			return fmt.Errorf("artifact row %q overlaps another byte range", row.Locator)
		}
		previousEnd = end
		digest := sha256.Sum256(plaintext[int(row.Offset):int(end)])
		if hex.EncodeToString(digest[:]) != row.SHA256 {
			return fmt.Errorf("artifact row %q hash does not match original bytes", row.Locator)
		}
	}
	return nil
}

func agentPaymentArtifactRowSHA(plaintext []byte, locator string, offset, length int64) (string, error) {
	if !validAgentAdjustmentImportText(locator, 191) || offset < 0 || length <= 0 ||
		offset > int64(len(plaintext)) || length > int64(len(plaintext))-offset {
		return "", fmt.Errorf("artifact row %q byte range is invalid", strings.TrimSpace(locator))
	}
	end := offset + length
	digest := sha256.Sum256(plaintext[int(offset):int(end)])
	return hex.EncodeToString(digest[:]), nil
}

func decryptAgentPaymentReportArtifact(artifact *AgentPaymentReportArtifact) ([]byte, error) {
	if artifact == nil || artifact.EncryptionAlgorithm != agentAccountingArtifactEncryptionAlgorithm {
		return nil, errors.New("agent accounting artifact encryption metadata is invalid")
	}
	key, keyID, err := loadAgentAccountingArtifactEncryptionKey()
	if err != nil {
		return nil, err
	}
	if keyID != artifact.EncryptionKeyID {
		return nil, errors.New("agent accounting artifact encryption key is unavailable")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(artifact.Nonce) != aead.NonceSize() || len(artifact.Ciphertext) < aead.Overhead() {
		return nil, errors.New("agent accounting artifact ciphertext is invalid")
	}
	plaintext, err := aead.Open(nil, artifact.Nonce, artifact.Ciphertext, agentPaymentReportArtifactAAD(artifact))
	if err != nil {
		return nil, errors.New("agent accounting artifact authentication failed")
	}
	return plaintext, nil
}

func agentPaymentReportArtifactAAD(artifact *AgentPaymentReportArtifact) []byte {
	return []byte(strings.Join([]string{
		artifact.ArtifactKind,
		artifact.PaymentProvider,
		artifact.ProviderAccountScope,
		artifact.ProviderReportID,
		artifact.OriginalSHA256,
		artifact.ContentType,
		artifact.TransportEncoding,
		fmt.Sprintf("%d", artifact.PlaintextSize),
		agentAccountingArtifactEncryptionAlgorithm,
		artifact.EncryptionKeyID,
	}, "\x00"))
}

func loadAgentAccountingArtifactEncryptionKey() ([]byte, string, error) {
	path := strings.TrimSpace(os.Getenv(agentAccountingArtifactEncryptionKeyFileEnv))
	if path == "" || !filepath.IsAbs(path) {
		return nil, "", errors.New("agent accounting artifact encryption key file is not configured with an absolute path")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1024 {
		return nil, "", errors.New("agent accounting artifact encryption key file is invalid")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", errors.New("agent accounting artifact encryption key file cannot be read")
	}
	key := raw
	trimmed := strings.TrimSpace(string(raw))
	if len(raw) != 32 {
		switch {
		case len(trimmed) == 64:
			key, err = hex.DecodeString(trimmed)
		case len(trimmed) == 44:
			key, err = base64.StdEncoding.Strict().DecodeString(trimmed)
		default:
			err = errors.New("invalid key encoding")
		}
	}
	if err != nil || len(key) != 32 {
		return nil, "", errors.New("agent accounting artifact encryption key must contain exactly 32 bytes")
	}
	key = append([]byte(nil), key...)
	digest := sha256.Sum256(key)
	return key, hex.EncodeToString(digest[:8]), nil
}

func configuredAgentImportProfile(envName, provider, accountScope, profile string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	accountScope = strings.TrimSpace(accountScope)
	profile = strings.TrimSpace(profile)
	raw := strings.TrimSpace(os.Getenv(envName))
	if raw == "" {
		return false
	}
	found := false
	seen := make(map[string]string)
	for _, item := range strings.Split(raw, ",") {
		parts := strings.Split(strings.TrimSpace(item), "=")
		if len(parts) != 2 {
			return false
		}
		identity := strings.Split(strings.TrimSpace(parts[0]), "@")
		configuredProfile := strings.TrimSpace(parts[1])
		if len(identity) != 2 || !agentManualSettlementImportProvider(identity[0]) ||
			!validProviderReference(identity[1]) || !validProviderReference(configuredProfile) {
			return false
		}
		key := strings.ToLower(strings.TrimSpace(identity[0])) + "@" + strings.TrimSpace(identity[1])
		if previous, duplicate := seen[key]; duplicate && previous != configuredProfile {
			return false
		}
		seen[key] = configuredProfile
		if key == provider+"@"+accountScope && configuredProfile == profile {
			found = true
		}
	}
	return found
}
