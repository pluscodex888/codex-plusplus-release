package model

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

const requestContextAuditUsername = "aigirl"

type RequestContextAudit struct {
	Id          int                `json:"id"`
	RequestId   string             `json:"request_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	UserId      int                `json:"user_id" gorm:"not null;index"`
	Username    string             `json:"username" gorm:"type:varchar(64);not null;index"`
	ModelName   string             `json:"model_name" gorm:"type:varchar(191);index"`
	RequestPath string             `json:"request_path" gorm:"type:varchar(255)"`
	RelayFormat string             `json:"relay_format" gorm:"type:varchar(64)"`
	Body        RequestContextBody `json:"-" gorm:"not null"`
	BodySize    int64              `json:"body_size" gorm:"not null"`
	CreatedAt   int64              `json:"created_at" gorm:"not null;index"`
}

type RequestContextBody string

func (RequestContextBody) GormDataType() string { return "text" }

func (RequestContextBody) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == "mysql" {
		return "LONGTEXT"
	}
	return "TEXT"
}

type RequestContextAuditInput struct {
	RequestId, Username, ModelName, RequestPath, RelayFormat string
	UserId                                                   int
	Body                                                     []byte
}

func SaveRequestContextAudit(input RequestContextAuditInput) (bool, error) {
	if input.Username != requestContextAuditUsername || strings.TrimSpace(input.RequestId) == "" || len(input.Body) == 0 {
		return false, nil
	}
	var body map[string]any
	if err := common.Unmarshal(input.Body, &body); err != nil {
		return false, nil
	}
	digest := sha256.Sum256(input.Body)
	summary := map[string]any{
		"redacted": true, "sha256": hex.EncodeToString(digest[:]), "original_size": len(input.Body),
		"input_items": requestContextItemCount(body), "tool_count": requestContextToolCount(body),
	}
	sanitized, err := common.Marshal(summary)
	if err != nil {
		return false, err
	}
	item := &RequestContextAudit{RequestId: strings.TrimSpace(input.RequestId), UserId: input.UserId, Username: input.Username}
	item.ModelName, item.RequestPath, item.RelayFormat = input.ModelName, input.RequestPath, input.RelayFormat
	item.Body, item.BodySize, item.CreatedAt = RequestContextBody(sanitized), int64(len(input.Body)), time.Now().Unix()
	return saveRequestContextAuditItem(item)
}

func saveRequestContextAuditItem(item *RequestContextAudit) (bool, error) {
	filter := map[string]any{"request_id": item.RequestId}
	err := DB.Where(filter).Assign(item).FirstOrCreate(item).Error
	return err == nil, err
}

func GetRequestContextAudit(requestId string) (*RequestContextAudit, error) {
	item := &RequestContextAudit{}
	filter := map[string]any{"request_id": strings.TrimSpace(requestId)}
	err := DB.Where(filter).First(item).Error
	return item, err
}

func requestContextItemCount(body map[string]any) int {
	for _, key := range []string{"messages", "input", "contents"} {
		if items, ok := body[key].([]any); ok {
			return len(items)
		}
	}
	return 0
}

func requestContextToolCount(body map[string]any) int {
	for _, key := range []string{"tools", "functions"} {
		if items, ok := body[key].([]any); ok {
			return len(items)
		}
	}
	return 0
}
