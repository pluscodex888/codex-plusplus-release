package service

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Only a final project handoff may fill an earlier omitted, already committed
// role response. No old item can disappear, change or move relative to another.
func validateTeamHandoffHistorySupplement(tx *gorm.DB, candidate model.TeamHandoffCandidate, original, envelope dto.TeamContextEnvelope) (bool, error) {
	before, after := original.History.Items, envelope.History.Items
	expected := make([]string, len(before))
	actual := make([]string, len(after))
	denied := teamProtocolError("team_history_incomplete", 409, "history supplement is not backed by a committed role result")
	for i, v := range before {
		d, e := TeamJSONDigest(v)
		if e != nil {
			return false, e
		}
		expected[i] = d
	}
	for i, v := range after {
		d, e := TeamJSONDigest(v)
		if e != nil {
			return false, e
		}
		actual[i] = d
	}
	prefix := len(actual) >= len(expected)
	for i := 0; prefix && i < len(expected); i++ {
		prefix = actual[i] == expected[i]
	}
	if prefix {
		return false, nil
	}
	if candidate.Kind != "project_result" {
		return false, denied
	}
	cursor := 0
	inserted := []string{}
	for _, d := range actual {
		if cursor < len(expected) && expected[cursor] == d {
			cursor++
		} else {
			inserted = append(inserted, d)
		}
	}
	if cursor != len(expected) || len(inserted) == 0 {
		return false, denied
	}
	var submissions []model.TeamRoleSubmission
	if err := tx.Where("run_id = ? AND state IN ?", candidate.RunID, []string{"accepted", "locally_committed"}).Find(&submissions).Error; err != nil {
		return false, err
	}
	allowed := map[string]bool{}
	for _, s := range submissions {
		var committed model.TeamHandoffCandidate
		if tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ? AND kind = ?", s.CandidateID, candidate.RunID, s.TaskID, "accepted", "role_result").First(&committed).Error != nil {
			continue
		}
		if committed.CommittedReceiptID == "" {
			continue
		}
		var step model.TeamModelStep
		if tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", s.ModelStepID, candidate.RunID, s.TaskID, "completed").First(&step).Error != nil {
			continue
		}
		responseDigest, e := TeamJSONDigest([]byte(step.ResponseJSON))
		if e != nil || responseDigest != step.ResponseDigest {
			return false, denied
		}
		requestDigest, e := TeamJSONDigest([]byte(step.RequestJSON))
		if e != nil || requestDigest != step.RequestDigest {
			return false, denied
		}
		var response struct {
			Output []json.RawMessage `json:"output"`
		}
		var request struct {
			Input json.RawMessage `json:"input"`
		}
		if common.Unmarshal([]byte(step.ResponseJSON), &response) != nil || common.Unmarshal([]byte(step.RequestJSON), &request) != nil {
			return false, denied
		}
		items := response.Output
		if common.GetJsonType(request.Input) == "array" {
			var input []json.RawMessage
			if common.Unmarshal(request.Input, &input) != nil {
				return false, denied
			}
			items = append(items, input...)
		}
		for _, item := range items {
			d, e := TeamJSONDigest(item)
			if e != nil {
				return false, e
			}
			allowed[d] = true
		}
	}
	seen := map[string]bool{}
	for _, d := range inserted {
		if !allowed[d] || seen[d] {
			return false, denied
		}
		seen[d] = true
	}
	return true, nil
}
