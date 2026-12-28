package service

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Registry entries are server administrator configuration. Browser requests
// can select an allowed ID, never supply a remote, credential, privacy claim
// or filesystem path. PrivacyProofRef identifies the provider/admin receipt;
// Git reachability alone cannot establish repository visibility.
type TeamProjectRepositoryEntry struct {
	ID                string `json:"id"`
	Provider          string `json:"provider"`
	Remote            string `json:"remote"`
	Branch            string `json:"branch"`
	EvidencePrefix    string `json:"evidence_prefix"`
	CacheRoot         string `json:"cache_root"`
	GitExecutable     string `json:"git_executable"`
	CredentialHelper  string `json:"credential_helper,omitempty"`
	AllowedUserIDs    []int  `json:"allowed_user_ids"`
	PrivateVerifiedAt int64  `json:"private_verified_at"`
	PrivacyProofRef   string `json:"privacy_proof_ref"`
	Default           bool   `json:"default"`
}

type TeamProjectRepositoryRegistry struct {
	Entries []TeamProjectRepositoryEntry `json:"repositories"`
}

func validTeamRepositoryEntry(e TeamProjectRepositoryEntry) bool {
	u, err := url.Parse(e.Remote)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "ssh") || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(e.Remote, "\r\n\x00") {
		return false
	}
	if u.User != nil && (u.Scheme != "ssh" || u.User.Username() != "git") {
		return false
	}
	if u.User != nil {
		if _, ok := u.User.Password(); ok {
			return false
		}
	}
	if e.ID == "" || len(e.ID) > 128 || e.Provider == "" || e.PrivateVerifiedAt <= 0 || e.PrivacyProofRef == "" || len(e.AllowedUserIDs) == 0 || !validTeamDocumentPath(e.EvidencePrefix) || !filepath.IsAbs(e.CacheRoot) || !filepath.IsAbs(e.GitExecutable) {
		return false
	}
	if e.Branch == "" || len(e.Branch) > 128 || strings.HasPrefix(e.Branch, "-") || strings.HasPrefix(e.Branch, "/") || strings.HasSuffix(e.Branch, "/") || strings.Contains(e.Branch, "..") || strings.Contains(e.Branch, "@{") || strings.ContainsAny(e.Branch, " ~^:?*[\\\r\n\x00") {
		return false
	}
	return true
}

func LoadTeamProjectRepositoryRegistry() (TeamProjectRepositoryRegistry, error) {
	var result TeamProjectRepositoryRegistry
	name := os.Getenv("TEAM_PROJECT_REPOSITORY_REGISTRY")
	if name == "" {
		return result, nil
	}
	f, err := os.Open(name)
	if err != nil {
		return result, errors.New("team_repository_registry_unavailable")
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, 128*1024+1))
	if err != nil || len(body) > 128*1024 {
		return result, errors.New("team_repository_registry_invalid")
	}
	if common.ValidateJSONNoDuplicateObjectKeys(body) != nil || common.DecodeJsonStrict(body, &result) != nil || len(result.Entries) > 100 {
		return TeamProjectRepositoryRegistry{}, errors.New("team_repository_registry_invalid")
	}
	seen := map[string]bool{}
	for _, entry := range result.Entries {
		if !validTeamRepositoryEntry(entry) || seen[entry.ID] {
			return TeamProjectRepositoryRegistry{}, errors.New("team_repository_registry_invalid")
		}
		seen[entry.ID] = true
	}
	return result, nil
}

func (r TeamProjectRepositoryRegistry) ForUser(userID int, repositoryID string) (TeamProjectRepositoryEntry, bool) {
	for _, entry := range r.Entries {
		if entry.ID != repositoryID || !validTeamRepositoryEntry(entry) {
			continue
		}
		for _, allowed := range entry.AllowedUserIDs {
			if allowed == userID && userID > 0 {
				return entry, true
			}
		}
	}
	return TeamProjectRepositoryEntry{}, false
}

type TeamProjectRepositoryInput struct {
	RepositoryID                   string `json:"repository_id"`
	ExpectedRevision               int64  `json:"expected_revision"`
	ConfirmRepositoryAuthorization bool   `json:"confirm_repository_authorization"`
	AIEnabled                      bool   `json:"ai_enabled"`
}

type TeamProjectRepositoryService struct {
	DB       *gorm.DB
	Registry TeamProjectRepositoryRegistry
	Now      func() time.Time
}

func (s TeamProjectRepositoryService) Bind(ctx context.Context, userID int, projectID string, input TeamProjectRepositoryInput) (*model.TeamProjectRepositoryBinding, error) {
	entry, allowed := s.Registry.ForUser(userID, input.RepositoryID)
	if !allowed || !input.ConfirmRepositoryAuthorization || input.ExpectedRevision < 0 || input.ExpectedRevision >= 1<<62 {
		return nil, teamProtocolError("team_repository_authorization_required", 403, "select an available private repository and explicitly authorize it")
	}
	now := time.Now().Unix()
	if s.Now != nil {
		now = s.Now().Unix()
	}
	var result model.TeamProjectRepositoryBinding
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", projectID, userID).First(&p).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return model.ErrTeamNotFound
			}
			return err
		}
		var previous model.TeamProjectRepositoryBinding
		if p.RepositoryBindingID != "" {
			if err := tx.Where("id = ? AND owner_key = ? AND project_id = ?", p.RepositoryBindingID, p.OwnerKey, p.ID).First(&previous).Error; err != nil {
				return err
			}
		}
		if previous.Revision == input.ExpectedRevision+1 && previous.RepositoryID == entry.ID && previous.NormalizedRemote == entry.Remote && previous.Branch == entry.Branch && previous.EvidencePrefix == entry.EvidencePrefix && p.AIEnabled == input.AIEnabled && previous.AuthorizationRef != "" && previous.State != "revoked" {
			result = previous
			return nil
		}
		if previous.Revision != input.ExpectedRevision {
			return teamProtocolError("team_repository_revision_conflict", 409, "repository binding changed")
		}
		grant, err := common.Marshal(map[string]any{"user_id": userID, "project_id": p.ID, "repository_id": entry.ID, "remote": entry.Remote, "branch": entry.Branch, "confirmed": true, "authorized_at": now, "privacy_proof_ref": entry.PrivacyProofRef})
		if err != nil {
			return err
		}
		result = model.TeamProjectRepositoryBinding{ID: common.GetUUID(), OwnerKey: p.OwnerKey, ProjectID: p.ID, RepositoryID: entry.ID, Provider: entry.Provider, NormalizedRemote: entry.Remote, Branch: entry.Branch, EvidencePrefix: entry.EvidencePrefix, AuthorizationRef: TeamBytesDigest(grant), AuthorizationJSON: model.TeamDocument(grant), Revision: input.ExpectedRevision + 1, State: "authorized", Private: true, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		updates := map[string]any{"repository_binding_id": result.ID, "ai_enabled": input.AIEnabled, "ai_enabled_source": result.AuthorizationRef}
		if input.AIEnabled {
			updates["ai_enabled_at"] = now
		}
		// Project metadata version is not a Run's plan, budget or execution clock.
		updates["version"] = gorm.Expr("version + 1")
		return tx.Model(&model.TeamProject{}).Where("id = ? AND user_id = ?", p.ID, userID).Updates(updates).Error
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
