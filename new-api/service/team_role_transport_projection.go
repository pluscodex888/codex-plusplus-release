package service

import (
	"context"
	"encoding/json"
	"regexp"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var roleTransportTurnID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

// This receives the actual server-built body before its new budget frame.
// Comparison uses the stored old server-built request, never a guessed client
// body. Only the verified native turn metadata changes; history/tools/contract
// remain exact. Subsequent ordinary tool-result rounds keep existing admission.
func (s TeamRunService) bindRoleTransportRecoveryRequest(ctx context.Context, a *TeamRoleRelayAuthorization) error {
	r := a.TransportRecovery
	if r == nil {
		return nil
	}
	if r.BundleDigest != a.Bundle.Digest {
		return roleTransportProjectionDenied("bundle_changed")
	}
	if err := validateRoleDeliveredRejectionFirstRequest(s.DB.WithContext(ctx), *r, a); err != nil {
		return err
	}
	var body map[string]json.RawMessage
	if common.Unmarshal(a.Request, &body) != nil {
		return roleTransportProjectionDenied("request_json_invalid")
	}
	if r.FirstModelStepID == "" {
		if a.Metadata.ModelStepIdempotencyKey != r.NewRequestKey || a.clientCanonicalDigest != r.NewClientCanonicalDigest {
			return roleTransportProjectionDenied("activation_request_changed")
		}
		if r.PreReservationRejection {
			// There is intentionally no old server-built step body. The trusted
			// reconciliation and client history CAS authorize the exact new body
			// bound at activation; the frozen bundle still owns tools and scope.
			if r.OriginalModelStepID != "" || r.OriginalClaimID != "" || !teamSHA256Digest(r.NewClientCanonicalDigest) {
				return roleTransportRecoveryDenied()
			}
			if err := requireTeamPreReservationUnconsumed(s.DB.WithContext(ctx), r.RunID, r.TaskID, r.OriginalGrantID, r.OriginalRequestKey); err != nil {
				return err
			}
		} else {
			var old model.TeamModelStep
			if s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND task_id = ?", r.OriginalModelStepID, r.RunID, r.TaskID).First(&old).Error != nil || old.State != "failed" || old.ActualQuota != 0 || old.ReservedQuota != 0 {
				return roleTransportRecoveryDenied()
			}
			var saved map[string]json.RawMessage
			var instructions string
			if common.ValidateJSONNoDuplicateObjectKeys([]byte(old.RequestJSON)) != nil || common.Unmarshal([]byte(old.RequestJSON), &saved) != nil || common.Unmarshal(saved["instructions"], &instructions) != nil {
				return roleTransportRecoveryDenied()
			}
			digest, err := TeamJSONDigest([]byte(old.RequestJSON))
			if err != nil || digest != old.RequestDigest {
				return roleTransportRecoveryDenied()
			}
			budget, originalInstructions, err := splitTeamRoleRequestBudget(instructions)
			if err != nil || budget == nil || budget.RunID != r.RunID || budget.TaskID != r.TaskID || budget.RequestKey != r.OriginalRequestKey || budget.TaskStartedModelSteps+1 != r.TaskStartedModelSteps {
				return roleTransportProjectionDenied("old_budget_binding_changed")
			}
			if r.VerifiedFailure {
				originalInstructions, err = stripVerifiedFailurePreviousLease(s.DB.WithContext(ctx), old, originalInstructions)
				if err != nil {
					return roleTransportProjectionDenied("old_recovery_suffix_changed")
				}
			}
			saved["instructions"], err = common.Marshal(originalInstructions)
			if err != nil {
				return err
			}
			leftMetadata, rightMetadata, err := normalizeRoleTransportTurnMetadata(saved["client_metadata"], body["client_metadata"], *r)
			if err != nil {
				return roleTransportProjectionDenied("turn_metadata_changed")
			}
			// Work on separate decoded maps. Never overwrite the actual new request.
			var compared map[string]json.RawMessage
			if common.Unmarshal(a.Request, &compared) != nil {
				return roleTransportRecoveryDenied()
			}
			saved["client_metadata"], compared["client_metadata"] = leftMetadata, rightMetadata
			compared["input"], err = normalizeRoleTransportEnvironment(saved["input"], compared["input"], *r)
			if err != nil {
				return roleTransportProjectionDenied("history_environment_changed")
			}
			left, err := common.Marshal(saved)
			if err != nil {
				return err
			}
			right, err := common.Marshal(compared)
			if err != nil {
				return err
			}
			ld, le := TeamJSONDigest(left)
			rd, re := TeamJSONDigest(right)
			if le != nil || re != nil || ld != rd {
				for _, key := range []string{"instructions", "input", "tools", "client_metadata", "model", "reasoning", "text"} {
					oldDigest, oldErr := TeamJSONDigest(saved[key])
					newDigest, newErr := TeamJSONDigest(compared[key])
					if (oldErr == nil) != (newErr == nil) || oldDigest != newDigest {
						return roleTransportProjectionDenied("frozen_" + key + "_changed")
					}
				}
				return roleTransportProjectionDenied("frozen_request_changed")
			}
		}
	}
	var instructions string
	if common.Unmarshal(body["instructions"], &instructions) != nil {
		return roleTransportRecoveryDenied()
	}
	suffix, err := roleTransportRecoveryInstructionSuffix(*r)
	if err != nil {
		return err
	}
	body["instructions"], err = common.Marshal(instructions + suffix)
	if err != nil {
		return err
	}
	a.Request, err = common.Marshal(body)
	return err
}

// Stable reason codes expose the failed boundary without request contents,
// credentials, or a broader retry permission.
func roleTransportProjectionDenied(reason string) error {
	return teamProtocolError("team_role_transport_recovery_denied", 409, "role continuation request projection rejected: "+reason)
}

// The exact suffix is server-owned. Recovery comparison may replace this
// verified lease frame without dropping any task instruction or model history.
func roleTransportRecoveryInstructionSuffix(r model.TeamRoleTransportRecovery) (string, error) {
	leaseSchema := dto.TeamRoleTransportRecoverySchema
	continuation := "Server-authorized continuation after a verified local rejection: "
	if r.VerifiedFailure {
		leaseSchema = dto.TeamRoleVerifiedFailureRecoverySchema
		continuation = "Server-authorized new attempt after the previous sent request failed and its refund was verified. Preserve the previous failure and cumulative budget: "
	}
	if r.PreReservationRejection {
		leaseSchema = dto.TeamRolePreReservationRecoverySchema
		continuation = "Server-authorized continuation after a verified rejection before reservation. No prior model step was created for this request: "
	}
	if r.CompletedResponseJSON != "" {
		leaseSchema = dto.TeamRoleCompletedResponseRecoverySchema
		continuation = "Server-authorized continuation after local delivery of an already completed model response. Do not request that completed response again; continue with subsequent tool results under the same original task and cumulative budget: "
	}
	if r.DeliveredRejectionJSON != "" {
		leaseSchema = dto.TeamRoleDeliveredRejectionRecoverySchema
		continuation = "Server-authorized continuation after an already delivered completed response and a preserved local tool-parameter rejection before admission. Keep the original call and its real denial in history; correct the arguments through a new model turn under the same task and cumulative budget. Never redeliver the completed response or replay the denied call: "
	}
	lease, err := common.Marshal(map[string]any{"schema": leaseSchema, "recovery_id": r.ID, "original_failed_step_id": r.OriginalModelStepID, "deadline_unix": r.Deadline, "run_started_model_steps_at_recovery": r.RunStartedModelSteps, "task_started_model_steps_at_recovery": r.TaskStartedModelSteps})
	if err != nil {
		return "", err
	}
	return "\n\n" + continuation + string(lease) + ". The old frozen deadline is a historical fact; this separately authorized successor has the explicit deadline above. Preserve the original task, tools, paths, acceptance, already executed operations and accumulated budget. This is a continuation, not task completion or permission to replay tools.", nil
}

var roleTransportEnvironmentText = regexp.MustCompile(`^<environment_context>\n  <current_date>([0-9]{4}-[0-9]{2}-[0-9]{2})</current_date>\n  <timezone>([A-Za-z0-9_+/-]+)</timezone>\n</environment_context>$`)
var roleTransportEnvironmentID = regexp.MustCompile(`^msg_[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func roleTransportEnvironmentItem(raw json.RawMessage) (id, date, zone string, ok bool) {
	var item map[string]json.RawMessage
	var kind, role string
	var content []map[string]json.RawMessage
	if common.Unmarshal(raw, &item) != nil || len(item) != 4 || common.Unmarshal(item["type"], &kind) != nil || kind != "message" || common.Unmarshal(item["role"], &role) != nil || role != "user" || common.Unmarshal(item["id"], &id) != nil || !roleTransportEnvironmentID.MatchString(id) || common.Unmarshal(item["content"], &content) != nil || len(content) != 1 || len(content[0]) != 2 {
		return "", "", "", false
	}
	var text string
	if common.Unmarshal(content[0]["type"], &kind) != nil || kind != "input_text" || common.Unmarshal(content[0]["text"], &text) != nil {
		return "", "", "", false
	}
	matches := roleTransportEnvironmentText.FindStringSubmatch(text)
	if len(matches) != 3 {
		return "", "", "", false
	}
	return id, matches[1], matches[2], true
}

// The native CLI can append exactly one date/timezone item on a cold resume
// across midnight. PC separately verifies its native turn provenance. This
// server comparison admits only that exact shape, preserving every old input,
// tool, timezone and the real appended message in the request sent upstream.
func normalizeRoleTransportEnvironment(previous, current json.RawMessage, recovery model.TeamRoleTransportRecovery) (json.RawMessage, error) {
	var oldItems, newItems []json.RawMessage
	if common.Unmarshal(previous, &oldItems) != nil || common.Unmarshal(current, &newItems) != nil {
		return nil, roleTransportRecoveryDenied()
	}
	if len(oldItems) == len(newItems) {
		return current, nil // The outer canonical comparison still checks all items.
	}
	if len(newItems) != len(oldItems)+1 {
		return nil, roleTransportRecoveryDenied()
	}
	id, date, zone, ok := roleTransportEnvironmentItem(newItems[len(oldItems)])
	if !ok {
		return nil, roleTransportRecoveryDenied()
	}
	var oldDate, oldZone string
	for _, item := range oldItems {
		var fields map[string]json.RawMessage
		var oldID string
		if common.Unmarshal(item, &fields) == nil && common.Unmarshal(fields["id"], &oldID) == nil && oldID == id {
			return nil, roleTransportRecoveryDenied()
		}
		if _, d, z, valid := roleTransportEnvironmentItem(item); valid {
			oldDate, oldZone = d, z
		}
	}
	location, err := time.LoadLocation(zone)
	if err != nil || oldDate == "" || zone != oldZone || date <= oldDate || recovery.CreatedAt <= 0 {
		return nil, roleTransportRecoveryDenied()
	}
	earliest := recovery.CreatedAt
	if recovery.EnvironmentEarliestAt > 0 {
		earliest = recovery.EnvironmentEarliestAt
	}
	parsed, err := time.ParseInLocation("2006-01-02", date, location)
	if err != nil || parsed.Format("2006-01-02") != date ||
		(date != time.Unix(earliest, 0).In(location).Format("2006-01-02") && date != time.Now().In(location).Format("2006-01-02")) {
		return nil, roleTransportRecoveryDenied()
	}
	return common.Marshal(newItems[:len(oldItems)])
}

func normalizeRoleTransportTurnMetadata(oldRaw, newRaw json.RawMessage, row model.TeamRoleTransportRecovery) (json.RawMessage, json.RawMessage, error) {
	var old, next map[string]json.RawMessage
	if common.Unmarshal(oldRaw, &old) != nil || common.Unmarshal(newRaw, &next) != nil || old == nil || next == nil {
		return nil, nil, roleTransportRecoveryDenied()
	}
	var oldTurn, nextTurn string
	for index, metadata := range []map[string]json.RawMessage{old, next} {
		var turn, root, thread, session, encoded string
		if common.Unmarshal(metadata["turn_id"], &turn) != nil || common.Unmarshal(metadata["root_turn_id"], &root) != nil || common.Unmarshal(metadata["thread_id"], &thread) != nil || common.Unmarshal(metadata["session_id"], &session) != nil || common.Unmarshal(metadata["x-codex-turn-metadata"], &encoded) != nil || !roleTransportTurnID.MatchString(turn) || root != turn || thread != row.NativeThreadID || session != row.NativeThreadID || common.ValidateJSONNoDuplicateObjectKeys([]byte(encoded)) != nil {
			return nil, nil, roleTransportRecoveryDenied()
		}
		var nested map[string]json.RawMessage
		if common.Unmarshal([]byte(encoded), &nested) != nil || nested == nil {
			return nil, nil, roleTransportRecoveryDenied()
		}
		for name, expected := range map[string]string{"turn_id": turn, "root_turn_id": root, "thread_id": thread, "session_id": session} {
			var actual string
			if common.Unmarshal(nested[name], &actual) != nil || actual != expected {
				return nil, nil, roleTransportRecoveryDenied()
			}
		}
		var started int64
		if common.Unmarshal(nested["turn_started_at_unix_ms"], &started) != nil || started <= 0 || index == 1 && (started < row.CreatedAt*1000 || started > row.Deadline*1000 || started > time.Now().UnixMilli()+5000) {
			return nil, nil, roleTransportRecoveryDenied()
		}
		if index == 0 {
			oldTurn = turn
		} else {
			nextTurn = turn
		}
		delete(metadata, "turn_id")
		delete(metadata, "root_turn_id")
		delete(nested, "turn_id")
		delete(nested, "root_turn_id")
		delete(nested, "turn_started_at_unix_ms")
		normalized, err := common.Marshal(nested)
		if err != nil {
			return nil, nil, err
		}
		metadata["x-codex-turn-metadata"], err = common.Marshal(string(normalized))
		if err != nil {
			return nil, nil, err
		}
	}
	if nextTurn == oldTurn {
		return nil, nil, roleTransportRecoveryDenied()
	}
	left, err := common.Marshal(old)
	if err != nil {
		return nil, nil, err
	}
	right, err := common.Marshal(next)
	return left, right, err
}

// Heartbeats may read the same finite lease. They never extend its deadline or
// reinterpret the old bundle's expired deadline as a new authority.
func (s TeamRunService) renewRoleTransportRecovery(ctx context.Context, owner TeamOwner, original model.TeamGrant, token, clientID string) (*dto.TeamExecutionGrant, error) {
	prepared, err := s.ReadRoleBundle(ctx, owner, original.RunID, original.TaskID)
	if err != nil {
		return nil, err
	}
	var result *dto.TeamExecutionGrant
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant, run, task, err := validateTeamGrantModeTx(tx, owner, original.ID, token, clientID, true)
		if err != nil {
			return err
		}
		row, err := readTeamRoleTransportRecoveryTx(tx, *grant, *run, *task, true)
		if err != nil {
			return err
		}
		if row == nil || row.BundleDigest != prepared.Bundle.Digest {
			return roleTransportRecoveryDenied()
		}
		if err = prepared.ValidateLocked(tx, *run, *task); err != nil {
			return err
		}
		result = roleTransportRecoveryGrant(*run, *task, prepared.Bundle, *grant, *row, token)
		return nil
	})
	return result, err
}
