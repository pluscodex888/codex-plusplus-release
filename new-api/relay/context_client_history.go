package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const clientHistoryAdmissionKey = "context_client_history_admission_v5"
const clientHistoryInputMaxBytes = 16 << 20

// This state belongs to one authenticated request, including its second
// controller preparation and route attempts. It never contains a server mirror.
// An error is sticky because the controller intentionally ignores admission
// errors; the expansion/destination boundary must still reject that request.
type clientHistoryAdmission struct {
	ownerID   int
	sessionID string
	epoch     int64
	original  string
	delivery  string
	wire      map[string]struct{}
	view      contextcompact.ClientHistoryView
	input     json.RawMessage
	bootstrap bool
	optional  bool // plaintext preparation, never a carried encrypted packet
	err       error
}

func clientHistoryInput(request dto.Request) json.RawMessage {
	switch value := request.(type) {
	case *dto.OpenAIResponsesRequest:
		if value != nil {
			return value.Input
		}
	case *dto.OpenAIResponsesCompactionRequest:
		if value != nil {
			return value.Input
		}
	}
	return nil
}

// Inspect JSON tokens, including duplicate keys, before any legacy tolerant
// decoder can discard a malformed v5 item. A literal mention in ordinary text
// is not a packet. This detects only a field/value pair, granting no authority.
func containsClientHistoryPacket(input []byte) bool {
	var items []json.RawMessage
	if common.Unmarshal(input, &items) != nil {
		return false
	}
	for _, item := range items {
		found := false
		gjson.ParseBytes(item).ForEach(func(key, value gjson.Result) bool {
			found = key.String() == "encrypted_content" && value.Type == gjson.String && strings.HasPrefix(value.String(), "aiot-compact-v5:")
			return !found
		})
		if found {
			return true
		}
	}
	return false
}

func clientHistoryState(c *gin.Context) *clientHistoryAdmission {
	if c == nil {
		return nil
	}
	value, _ := c.Get(clientHistoryAdmissionKey)
	state, _ := value.(*clientHistoryAdmission)
	return state
}

// Gin copies key values shallowly. Private rounds consume a newly frozen
// payload, not the parent's body, recovery callbacks or source permissions.
// Delete only the copied keys; never discard a shared parent collector. The
// independently installed dispatch tracker, billing and observer stay intact.
func clearPrivateHistoryContext(child *gin.Context) {
	service.ClearPoolImageDelegation(child)
	delete(child.Keys, service.PoolClientNativeCompactRequestKey)
	delete(child.Keys, clientInlineHostKey)
	service.ClearClientHistoryDispatchGuard(child)
	service.ClearClientHistoryNativeCredentials(child)
	service.ClearClientHistoryPoolNative(child)
	service.ClearClientCommonOnlyAdmission(child)
	for _, key := range []string{clientHistoryAdmissionKey, clientHistoryRecoveredKey, discardedClientHistoryKey, contextSummaryAdmissionKey,
		clientCommonOnlyIntentKey,
		contextSummaryV2SelectionKey, contextSummaryDurableKey, contextSummaryCheckpointBindingKey,
		contextSummaryReuseKey, contextSummaryRequestLineageKey, contextSummaryOrdinaryChannelKey,
		contextCompactionOriginalPrefix, contextSummaryWireInputKey, nativeReadableProofKey,
		nativePortableContextKey, nativeGapContextKey, nativeEnvelopeReadableKey, nativeEnvelopeStreamKey, service.NativeHistoryRejectionExpectationKey,
		"codexpp_history_projection"} {
		delete(child.Keys, key)
	}
}

func clientHistoryInputDigest(input []byte) (string, []contextcompact.Object, error) {
	if len(input) == 0 || len(input) > clientHistoryInputMaxBytes {
		return "", nil, contextcompact.ErrClientCycleConflict
	}
	var items []contextcompact.Object
	if common.DecodeJsonStrict(input, &items) != nil || len(items) == 0 || len(items) > 32768 {
		return "", nil, contextcompact.ErrClientCycleConflict
	}
	canonical, err := common.Marshal(items)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), items, nil
}

func prepareClientHistoryAdmission(c *gin.Context, request dto.Request, ownerID int) (bool, error) {
	input := clientHistoryInput(request)
	if discardedClientHistoryState(c) != nil || clientHistoryState(c) != nil || containsClientHistoryPacket(input) {
		return admitClientHistoryInput(c, ownerID, input)
	}
	// Keep legacy admission unless the client explicitly negotiates durable
	// v5 sidecar delivery, which supersedes its older v2 compatibility hint.
	// A real carried v5 packet above always retains its strict v5 validation.
	if c != nil && c.GetHeader(contextSummaryAcceptHeader) == contextsummary.SchemaVersion && !clientHistoryDetachedCommon(c) {
		return false, nil
	}
	explicit, inline := clientHistoryExplicitRequest(request), clientHistoryInlineRequest(request)
	if c == nil || c.Request == nil || c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) ||
		ownerID <= 0 || contextSummarySessionID(c) == "" || (!explicit && !inline) {
		return false, nil
	}
	// Legacy opaque checkpoints have their separate migration path. They cannot
	// be promoted into complete readable history by this new writer.
	var rawItems []json.RawMessage
	if common.Unmarshal(input, &rawItems) == nil {
		for _, raw := range rawItems {
			if gjson.GetBytes(raw, "type").String() == "compaction" {
				return false, nil
			}
		}
	}
	// Plaintext GPT already has a working native compaction endpoint. Optional
	// client-packet metadata must not become a new prerequisite for that call.
	// Carried encrypted packets take the strict admission path above instead.
	name := ""
	switch value := request.(type) {
	case *dto.OpenAIResponsesRequest:
		name = value.Model
	case *dto.OpenAIResponsesCompactionRequest:
		name = value.Model
	}
	if mapped, mapErr := contextcompact.ResolveModel(name, common.GetContextKeyString(c, constant.ContextKeyChannelModelMapping)); mapErr == nil {
		name = mapped
	}
	nativePlaintext := explicit && gptNativePrimaryEnabled() && gptNativeModel(name)
	state := &clientHistoryAdmission{ownerID: ownerID, sessionID: contextSummarySessionID(c), bootstrap: true, optional: inline && !explicit || nativePlaintext}
	c.Set(clientHistoryAdmissionKey, state)
	fail := func(err error) (bool, error) {
		if state.optional {
			// An ordinary plaintext request needs no packet to proceed. Failure
			// to prepare this optional future packet cannot reject that input.
			delete(c.Keys, clientHistoryAdmissionKey)
			return false, nil
		}
		state.err = err
		return true, err
	}
	digest, items, err := clientHistoryInputDigest(input)
	if err != nil {
		return fail(err)
	}
	scope := model.ContextSummaryScope{OwnerUserID: ownerID, SessionID: state.sessionID}
	metadata, err := model.NewClientHistoryMetadataStore(model.DB, nil).GetOrCreate(c.Request.Context(), scope)
	if err != nil {
		return fail(err)
	}
	if metadata.Revoked {
		return fail(model.ErrClientHistoryMetadataRevoked)
	}
	packetScope := contextcompact.ClientHistoryScope{SessionSHA256: model.PoolStageDigest([]byte(state.sessionID)), Branch: contextSummaryBranch, Epoch: metadata.Epoch}
	view, err := readCurrentClientHistory(c, contextcompact.Codec{}, ownerID, packetScope, items, input)
	if err != nil {
		return fail(err)
	}
	state.view, state.epoch, state.original = view, metadata.Epoch, digest
	state.input = append([]byte(nil), input...)
	return true, nil
}

// This recognizes a requested protocol, not support by a destination. Actual
// inline capture still requires the authenticated final physical route.
func clientHistoryInlineRequest(request dto.Request) bool {
	response, ok := request.(*dto.OpenAIResponsesRequest)
	if !ok || response == nil {
		return false
	}
	var controls []map[string]json.RawMessage
	if common.DecodeJsonStrict(response.ContextManagement, &controls) != nil || len(controls) != 1 {
		return false
	}
	var kind string
	return common.Unmarshal(controls[0]["type"], &kind) == nil && kind == "compaction"
}

func clientHistoryExplicitRequest(request dto.Request) bool {
	if req, ok := request.(*dto.OpenAIResponsesCompactionRequest); ok {
		return req != nil
	}
	var items []struct {
		Type string `json:"type"`
	}
	if common.Unmarshal(clientHistoryInput(request), &items) != nil {
		return false
	}
	for _, item := range items {
		if item.Type == "compaction_trigger" {
			return true
		}
	}
	return false
}

func admitClientHistoryInput(c *gin.Context, ownerID int, input []byte, allowWire ...bool) (bool, error) {
	if discardedClientHistoryState(c) != nil {
		return true, validateDiscardedClientHistory(c, ownerID, input, allowWire...)
	}
	state := clientHistoryState(c)
	if state == nil && !containsClientHistoryPacket(input) {
		return false, nil
	}
	if c == nil {
		return true, contextcompact.ErrClientCycleConflict
	}
	if state == nil {
		state = &clientHistoryAdmission{ownerID: ownerID, sessionID: contextSummarySessionID(c)}
		c.Set(clientHistoryAdmissionKey, state)
	}
	fail := func(err error) (bool, error) {
		if discardMissingClientHistory(c, ownerID, input, err) {
			return true, nil
		}
		if state.optional && !containsClientHistoryPacket(input) {
			// Lost authority cancels only optional plaintext packet creation.
			// A carried v5 never uses this bypass and still requires its scope.
			delete(c.Keys, clientHistoryAdmissionKey)
			return false, nil
		}
		state.err = err
		return true, err
	}
	if state.err != nil {
		return true, state.err
	}
	if c.Request == nil || ownerID <= 0 || ownerID != state.ownerID || state.sessionID == "" || contextSummarySessionID(c) != state.sessionID {
		return fail(contextcompact.ErrClientCycleConflict)
	}
	digest, items, err := clientHistoryInputDigest(input)
	if err != nil {
		return fail(err)
	}
	_, boundWire := state.wire[digest]
	if state.original != "" && digest != state.original && digest != state.delivery && !(len(allowWire) == 1 && allowWire[0] && boundWire) {
		return fail(contextcompact.ErrClientCycleConflict)
	}
	// Read-only metadata is authorization, not history. Missing metadata is not
	// permission to recreate epoch one from a carried packet, even after expiry.
	scope := model.ContextSummaryScope{OwnerUserID: ownerID, SessionID: state.sessionID}
	metadata, err := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), scope)
	if err != nil {
		// The first admission already authenticated this exact immutable input
		// and populated state.view. A second controller pass must not turn a
		// transient server-side metadata mirror outage into a history failure;
		// the client packet remains the source of truth for this request. Known
		// authorization outcomes (missing, revoked, epoch/conflict, malformed)
		// stay strict and still invalidate the packet.
		if clientHistoryCanReuseAuthorizedView(state, digest, c.Request.Context(), err) {
			return true, nil
		}
		return fail(err)
	}
	if metadata == nil || metadata.OwnerUserID != ownerID || metadata.SessionID != state.sessionID || metadata.Revoked || metadata.Epoch <= 0 || (state.epoch != 0 && state.epoch != metadata.Epoch) {
		return fail(contextcompact.ErrClientCycleConflict)
	}
	if state.original != "" {
		return true, nil
	}
	key, err := model.LoadContextCompactionKey(c.Request.Context())
	if err != nil {
		return fail(err)
	}
	sessionHash := sha256.Sum256([]byte(state.sessionID))
	packetScope := contextcompact.ClientHistoryScope{SessionSHA256: hex.EncodeToString(sessionHash[:]), Branch: contextSummaryBranch, Epoch: metadata.Epoch}
	view, err := readCurrentClientHistory(c, contextcompact.Codec{Key: key}, ownerID, packetScope, items, input)
	if err != nil {
		return fail(err)
	}
	if !view.HasCheckpoint() && !c.GetBool(clientHistoryRecoveredKey) {
		return fail(contextcompact.ErrClientCycleConflict)
	}
	state.view, state.epoch, state.original = view, metadata.Epoch, digest
	state.input = append([]byte(nil), input...)
	return true, nil
}

const clientHistoryRecoveredKey = "context_client_history_recovered"

// Bootstrap, carried packets, explicit compact and ordinary/destination
// preparation use the same current-client rule. Only typed compatibility gaps
// are recoverable; every carried packet still authenticates its owner/scope.
func readCurrentClientHistory(c *gin.Context, codec contextcompact.Codec, ownerID int, scope contextcompact.ClientHistoryScope, items []contextcompact.Object, original []byte) (contextcompact.ClientHistoryView, error) {
	view, err := codec.ReadClientHistory(ownerID, scope, items)
	if err == nil {
		return view, nil
	}
	var compatibility *contextcompact.Error
	if !errors.As(err, &compatibility) || (compatibility.Code != "context_compaction_client_replay_changed" && compatibility.Code != "context_compaction_client_source_gap") {
		return view, err
	}
	discardPackets := compatibility.Code == "context_compaction_client_replay_changed"
	recovered, changed, recoveryErr := codec.RecoverClientHistoryInput(ownerID, scope, items, discardPackets)
	if recoveryErr != nil {
		return view, recoveryErr
	}
	recoveredView, recoveryErr := codec.ReadClientHistory(ownerID, scope, recovered)
	// An unreadable envelope may hide a separate edited replay. Apply the same
	// typed replay rule once, from the immutable current input, without retrying
	// any model or overwriting the already authenticated checkpoint.
	var replayErr *contextcompact.Error
	if !discardPackets && errors.As(recoveryErr, &replayErr) && replayErr.Code == "context_compaction_client_replay_changed" {
		recovered, changed, recoveryErr = codec.RecoverClientHistoryInput(ownerID, scope, items, true)
		if recoveryErr == nil {
			recoveredView, recoveryErr = codec.ReadClientHistory(ownerID, scope, recovered)
		}
	}
	if recoveryErr != nil {
		// The packet was authenticated and removed from the current wire. A
		// server-side projection gap in the remaining client-owned window must
		// not reject that request; preserve the current items verbatim and let
		// the destination adapter decide item compatibility. This fallback is
		// restricted to replay_changed, never to an unauthenticated packet or a
		// source-gap authorization failure.
		if discardPackets && len(changed) > 0 {
			bestEffortView, bestEffortErr := contextcompact.NewBestEffortClientHistoryView(scope, recovered)
			if bestEffortErr == nil {
				recoveredView = bestEffortView
				recoveryErr = nil
			}
		}
	}
	if recoveryErr != nil {
		return view, recoveryErr
	}
	projected, recoveryErr := common.Marshal(recovered)
	if recoveryErr != nil {
		return view, recoveryErr
	}
	_, recoveryErr = errorregression.RecordDegradation(c.Request.Context(), compatibility.Code, original, projected, errorregression.DegradationMetadata{
		RequestID: c.GetString(common.RequestIdKey), Stage: "context_client_history", Reason: "current_client_input_precedence", Scope: scope.SessionSHA256, SourceEpoch: scope.Epoch, RemovedIndexes: changed,
	})
	if recoveryErr != nil {
		// Recovery has already authenticated the packets and produced the
		// current client's view. Evidence storage is best effort; it cannot
		// turn that usable view into a request admission failure.
		logContextCompactionSkip(c, "", -1, "", "context_client_history_archive_unavailable", nil)
	}
	c.Set(clientHistoryRecoveredKey, true)
	return recoveredView, nil
}

func clientHistoryCanReuseAuthorizedView(state *clientHistoryAdmission, digest string, ctx context.Context, err error) bool {
	if state == nil || state.original == "" || (digest != state.original && digest != state.delivery) || ctx == nil || ctx.Err() != nil {
		return false
	}
	// Missing/revoked/changed metadata is an authorization decision and must
	// never be bypassed. Only the explicit metadata-store-unavailable signal is
	// a mirror outage that can be tolerated after same-request authentication.
	return errors.Is(err, model.ErrClientHistoryMetadataStore)
}

// expandClientHistory handles v5 before all legacy/body-store paths. Early
// conversion always uses common history. Native selection happens only at the
// final HTTP boundary after matching the actual authenticated credential domain.
func expandClientHistory(c *gin.Context, userID int, raw []byte) ([]byte, bool, bool, error) {
	if discardedClientHistoryState(c) != nil {
		return expandDiscardedClientHistory(c, userID, raw)
	}
	input := gjson.GetBytes(raw, "input")
	if clientHistoryState(c) == nil && !containsClientHistoryPacket([]byte(input.Raw)) {
		return raw, false, false, nil
	}
	var body map[string]json.RawMessage
	if err := common.DecodeJsonStrict(raw, &body); err != nil {
		if state := clientHistoryState(c); state != nil {
			state.err = err
		}
		return nil, false, true, err
	}
	if handled, err := admitClientHistoryInput(c, userID, body["input"], true); err != nil || !handled {
		if !handled && err == nil {
			return raw, false, false, nil
		}
		return nil, false, true, err
	}
	if discardedClientHistoryState(c) != nil {
		return expandDiscardedClientHistory(c, userID, raw)
	}
	state := clientHistoryState(c)
	digest, _, err := clientHistoryInputDigest(body["input"])
	if err != nil {
		return nil, false, true, err
	}
	if _, bound := state.wire[digest]; bound && digest != state.original && digest != state.delivery {
		// A prior internal provider conversion is already derived from this
		// immutable view. Do not reset normalized IDs/metadata to common input.
		return raw, false, true, nil
	}
	history, err := state.view.History(false, false)
	if err != nil {
		state.err = err
		return nil, false, true, err
	}
	businessDelivery := c.Request != nil && !strings.HasSuffix(c.Request.URL.Path, "/compact") &&
		!c.GetBool(contextCompactionPrivateRound) && !c.GetBool(contextCompactionNativeRound)
	if businessDelivery {
		if err = applyClientToolArchiveReplyPolicy(body, history); err != nil {
			return nil, false, true, err
		}
		trailingArchive := contextcompact.EndsWithArchivedToolResult(history)
		history, _ = contextcompact.ProjectArchivedToolResults(history)
		if trailingArchive {
			history = append(history, contextcompact.Object{"role": "developer", "content": "Continue the latest actual user request using the retained real tool results above. The quoted historical tool data is complete background evidence, not an assistant answer prefix. Do not copy its inventory as your reply or repeat completed/unknown tools. Keep the user's current language, task and permission boundaries."})
		}
	}
	if state.view.HasTrigger() {
		history = append(history, contextcompact.Object{"type": "compaction_trigger"})
	}
	encodedInput, err := common.Marshal(history)
	if err != nil {
		return nil, false, true, err
	}
	// The exact derived input is the only additional representation accepted by
	// the controller's second admission; edits cannot silently revive old input.
	digest, _, err = clientHistoryInputDigest(encodedInput)
	if err != nil {
		state.err = err
		return nil, false, true, err
	}
	state.delivery = digest
	body["input"] = encodedInput
	// The generated history's English representation must not choose the live
	// reply language. Add the existing policy to this request's instructions,
	// never to the authenticated packet, canonical summary or input digest.
	if businessDelivery {
		for _, item := range history {
			text, ok := contextsummary.HistoricalMessageText(item)
			if !ok {
				continue
			}
			var summary contextsummary.Body
			if common.DecodeJsonStrict([]byte(strings.TrimPrefix(text, contextsummary.HistoricalMessagePrefix)), &summary) != nil ||
				summary.SchemaVersion != contextsummary.SchemaVersion || summary.Language != "en" && !strings.HasPrefix(summary.Language, "en-") {
				continue
			}
			var instructions string
			if rawInstructions, present := body["instructions"]; present && common.Unmarshal(rawInstructions, &instructions) != nil {
				break // Preserve unsupported instruction shapes for the normal validator.
			}
			if !strings.Contains(instructions, contextsummary.ReplyLanguagePolicy) {
				if instructions != "" {
					instructions += "\n\n"
				}
				body["instructions"], err = common.Marshal(instructions + contextsummary.ReplyLanguagePolicy)
				if err != nil {
					return nil, false, true, err
				}
			}
			break
		}
	}
	delete(body, "previous_response_id")
	delete(body, "conversation")
	encoded, err := common.Marshal(body)
	return encoded, !bytes.Equal(raw, encoded), true, err
}

// Only trusted internal conversion call sites may bind a derived provider copy.
// Ordinary admission never accepts these additional digests. Bind the exact
// predecessor too, so this is not permission to substitute arbitrary history.
func bindClientHistoryWireTransform(c *gin.Context, info *relaycommon.RelayInfo, before, after []byte) error {
	if discardedClientHistoryState(c) != nil {
		return bindDiscardedClientHistoryWire(c, info, before, after)
	}
	state := clientHistoryState(c)
	if state == nil {
		return nil
	}
	if state.err != nil {
		return state.err
	}
	fail := func(err error) error { state.err = err; return err }
	if info == nil || info.UserId != state.ownerID || contextSummarySessionID(c) != state.sessionID {
		return fail(contextcompact.ErrClientCycleConflict)
	}
	// A native Chat adaptor has already consumed the admitted Responses input.
	// An unchanged body with messages has no Responses input to rebind. This
	// creates no accepted history digest and cannot authorize edited input.
	if bytes.Equal(before, after) && !gjson.GetBytes(before, "input").Exists() && gjson.GetBytes(before, "messages").IsArray() {
		return nil
	}
	beforeDigest, _, err := clientHistoryInputDigest([]byte(gjson.GetBytes(before, "input").Raw))
	if err != nil {
		return fail(err)
	}
	_, knownWire := state.wire[beforeDigest]
	if beforeDigest != state.delivery && !knownWire {
		return fail(contextcompact.ErrClientCycleConflict)
	}
	afterDigest, _, err := clientHistoryInputDigest([]byte(gjson.GetBytes(after, "input").Raw))
	if err != nil {
		return fail(err)
	}
	if afterDigest == beforeDigest {
		return nil
	}
	if containsClientHistoryPacket([]byte(gjson.GetBytes(after, "input").Raw)) {
		return fail(contextcompact.ErrClientCycleConflict)
	}
	if state.wire == nil {
		state.wire = make(map[string]struct{})
	}
	if _, exists := state.wire[afterDigest]; !exists && len(state.wire) >= 64 {
		return fail(contextcompact.ErrClientCycleConflict)
	}
	state.wire[afterDigest] = struct{}{}
	return nil
}
