package service

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"testing"
)

func TestTeamCommittedHistorySupplement(t *testing.T) {
	for _, mode := range []string{"accepted", "unknown_item", "changed_old_item", "reordered_old_items", "foreign_run", "uncommitted_source", "changed_response", "duplicate_insert", "ordinary_role_handoff"} {
		t.Run(mode, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			require.NoError(t, err)
			sql, err := db.DB()
			require.NoError(t, err)
			defer sql.Close()
			require.NoError(t, db.AutoMigrate(&model.TeamRoleSubmission{}, &model.TeamHandoffCandidate{}, &model.TeamModelStep{}))
			input := `{"type":"message","id":"input","role":"user","content":"report"}`
			output := `{"type":"message","id":"saved","role":"assistant","content":"original report"}`
			request := `{"input":[` + input + `]}`
			response := `{"output":[` + output + `]}`
			rd, e := TeamJSONDigest([]byte(request))
			require.NoError(t, e)
			od, e := TeamJSONDigest([]byte(response))
			require.NoError(t, e)
			step := model.TeamModelStep{ID: "step", RunID: "run", TaskID: "task", State: "completed", RequestJSON: model.TeamDocument(request), RequestDigest: rd, ResponseJSON: model.TeamDocument(response), ResponseDigest: od}
			source := model.TeamHandoffCandidate{ID: "source", RunID: "run", TaskID: "task", Kind: "role_result", State: "accepted", CommittedReceiptID: "receipt"}
			submission := model.TeamRoleSubmission{ID: "submission", RunID: "run", TaskID: "task", ModelStepID: "step", CandidateID: "source", State: "accepted"}
			before := dto.TeamContextEnvelope{History: dto.TeamContextHistory{Items: []json.RawMessage{json.RawMessage(`{"id":"old1"}`), json.RawMessage(`{"id":"old2"}`)}}}
			after := before
			after.History.Items = []json.RawMessage{before.History.Items[0], json.RawMessage(input), json.RawMessage(output), before.History.Items[1]}
			candidate := model.TeamHandoffCandidate{RunID: "run", Kind: "project_result"}
			switch mode {
			case "unknown_item":
				after.History.Items[1] = json.RawMessage(`{"id":"forged"}`)
			case "changed_old_item":
				after.History.Items[0] = json.RawMessage(`{"id":"changed"}`)
			case "reordered_old_items":
				after.History.Items[0], after.History.Items[3] = after.History.Items[3], after.History.Items[0]
			case "foreign_run":
				submission.RunID = "foreign"
			case "uncommitted_source":
				source.State = "proposed"
			case "changed_response":
				step.ResponseDigest = "bad"
			case "duplicate_insert":
				after.History.Items = append(after.History.Items, json.RawMessage(output))
			case "ordinary_role_handoff":
				candidate.Kind = "role_result"
			}
			require.NoError(t, db.Create(&step).Error)
			require.NoError(t, db.Create(&source).Error)
			require.NoError(t, db.Create(&submission).Error)
			supplemented, e := validateTeamHandoffHistorySupplement(db, candidate, before, after)
			if mode == "accepted" {
				require.NoError(t, e)
				require.True(t, supplemented)
			} else {
				require.Error(t, e)
			}
		})
	}
}
