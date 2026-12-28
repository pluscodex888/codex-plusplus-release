package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const teamPlannerSourceAcceptanceIDsSchema = "team-plan-source-acceptance-ids/v1"

type teamPlannerSourceAcceptanceIDsPolicy struct {
	Schema string `json:"schema"`
}

type teamPlannerSourceAcceptanceIDAdjustment struct {
	TaskIndex    int    `json:"task_index"`
	TaskKey      string `json:"task_key"`
	RuleIndex    int    `json:"rule_index"`
	SourceRef    string `json:"source_ref"`
	AcceptanceID string `json:"acceptance_id"`
}

type teamPlannerSourceAcceptanceIDsAudit struct {
	Schema               string                                    `json:"schema"`
	RawPlanDigest        string                                    `json:"raw_plan_digest"`
	NormalizedPlanDigest string                                    `json:"normalized_plan_digest"`
	Adjustments          []teamPlannerSourceAcceptanceIDAdjustment `json:"adjustments"`
}

// A newly frozen request must explicitly opt into this projection. An older
// input-edge or review-budget policy cannot grant this separate behavior.
func teamPlannerFrozenSourceAcceptanceIDs(raw []byte) (bool, error) {
	invalid := teamProtocolError("team_planner_invalid", 409, "planner source acceptance ID policy is corrupt or unsupported")
	var request struct {
		Input []struct{ Role, Content string }
	}
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &request) != nil || len(request.Input) != 1 || request.Input[0].Role != "user" {
		return false, invalid
	}
	content := []byte(request.Input[0].Content)
	var view map[string]json.RawMessage
	if common.GetJsonType(content) != "object" || common.DecodeJsonStrict(content, &view) != nil {
		return false, invalid
	}
	rawPolicy, present := view["plan_source_acceptance_ids_policy"]
	if !present {
		return false, nil
	}
	var policy teamPlannerSourceAcceptanceIDsPolicy
	if common.GetJsonType(rawPolicy) != "object" || common.DecodeJsonStrict(rawPolicy, &policy) != nil || policy.Schema != teamPlannerSourceAcceptanceIDsSchema {
		return false, invalid
	}
	return true, nil
}

// This pure projection neither enables its policy nor admits executable work.
// The caller must verify the frozen policy, current authority and full source
// obligations, then persist a recomputable audit with the original response.
// ParseTeamPlannerResponse remains unchanged so raw-plan identity is retained.
func teamPlannerNormalizeSourceAcceptanceIDs(response []byte) (*dto.TeamPlan, *teamPlannerSourceAcceptanceIDsAudit, error) {
	plan, err := ParseTeamPlannerResponse(response)
	if err != nil {
		return nil, nil, err
	}
	rawPlan, err := common.Marshal(plan)
	if err != nil {
		return nil, nil, err
	}
	var normalized dto.TeamPlan
	if err = common.Unmarshal(rawPlan, &normalized); err != nil {
		return nil, nil, err
	}
	// A string field in the typed plan loses the distinction between absence,
	// null and an empty string. Inspect keys in the same validated output text.
	var envelope struct {
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if err = common.Unmarshal(response, &envelope); err != nil {
		return nil, nil, err
	}
	var text strings.Builder
	for _, item := range envelope.Output {
		if item.Type == "message" {
			for _, content := range item.Content {
				text.WriteString(content.Text)
			}
		}
	}
	var fields struct {
		Tasks []struct {
			SourceAcceptanceRules []struct {
				FileRule map[string]json.RawMessage `json:"file_rule"`
			} `json:"source_acceptance_rules"`
		} `json:"tasks"`
	}
	if err = common.Unmarshal([]byte(text.String()), &fields); err != nil {
		return nil, nil, err
	}
	invalid := teamSourceAcceptanceInvalid()
	if len(fields.Tasks) != len(plan.Tasks) {
		return nil, nil, invalid
	}
	audit := &teamPlannerSourceAcceptanceIDsAudit{Schema: teamPlannerSourceAcceptanceIDsSchema, Adjustments: []teamPlannerSourceAcceptanceIDAdjustment{}}
	for i, task := range plan.Tasks {
		if len(fields.Tasks[i].SourceAcceptanceRules) != len(task.SourceAcceptanceRules) {
			return nil, nil, invalid
		}
		for j, rule := range task.SourceAcceptanceRules {
			if rule.FileRule == nil {
				continue
			}
			if !validTeamIdentifier(rule.AcceptanceID) {
				return nil, nil, invalid
			}
			fileFields := fields.Tasks[i].SourceAcceptanceRules[j].FileRule
			// encoding/json accepts case-insensitive struct names. Such an alias
			// is not an absent key and must never hide an explicit conflicting ID.
			for key := range fileFields {
				if key != "acceptance_id" && strings.EqualFold(key, "acceptance_id") {
					return nil, nil, invalid
				}
			}
			value, present := fileFields["acceptance_id"]
			if present {
				var id string
				if common.GetJsonType(value) != "string" || common.Unmarshal(value, &id) != nil || id != rule.AcceptanceID {
					return nil, nil, invalid
				}
				continue
			}
			normalized.Tasks[i].SourceAcceptanceRules[j].FileRule.AcceptanceID = rule.AcceptanceID
			audit.Adjustments = append(audit.Adjustments, teamPlannerSourceAcceptanceIDAdjustment{TaskIndex: i, TaskKey: task.TaskKey, RuleIndex: j, SourceRef: rule.SourceRef, AcceptanceID: rule.AcceptanceID})
		}
	}
	if len(audit.Adjustments) == 0 {
		return &normalized, nil, nil
	}
	if audit.RawPlanDigest, err = TeamJSONDigest(rawPlan); err != nil {
		return nil, nil, err
	}
	normalizedRaw, err := common.Marshal(normalized)
	if err != nil {
		return nil, nil, err
	}
	if audit.NormalizedPlanDigest, err = TeamJSONDigest(normalizedRaw); err != nil {
		return nil, nil, err
	}
	return &normalized, audit, nil
}
