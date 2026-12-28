package service

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var imageSHA256Pattern = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)

type teamImageData struct {
	B64JSON string `json:"b64_json"`
	URL     string `json:"url"`
}

// RecordTeamImageManifestTx stores only delivery metadata. It is called from
// the same transaction that commits a complete model step, so an interrupted
// stream can never create a handoff artifact.
func RecordTeamImageManifestTx(tx *gorm.DB, auth *TeamRoleRelayAuthorization, step model.TeamModelStep, response []byte, responseDigest string) error {
	if tx == nil || auth == nil || len(response) == 0 || responseDigest == "" {
		return errors.New("invalid image manifest input")
	}
	var existing []model.TeamImageArtifact
	if err := tx.Where("step_id = ?", step.ID).Order("ordinal asc").Find(&existing).Error; err != nil {
		return err
	}
	if len(existing) > 0 {
		for _, row := range existing {
			if row.ResponseDigest != responseDigest {
				return teamProtocolError("team_image_manifest_conflict", 409, "image terminal evidence changed")
			}
		}
		return nil
	}
	items, err := decodeTeamImageData(response)
	if err != nil {
		return err
	}
	expectedCount := auth.ImageN
	if expectedCount == 0 {
		expectedCount = 1
	}
	if len(items) == 0 || len(items) > 128 || uint(len(items)) != expectedCount {
		return teamProtocolError("team_image_manifest_invalid", 409, "image terminal has no bounded delivery items")
	}
	now := time.Now().Unix()
	for ordinal, item := range items {
		row := model.TeamImageArtifact{ID: common.GetUUID(), OwnerKey: teamScopeKey(auth.Owner.UserID, auth.Owner.AnswerUserID), RunID: step.RunID, TaskID: step.TaskID, GrantID: step.GrantID, StepID: step.ID, Ordinal: ordinal, ResponseDigest: responseDigest, SourceKind: item.kind, SourceDigest: item.digest, SourceURL: item.url, MimeType: item.mime, State: "terminal_pending", CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

type teamImageManifestItem struct {
	kind   string
	digest string
	url    string
	mime   string
}

func decodeTeamImageData(raw []byte) ([]teamImageManifestItem, error) {
	var envelope struct {
		Type string          `json:"type"`
		Data []teamImageData `json:"data"`
		URL  string          `json:"url"`
	}
	// Provider image envelopes include created, usage, revised_prompt and
	// format metadata. Those are not role-control fields. Preserve tolerance
	// for provider additions while still rejecting ambiguous duplicate keys.
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &envelope) != nil {
		return nil, teamProtocolError("team_image_manifest_invalid", 409, "image terminal is invalid")
	}
	if len(envelope.Data) == 0 && envelope.URL != "" {
		envelope.Data = []teamImageData{{URL: envelope.URL}}
	}
	items := make([]teamImageManifestItem, 0, len(envelope.Data))
	for _, data := range envelope.Data {
		if data.B64JSON != "" {
			decoded, err := base64.StdEncoding.DecodeString(data.B64JSON)
			if err != nil || len(decoded) == 0 {
				return nil, teamProtocolError("team_image_manifest_invalid", 409, "image base64 data is invalid")
			}
			items = append(items, teamImageManifestItem{kind: "base64", digest: TeamBytesDigest(decoded), mime: detectImageMime(decoded)})
			continue
		}
		if strings.TrimSpace(data.URL) != "" {
			u, err := url.Parse(data.URL)
			if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
				return nil, teamProtocolError("team_image_manifest_invalid", 409, "image URL is invalid")
			}
			items = append(items, teamImageManifestItem{kind: "url", digest: TeamBytesDigest([]byte(data.URL)), url: data.URL})
			continue
		}
		return nil, teamProtocolError("team_image_manifest_invalid", 409, "image terminal contains an empty delivery item")
	}
	return items, nil
}

// sanitizeTeamImageResponse keeps the durable step proof small and metadata
// only. The original response digest remains on TeamModelStep and is used by
// the manifest rows, while provider base64 bytes are never copied into the
// team history record.
func sanitizeTeamImageResponse(raw []byte) []byte {
	var value any
	if common.Unmarshal(raw, &value) != nil {
		return []byte(`{"image_manifest_only":true}`)
	}
	var scrub func(any)
	scrub = func(current any) {
		switch typed := current.(type) {
		case map[string]any:
			if encoded, ok := typed["b64_json"].(string); ok && encoded != "" {
				if decoded, err := base64.StdEncoding.DecodeString(encoded); err == nil {
					typed["b64_json_sha256"] = TeamBytesDigest(decoded)
				}
			}
			delete(typed, "b64_json")
			for _, child := range typed {
				scrub(child)
			}
		case []any:
			for _, child := range typed {
				scrub(child)
			}
		}
	}
	scrub(value)
	clean, err := common.Marshal(value)
	if err != nil || len(clean) == 0 {
		return []byte(`{"image_manifest_only":true}`)
	}
	return clean
}

func detectImageMime(data []byte) string {
	if len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n" {
		return "image/png"
	}
	if len(data) >= 3 && string(data[:3]) == "\xff\xd8\xff" {
		return "image/jpeg"
	}
	if len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
		return "image/gif"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	return "application/octet-stream"
}

type TeamImageArtifactACK struct {
	ArtifactID       string
	GrantID          string
	GrantToken       string
	ClientInstanceID string
	LocalCommitID    string
	LocalPath        string
	SHA256           string
	Size             int64
	MimeType         string
}

func (s TeamRunService) AcknowledgeImageArtifact(ctx context.Context, owner TeamOwner, runID string, ack TeamImageArtifactACK) (*model.TeamImageArtifact, error) {
	if ack.ArtifactID == "" || ack.GrantID == "" || len(ack.GrantToken) < 16 || len(ack.GrantToken) > 256 || ack.ClientInstanceID == "" || ack.LocalCommitID == "" || len(ack.LocalCommitID) > 128 || ack.Size < 0 || ack.Size > 1<<40 || !imageSHA256Pattern.MatchString(ack.SHA256) || strings.TrimSpace(ack.LocalPath) == "" || len(ack.LocalPath) > 2048 || strings.ContainsAny(ack.LocalPath, "\x00\r\n") || len(ack.MimeType) > 128 {
		return nil, teamProtocolError("team_image_ack_invalid", 400, "image artifact acknowledgement is invalid")
	}
	if filepath.IsAbs(ack.LocalPath) == false && strings.HasPrefix(filepath.Clean(ack.LocalPath), "..") {
		return nil, teamProtocolError("team_image_ack_invalid", 400, "image artifact path escapes the workspace")
	}
	_, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var result model.TeamImageArtifact
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// SQLite has no row-level FOR UPDATE. Acquire its write reservation
		// before reading the authoritative state; other databases use the shared
		// parent-before-child run lock below.
		if tx.Dialector.Name() == "sqlite" {
			if err := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).UpdateColumn("event_sequence", gorm.Expr("event_sequence")).Error; err != nil {
				return err
			}
		}
		run, sourceAllowed, err := lockTeamReportedRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if err != nil {
			return err
		}
		if ack.ClientInstanceID != run.ClientInstanceID {
			return teamProtocolError("team_image_ack_conflict", 409, "image artifact belongs to another client instance")
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", ack.ArtifactID, runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&result).Error; err != nil {
			return err
		}
		if result.GrantID != ack.GrantID {
			return teamProtocolError("team_image_ack_conflict", 409, "image artifact grant identity does not match")
		}
		var grant model.TeamGrant
		if err := tx.Where("id = ? AND run_id = ?", ack.GrantID, runID).First(&grant).Error; err != nil {
			return teamProtocolError("team_grant_denied", 409, "execution grant is invalid, expired or revoked")
		}
		hash := TeamBytesDigest([]byte(ack.GrantToken))
		if subtle.ConstantTimeCompare([]byte(hash), []byte(grant.TokenHash)) != 1 || grant.TaskID != result.TaskID {
			return teamProtocolError("team_grant_denied", 409, "execution grant is invalid, expired or revoked")
		}
		var step model.TeamModelStep
		if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", result.StepID, runID, result.TaskID, ack.GrantID).First(&step).Error; err != nil || step.State != "completed" {
			return teamProtocolError("team_image_ack_invalid", 409, "image model step is not complete")
		}
		var task model.TeamTask
		if err := tx.Where("id = ? AND run_id = ?", result.TaskID, runID).First(&task).Error; err != nil || task.RoleKey != model.TeamRoleArt {
			return teamProtocolError("team_image_ack_invalid", 409, "image artifact role is invalid")
		}
		if result.State == "staged" {
			if result.LocalPath != ack.LocalPath || result.LocalCommitID != ack.LocalCommitID || !strings.EqualFold(result.LocalSHA256, ack.SHA256) || result.LocalSize != ack.Size || result.LocalMimeType != ack.MimeType {
				return teamProtocolError("team_image_ack_conflict", 409, "image artifact was acknowledged with different local identity")
			}
			return nil
		}
		// A committed, authenticated duplicate above only reads its original
		// receipt, even after cancellation/expiry. New acknowledgements still
		// require a live assignment and the current parent/run execution fence.
		if !sourceAllowed || grant.State != "active" || grant.ExpiresAt <= time.Now().Unix() || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch || run.State != "running" {
			return teamProtocolError("team_grant_denied", 409, "execution grant is invalid, expired or revoked")
		}
		if result.State != "terminal_pending" {
			return teamProtocolError("team_image_ack_invalid", 409, "image artifact is not awaiting acknowledgement")
		}
		if result.SourceKind == "base64" && !strings.EqualFold(result.SourceDigest, ack.SHA256) {
			return teamProtocolError("team_image_ack_digest_mismatch", 409, "local image digest does not match the provider artifact")
		}
		updates := map[string]any{"state": "staged", "local_path": ack.LocalPath, "local_commit_id": ack.LocalCommitID, "local_sha256": strings.ToLower(ack.SHA256), "local_size": ack.Size, "local_mime_type": ack.MimeType, "updated_at": time.Now().Unix()}
		if err := tx.Model(&result).Updates(updates).Error; err != nil {
			return err
		}
		result.State, result.LocalPath, result.LocalCommitID, result.LocalSHA256, result.LocalSize, result.LocalMimeType = "staged", ack.LocalPath, ack.LocalCommitID, strings.ToLower(ack.SHA256), ack.Size, ack.MimeType
		return appendTeamRunEvent(tx, run, "image_artifact.staged", map[string]any{"artifact_id": result.ID, "task_id": result.TaskID})
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func trustedTeamImageArtifacts(tx *gorm.DB, task model.TeamTask, bundle TeamRoleBundle) ([]TeamRoleEvidenceFact, error) {
	var rows []model.TeamImageArtifact
	if err := tx.Where("run_id = ? AND task_id = ? AND state = ?", task.RunID, task.ID, "staged").Order("ordinal asc, id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	facts := make([]TeamRoleEvidenceFact, 0, len(rows))
	for _, row := range rows {
		if row.LocalSHA256 == "" || row.LocalPath == "" {
			continue
		}
		facts = append(facts, TeamRoleEvidenceFact{TaskID: task.ID, InputSnapshotID: bundle.InputSnapshotID, Ref: "image-artifact:" + row.ID, Source: "image_manifest", Version: row.ResponseDigest, Digest: row.LocalSHA256, Kind: "artifact", State: "completed"})
	}
	return facts, nil
}
