package service

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamDecompositionPrepareTool = "prepare_decomposition_baseline"
const teamDecompositionPrepareLimit = 2 * 1024 * 1024

const teamDecompositionPrepareInstruction = `For initial_decomposition, use the assigned team_prepare_decomposition_baseline tool with {"candidate": your complete decomposition_baseline DTO, "digest":"" inside that candidate}. Include every candidate/boundary/task/risk field in the RoleResult schema; only scope_digest is optional. Keep nullable lists as null or [] exactly as intended. The tool computes the typed DTO canonical digest and returns {schema_version:1,decomposition_baseline:...}; copy that returned candidate into the final RoleResult without editing it or guessing a hash. It does not write HANDOFF, implement tasks, provide artifact/test evidence, confirm the blueprint or sign for the user. Ordinary local HANDOFF ACK remains required. If preparation is rejected, use its actual error to correct the candidate within the remaining model budget; never claim a successful calculation or approval.`

const teamDecompositionPlannerInstruction = ` When planning a heavy technical_expert initial_decomposition and the actual client advertises prepare_decomposition_baseline, assign that read-only tool and at least two model steps (prepare candidate, then final report). It is unavailable to other purposes/roles/templates, and gives no file writes or approval. Preserve the ordinary total model/cost budget; if the real capability or two steps are unavailable, retain an assistant-owned prerequisite rather than inventing a digest.`

func teamDecompositionPrepareInvalid() error {
	return teamProtocolError("team_decomposition_prepare_invalid", 422, "decomposition preparation requires the complete original bounded candidate")
}

func validateTeamDecompositionPrepareTask(spec dto.TeamPlannedTask, config model.TeamExecutionConfig) error {
	if !teamStringContains(spec.AllowedTools, teamDecompositionPrepareTool) {
		return nil
	}
	if config.TemplateKey != model.TeamTemplateHeavy || spec.RoleKey != model.TeamRoleTechnicalExpert || spec.Purpose != teamInitialDecomposition || spec.ActivityKind != "discovery" && spec.ActivityKind != "draft" || len(spec.WritePaths) != 0 || spec.MaxModelSteps < 2 {
		return teamDecompositionPrepareInvalid()
	}
	return nil
}

// Match the complete typed DTO, including required zero/empty fields. JSON null
// is legal for slices, never for strings, scalars or nested objects. The only
// optional DTO field is scope_digest; its empty value uses Go's omitempty.
func teamDecompositionShape(raw []byte, typ reflect.Type) bool {
	raw = bytes.TrimSpace(raw)
	switch typ.Kind() {
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if common.Unmarshal(raw, &fields) != nil || fields == nil {
			return false
		}
		known := map[string]bool{}
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			tag := strings.Split(field.Tag.Get("json"), ",")
			known[tag[0]] = true
			value, present := fields[tag[0]]
			if !present {
				if len(tag) > 1 && tag[1] == "omitempty" {
					continue
				}
				return false
			}
			if !teamDecompositionShape(value, field.Type) {
				return false
			}
		}
		for key := range fields {
			if !known[key] {
				return false
			}
		}
		return true
	case reflect.Slice:
		if bytes.Equal(raw, []byte("null")) {
			return true
		}
		var items []json.RawMessage
		if common.Unmarshal(raw, &items) != nil || items == nil {
			return false
		}
		for _, item := range items {
			if !teamDecompositionShape(item, typ.Elem()) {
				return false
			}
		}
		return true
	case reflect.String:
		var value string
		return len(raw) > 0 && raw[0] == '"' && common.Unmarshal(raw, &value) == nil
	case reflect.Int, reflect.Int64:
		var value int64
		return !bytes.Equal(raw, []byte("null")) && common.Unmarshal(raw, &value) == nil && value >= -9007199254740991 && value <= 9007199254740991
	case reflect.Bool:
		return bytes.Equal(raw, []byte("true")) || bytes.Equal(raw, []byte("false"))
	}
	return false
}

type teamDecompositionPrepareRequest struct {
	Candidate dto.TeamDecompositionBaseline `json:"candidate"`
}
type teamDecompositionPrepareOutput struct {
	SchemaVersion int                           `json:"schema_version"`
	Baseline      dto.TeamDecompositionBaseline `json:"decomposition_baseline"`
}
type teamDecompositionPrepareReply struct {
	Success      bool `json:"success"`
	ContentItems []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"contentItems"`
}

func prepareTeamDecompositionCandidate(raw []byte, projectID string) (*dto.TeamDecompositionBaseline, error) {
	var request teamDecompositionPrepareRequest
	if len(raw) > teamDecompositionPrepareLimit || !utf8.Valid(raw) || common.DecodeJsonStrict(raw, &request) != nil || !teamDecompositionShape(raw, reflect.TypeOf(request)) {
		return nil, teamDecompositionPrepareInvalid()
	}
	// Reject invalid Unicode escapes before typed decoding can replace them.
	if _, err := TeamJSONDigest(raw); err != nil {
		return nil, teamDecompositionPrepareInvalid()
	}
	b := request.Candidate
	if b.SchemaVersion != 1 || b.State != "candidate" || b.ProjectID != projectID || !validTeamIdentifier(b.ProjectID) || !validTeamIdentifier(b.BlueprintID) || b.Revision < 1 || b.Digest != "" || b.ScopeDigest != "" && !validTeamIdentifier(b.ScopeDigest) || len(b.Boundaries) == 0 || len(b.Tasks) == 0 || strings.TrimSpace(b.BudgetEstimate) == "" || strings.TrimSpace(b.NextAction) == "" {
		return nil, teamDecompositionPrepareInvalid()
	}
	body, err := common.Marshal(b)
	if err != nil {
		return nil, err
	}
	b.Digest, err = TeamJSONDigest(body)
	if err != nil {
		return nil, err
	}
	output, err := common.Marshal(teamDecompositionPrepareOutput{1, b})
	if err != nil {
		return nil, err
	}
	if len(output) > teamDecompositionPrepareLimit {
		return nil, teamDecompositionPrepareInvalid()
	}
	return &b, nil
}

func validateTeamDecompositionPrepareOperation(tx *gorm.DB, operation model.TeamToolOperation, result []byte, state string) error {
	if operation.RequestJSON == nil {
		return teamDecompositionPrepareInvalid()
	}
	request := []byte(*operation.RequestJSON)
	digest, err := TeamJSONDigest(request)
	if err != nil || digest != operation.RequestDigest {
		return teamDecompositionPrepareInvalid()
	}
	var record model.TeamRoleBundleRecord
	if err := tx.Where("run_id = ? AND task_id = ?", operation.RunID, operation.TaskID).First(&record).Error; err != nil {
		return err
	}
	bundle, err := decodeTeamRoleBundle(record)
	if err != nil {
		return err
	}
	if bundle.RoleSnapshot.RoleKey != model.TeamRoleTechnicalExpert || bundle.Purpose != teamInitialDecomposition || bundle.ActivityKind != "discovery" && bundle.ActivityKind != "draft" || len(bundle.WritePaths) != 0 || bundle.RemainingModelSteps < 2 || !teamStringContains(bundle.AllowedTools, teamDecompositionPrepareTool) {
		return teamDecompositionPrepareInvalid()
	}
	candidate, err := prepareTeamDecompositionCandidate(request, bundle.ProjectID)
	if err != nil {
		return err
	}
	if err := validateInitialDecompositionBaseline(*bundle, candidate); err != nil {
		return err
	}
	if state != "completed" {
		return nil
	} // Observing failure/unknown never creates candidate authority.
	var reply teamDecompositionPrepareReply
	if len(result) > teamDecompositionPrepareLimit || !utf8.Valid(result) || common.DecodeJsonStrict(result, &reply) != nil || !teamDecompositionShape(result, reflect.TypeOf(reply)) || !reply.Success || len(reply.ContentItems) != 1 || reply.ContentItems[0].Type != "inputText" {
		return teamDecompositionPrepareInvalid()
	}
	var output teamDecompositionPrepareOutput
	text := []byte(reply.ContentItems[0].Text)
	if _, err := TeamJSONDigest(text); err != nil {
		return teamDecompositionPrepareInvalid()
	}
	if common.DecodeJsonStrict(text, &output) != nil || !teamDecompositionShape(text, reflect.TypeOf(output)) || output.SchemaVersion != 1 {
		return teamDecompositionPrepareInvalid()
	}
	// The embedded JSON string has different object-key order on JS and Go.
	// Compare typed/JCS candidate semantics, while RecordToolResult retains and
	// hashes the client's ORIGINAL outer result bytes for its operation receipt.
	actual, err := common.Marshal(output.Baseline)
	if err != nil {
		return err
	}
	expected, err := common.Marshal(*candidate)
	if err != nil {
		return err
	}
	actualDigest, err := TeamJSONDigest(actual)
	if err != nil {
		return err
	}
	expectedDigest, err := TeamJSONDigest(expected)
	if err != nil {
		return err
	}
	if actualDigest != expectedDigest {
		return teamDecompositionPrepareInvalid()
	}
	return nil
}
