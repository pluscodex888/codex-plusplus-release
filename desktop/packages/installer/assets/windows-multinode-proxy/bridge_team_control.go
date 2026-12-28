package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"google.golang.org/protobuf/encoding/protowire"
	"net/http"
	"regexp"
	"time"
)

const bridgeTeamResultRecoveryCapability = "team-result-recovery/v1"

func bridgeTeamResultRecoveryAction(action string) bool {
	return action == "recovery_capabilities" || action == "run_get" || action == "operation_result"
}

const bridgeTeamContextCapability = "team-context/v1"
const bridgeTeamProjectMetadataCapability = "team-project-metadata/v1"

func bridgeTeamProjectMetadataAction(action string) bool {
	return action == "project_capabilities" || action == "project_list" || action == "project_workspace_bind"
}

const bridgeTeamHandoffACKRecoveryCapability = "team-handoff-ack-recovery/v1"
const bridgeTeamHandoffACKValidationCapability = "team-handoff-ack-validation/v1"
const bridgeTeamControlPayloadLimit = bridgeTeamControlBodyLimit + 137
const bridgeTeamVisualManifestLimit = 64 << 10
const bridgeTeamVisualDisplayLimit = 32768
const bridgeTeamCommandRuntimeRegistrationLimit = 32768

var bridgeTeamID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var bridgeTeamVisualIdempotencyKey = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
var bridgeTeamIntentID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[1-5][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)

// Validate the same eleven wire fields at the credential-owning process boundary.
// JSON/domain authorization remains owned by New API; body bytes are untouched.
func decodeBridgeTeamControl(payload []byte) (string, error) {
	invalid := errors.New("team_control_invalid")
	if len(payload) > bridgeTeamControlPayloadLimit {
		return "", invalid
	}
	var version, after uint64
	var action, project, run, candidate, task, artifact, bridge, receipt string
	var body []byte
	seen := map[protowire.Number]bool{}
	valid := true
	err := consumeProtoFields(payload, func(number protowire.Number, kind protowire.Type, value []byte, integer uint64) {
		expected := protowire.BytesType
		if number == 1 || number == 7 {
			expected = protowire.VarintType
		}
		if number < 1 || number > 11 || kind != expected || seen[number] {
			valid = false
			return
		}
		seen[number] = true
		switch number {
		case 1:
			version = integer
		case 2:
			action = string(value)
		case 3:
			project = string(value)
		case 4:
			run = string(value)
		case 5:
			candidate = string(value)
		case 6:
			body = value
		case 7:
			after = integer
		case 8:
			task = string(value)
		case 9:
			artifact = string(value)
		case 10:
			bridge = string(value)
		case 11:
			receipt = string(value)
		}
	})
	if err != nil || !valid || version != 1 || after > 1<<63-1 || after != 0 && action != "run_events" {
		return "", invalid
	}
	if task != "" && action != "role_bundle_get" && action != "task_budget_recover" {
		return "", invalid
	}
	if artifact != "" && action != "image_artifact_ack" || receipt != "" && action != "context_receipt_read" {
		return "", invalid
	}
	if bridge != "" && action != "session_bridge_read" && action != "session_bridge_ack" && action != "session_bridge_history_import" && action != "session_bridge_history_read" {
		return "", invalid
	}
	if bridge != "" && !bridgeTeamIntentID.MatchString(bridge) {
		return "", invalid
	}
	for _, id := range []string{project, run, task, artifact, receipt} {
		if id != "" && !bridgeTeamID.MatchString(id) {
			return "", invalid
		}
	}
	// Field 5 is a query value only for this fixed lookup action. The gateway
	// owns URL encoding; no raw query or path is accepted at this boundary.
	if candidate != "" && !(action == "visual_decision_lookup" && bridgeTeamVisualIdempotencyKey.MatchString(candidate) || action != "visual_decision_lookup" && bridgeTeamID.MatchString(candidate)) {
		return "", invalid
	}
	switch action {
	case "recovery_capabilities", "project_capabilities":
		valid = project == "" && run == "" && candidate == ""
	case "command_runtime_register":
		// Pre-context transport only; the server owns runtime admission.
		valid = project == "" && run == "" && candidate == "" && len(body) <= bridgeTeamCommandRuntimeRegistrationLimit
	case "operation_start_read":
		// Only this action aliases field 5 to the original operation ID. A
		// start read is a durable fact, never a second execution permission.
		valid = project == "" && run != "" && candidate != ""
	case "visual_decision_submit":
		valid = project == "" && run != "" && candidate != "" && len(body) <= bridgeTeamVisualDisplayLimit
	case "visual_decision_directory":
		// Optional field 5 is the canonical after_decision_id cursor, never a URL.
		valid = project != "" && run == ""
	case "visual_decision_get", "visual_decision_lookup":
		valid = project != "" && run == "" && candidate != ""
	case "visual_decision_revoke", "visual_decision_revoke_context":
		valid = project != "" && run == "" && candidate != "" && len(body) <= bridgeTeamVisualDisplayLimit
	case "visual_display_challenge_create":
		valid = project == "" && run != "" && candidate != "" && len(body) <= bridgeTeamVisualDisplayLimit
	case "visual_display_receipt_record":
		valid = project == "" && run == "" && candidate != "" && len(body) <= bridgeTeamVisualDisplayLimit
	case "visual_design_candidate_register":
		valid = project == "" && run != "" && candidate == "" && len(body) <= bridgeTeamVisualManifestLimit
	case "visual_design_candidate_get", "visual_design_candidate_sources_get":
		valid = project == "" && run != "" && candidate != ""
	case "visual_design_candidates_list":
		// candidate is an optional validated cursor; it is never an authority
		// selector or an additional source of query parameters.
		valid = project == "" && run != ""
	case "context_receipt_read":
		valid = project == "" && run == "" && candidate == "" && task == "" && artifact == "" && bridge == "" && receipt != ""
	case "session_bridge_prepare":
		valid = project == "" && run == "" && candidate == "" && task == "" && artifact == "" && bridge == ""
	case "session_bridge_read", "session_bridge_ack", "session_bridge_history_import", "session_bridge_history_read":
		valid = project == "" && run == "" && candidate == "" && task == "" && artifact == "" && bridge != ""
	case "image_artifact_ack":
		valid = project == "" && run != "" && candidate == "" && task == "" && artifact != ""
	case "role_bundle_get":
		valid = project == "" && run != "" && candidate == "" && task != ""
	case "task_budget_recover":
		valid = project == "" && run != "" && candidate == "" && task != "" && validBridgeTeamTaskBudgetRecoveryBody(body)
	case "project_adopt", "run_start", "evaluation_run_start", "run_lookup":
		valid = project == "" && run == "" && candidate == ""
	case "project_list":
		valid = project == "" && run == "" && candidate == "" && len(body) <= 4096
	case "project_workspace_bind":
		valid = project != "" && run == "" && candidate == "" && len(body) <= 4096
	case "project_context":
		valid = project != "" && run == "" && candidate == ""
	case "handoff_visual_recovery_get", "handoff_visual_recovery_record":
		valid = project == "" && run != "" && candidate != "" && len(body) <= 4096
	case "handoff_ack", "handoff_ack_recover", "handoff_ack_validate":
		valid = project == "" && run != "" && candidate != ""
	case "run_get", "run_events", "run_cancel", "grant_issue", "operation_admit", "operation_begin", "operation_result", "run_reconcile", "role_result":
		valid = project == "" && run != "" && candidate == ""
	default:
		valid = false
	}
	get := action == "project_capabilities" || action == "recovery_capabilities" || action == "handoff_visual_recovery_get" || action == "run_get" || action == "run_events" || action == "role_bundle_get" || action == "operation_start_read" || action == "session_bridge_read" || action == "session_bridge_history_read" || action == "context_receipt_read" || action == "visual_design_candidate_get" || action == "visual_design_candidate_sources_get" || action == "visual_design_candidates_list" || action == "visual_decision_get" || action == "visual_decision_lookup" || action == "visual_decision_directory"
	if !valid || len(body) > bridgeTeamControlBodyLimit || get && len(body) != 0 || !get && len(body) == 0 {
		return "", invalid
	}
	return action, nil
}

func (c *bridgeBusinessClient) ServeTeamControl(parent context.Context, writer http.ResponseWriter, method, path string, payload []byte) error {
	if path == "/_codexpp/team/dispatch" && method == "POST" {
		return c.serveTeamDispatch(parent, writer, payload)
	}
	if path == "/_codexpp/team/read" && method == "POST" {
		return c.serveTeamRead(parent, writer, payload)
	}
	capability := method == "GET" && path == "/_codexpp/team/capabilities" && len(payload) == 0
	if !capability && (method != "POST" || path != "/_codexpp/team/control") {
		return errors.New("team_control_path_invalid")
	}
	action := ""
	var err error
	if !capability {
		action, err = decodeBridgeTeamControl(payload)
		if err != nil {
			return err
		}
	}
	metadata := bridgeTeamProjectMetadataAction(action)
	if !c.config.TeamContextEnabled && !capability && !metadata && !(c.config.TeamResultRecoveryEnabled && bridgeTeamResultRecoveryAction(action)) {
		return errors.New("team_result_recovery_only")
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	connection, err := c.ensureConnection(ctx)
	if err != nil {
		return err
	}
	if !connection.teamContextNegotiated && !connection.teamResultRecoveryNegotiated && !connection.teamProjectMetadataNegotiated {
		return errors.New("team_protocol_not_negotiated")
	}
	if metadata && !connection.teamProjectMetadataNegotiated {
		return errors.New("team_project_metadata_not_negotiated")
	}
	if !capability && !connection.teamContextNegotiated && !(connection.teamResultRecoveryNegotiated && bridgeTeamResultRecoveryAction(action)) && !(metadata && connection.teamProjectMetadataNegotiated) {
		return errors.New("team_result_recovery_only")
	}
	if action == "recovery_capabilities" && !connection.teamResultRecoveryNegotiated {
		return errors.New("team_result_recovery_not_negotiated")
	}
	if action == "handoff_ack_recover" && !connection.teamHandoffACKRecoveryNegotiated {
		return errors.New("team_handoff_ack_recovery_not_negotiated")
	}
	if action == "handoff_ack_validate" && !connection.teamHandoffACKValidationNegotiated {
		return errors.New("team_handoff_ack_validation_not_negotiated")
	}
	if action == "task_budget_recover" && !connection.teamTaskBudgetRecoveryNegotiated {
		return errors.New("team_task_budget_recovery_not_negotiated")
	}
	if capability {
		writer.Header().Set("Content-Type", "application/json")
		capabilities := []string{}
		if connection.teamProjectMetadataNegotiated {
			capabilities = append(capabilities, bridgeTeamProjectMetadataCapability)
		}
		if connection.teamContextNegotiated {
			capabilities = append(capabilities, bridgeTeamContextCapability)
		}
		if connection.teamResultRecoveryNegotiated {
			capabilities = append(capabilities, bridgeTeamResultRecoveryCapability)
		}
		if c.config.TeamDispatchEnabled && connection.teamDispatchNegotiated {
			capabilities = append(capabilities, bridgeTeamDispatchCapability)
		}
		if connection.teamHandoffACKRecoveryNegotiated {
			capabilities = append(capabilities, bridgeTeamHandoffACKRecoveryCapability)
		}
		if connection.teamHandoffACKValidationNegotiated {
			capabilities = append(capabilities, bridgeTeamHandoffACKValidationCapability)
		}
		if connection.teamTaskBudgetRecoveryNegotiated {
			capabilities = append(capabilities, bridgeTeamTaskBudgetRecoveryCapability)
		}
		body, marshalErr := json.Marshal(struct {
			Capabilities []string `json:"capabilities"`
		}{capabilities})
		if marshalErr != nil {
			return marshalErr
		}
		_, err = writer.Write(body)
		return err
	}
	slots := connection.teamControlSlots
	if action == "run_cancel" {
		slots = connection.teamStopSlots
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		return errors.New("team_control_busy")
	}
	// The worker owns transport IDs; durable business IDs are in the opaque body.
	id, err := bridgeUUID()
	if err != nil {
		return err
	}
	pending := connection.register(id)
	defer connection.unregister(id)
	if err = connection.sendContext(ctx, id, bridgeMethodTeamControl, payload, false); err != nil {
		return err
	}
	err = serveBridgeTeamControlResponse(ctx, writer, pending.channel)
	if ctx.Err() != nil {
		// This cancels only the HTTP observer on the same socket. Never reconnect or
		// replay a POST when delivery or operation outcome is unknown.
		cancelID, _ := bridgeUUID()
		cancelCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = connection.sendContext(cancelCtx, cancelID, bridgeMethodTeamControlCancel, appendProtoString(nil, 1, id), false)
	}
	return err
}

func serveBridgeTeamControlResponse(ctx context.Context, writer http.ResponseWriter, incoming <-chan bridgeIncoming, readOnly ...bool) error {
	expectedMethod, limit := uint64(bridgeMethodTeamControl), bridgeTeamControlBodyLimit
	if len(readOnly) > 0 && readOnly[0] {
		expectedMethod, limit = bridgeMethodTeamRead, 1<<20
	}
	return serveBridgeTeamJSONResponse(ctx, writer, incoming, expectedMethod, limit)
}

func serveBridgeTeamJSONResponse(ctx context.Context, writer http.ResponseWriter, incoming <-chan bridgeIncoming, expectedMethod uint64, limit int) error {
	var chunks [][]byte
	size, status := 0, 0
	defer func() {
		for _, chunk := range chunks {
			clearBytes(chunk)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case item, ok := <-incoming:
			if !ok {
				return errors.New("team_connection_closed")
			}
			if item.err != nil {
				return item.err
			}
			if item.method != expectedMethod {
				clearBytes(item.plain)
				return errors.New("team_control_response_invalid")
			}
			event, err := decodeStreamEvent(item.plain)
			clearBytes(item.plain)
			if err != nil || event.EventType != "json" || event.UpstreamStatus < 100 || event.UpstreamStatus > 599 || status != 0 && status != event.UpstreamStatus {
				return errors.New("team_control_response_invalid")
			}
			status = event.UpstreamStatus
			size += len(event.Data)
			if size > limit {
				clearBytes(event.Data)
				return errors.New("team_control_response_too_large")
			}
			chunks = append(chunks, event.Data)
			if item.final {
				body := bytes.Join(chunks, nil)
				defer clearBytes(body)
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("Cache-Control", "no-store")
				writer.WriteHeader(status)
				_, err = writer.Write(body)
				return err
			}
		}
	}
}
