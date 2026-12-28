package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"time"
)

const runtimeCandidatePrimitive = "windows-team-runtime-candidate/v1"

type candidateAdmission struct {
	OperationID string `json:"operation_id"`
	GrantID     string `json:"grant_id"`
}
type candidateCommand struct {
	Version      runtimeCaptureInteger `json:"version"`
	Action       string                `json:"action"`
	OperationKey string                `json:"operation_key"`
	Root         string                `json:"root"`
	RootIdentity teamDirectoryIdentity `json:"root_identity"`
	Expires      runtimeCaptureInteger `json:"expires_at_ms"`
	Scope        candidateScope        `json:"scope"`
	Body         string                `json:"binding_body"`
	Digest       string                `json:"binding_digest"`
	Arguments    candidateArgs         `json:"arguments"`
	Admission    candidateAdmission    `json:"admission"`
}

func runTeamRuntimeCandidate(ctx context.Context, input io.Reader, output io.Writer) error {
	// binding_body is an escaped JSON string inside the private frame. Account
	// for up to two bytes per frozen binding byte plus fixed command metadata.
	raw, e := readTeamImageLine(bufio.NewReader(input), 600*1024)
	if e != nil {
		return e
	}
	var probe map[string]interface{}
	if decodeRuntimeCandidate(raw, &probe, 600*1024) != nil {
		return errRuntimeCandidate
	}
	enc := json.NewEncoder(output)
	if probe["action"] == "probe" {
		if len(probe) != 2 || probe["version"] != float64(1) {
			return errRuntimeCandidate
		}
		var capability interface{}
		if json.Unmarshal([]byte(RuntimeCandidateCapabilityJSON), &capability) != nil {
			return errRuntimeCandidate
		}
		return enc.Encode(map[string]interface{}{"version": 1, "primitive": runtimeCandidatePrimitive, "state": nativeTeamImageFileCapability(), "capability": capability})
	}
	var c candidateCommand
	if decodeRuntimeCandidate(raw, &c, 600*1024) != nil || c.Version != 1 || c.Action != "collect_runtime_candidate" || !teamImageOperationKey(c.OperationKey) || !candidateControlID(c.Admission.OperationID) || !candidateControlID(c.Admission.GrantID) || c.RootIdentity.Volume == "" || c.RootIdentity.File == "" {
		return errRuntimeCandidate
	}
	b, m, e := parseCandidateBinding([]byte(c.Body))
	if e != nil {
		return e
	}
	canon, e := candidateCanonicalRaw([]byte(c.Body))
	if e != nil || string(canon) != c.Body || teamNativeDigest([]byte(c.Body)) != c.Digest || c.Arguments.BindingDigest != c.Digest || !reflect.DeepEqual(c.Scope, b.Scope) || int64(c.Expires) <= time.Now().UnixMilli() || int64(c.Expires) > time.Now().Add(30*time.Second).UnixMilli() {
		return errRuntimeCandidate
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(int64(c.Expires)))
	defer cancel()
	result, e := executeTeamRuntimeCandidate(ctx, c, b, m, nil)
	if e != nil && result == nil {
		return e
	}
	state := "completed"
	if e != nil {
		state = "unknown"
	}
	return enc.Encode(map[string]interface{}{"version": 1, "primitive": runtimeCandidatePrimitive, "operation_key": c.OperationKey, "state": state, "result": result})
}

// The same Windows handle-relative reader used by full-image comparison keeps
// root/ancestors/each leaf pinned without WRITE/DELETE sharing until this call
// returns. Raw buffers are cleared per file; final verification rereads every
// byte, not just metadata. It never grants a build or browser capability.
func executeTeamRuntimeCandidate(ctx context.Context, c candidateCommand, b candidateBinding, m runtimeCandidateManifest, afterRead func(string)) (*candidateResult, error) {
	var leases []*teamPixelLease
	defer func() {
		for i := len(leases) - 1; i >= 0; i-- {
			leases[i].close()
		}
	}()
	check := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if time.Now().UnixMilli() >= int64(c.Expires) {
			return context.DeadlineExceeded
		}
		for _, l := range leases {
			if e := l.check(); e != nil {
				return e
			}
		}
		return nil
	}
	type file struct {
		path, sha, stage string
		size, limit      int64
		index            *runtimeCaptureInteger
	}
	files := []file{{b.Spec.Path, b.Spec.SHA256, "spec", int64(len(b.Spec.Body)), 16384, nil}, {b.Manifest.Path, b.Manifest.SHA256, "manifest", int64(len(b.Manifest.Body)), 65536, nil}}
	for i, v := range m.Resources {
		index := runtimeCaptureInteger(i)
		files = append(files, file{v.Path, v.SHA256, "resource", int64(v.SizeBytes), 16777216, &index})
	}
	facts := candidateFacts{Schema: "team-runtime-candidate-collection/v1", OperationID: c.Admission.OperationID, GrantID: c.Admission.GrantID, BindingDigest: c.Digest, OriginKind: "static_delivery", BuildStatus: "not_proven"}
	blocked := func(f file, stage, reason string) (*candidateResult, error) {
		if e := check(); e != nil {
			return nil, e
		}
		facts.Status = "blocked"
		facts.ReasonCode = reason
		facts.Failure = &candidateFailure{Stage: stage, ResourceIndex: f.index, ReasonCode: reason}
		return &candidateResult{Facts: facts, Artifacts: []struct{}{}}, nil
	}
	identities := map[string]string{}
	read := func(f file, final bool) (string, error) {
		if e := check(); e != nil {
			return "", e
		}
		l, identity, e := openRuntimeCandidateFile(c.Root, f.path, &c.RootIdentity, f.limit)
		if l != nil {
			leases = append(leases, l)
		}
		var authority *teamVerificationRootError
		if errors.As(e, &authority) {
			return "", e
		}
		if ce := check(); ce != nil {
			return "", ce
		}
		if e != nil {
			switch {
			case os.IsNotExist(e):
				return "file_missing", nil
			case errors.Is(e, errTeamVerificationBudget):
				return "budget_exceeded", nil
			case errors.Is(e, errTeamVerificationChanged):
				return "file_changed", nil
			default:
				return "", e
			}
		}
		defer func() {
			for i := range l.raw {
				l.raw[i] = 0
			}
			l.raw = nil
		}()
		original, exists := identities[identity]
		if identity == "" || !final && exists || final && (!exists || original != f.path) {
			return "", &teamVerificationRootError{cause: errors.New("team_runtime_candidate_physical_alias_or_changed")}
		}
		if !final {
			identities[identity] = f.path
		}
		if int64(len(l.raw)) != f.size {
			return "size_mismatch", nil
		}
		if teamNativeDigest(l.raw) != f.sha {
			return "sha_mismatch", nil
		}
		if afterRead != nil {
			afterRead(f.path)
		}
		if e := check(); e != nil {
			return "", e
		}
		return "", nil
	}
	for _, f := range files {
		reason, e := read(f, false)
		if e != nil {
			return nil, e
		}
		if reason != "" {
			return blocked(f, f.stage, reason)
		}
	}
	for _, f := range files {
		reason, e := read(f, true)
		if e != nil {
			return nil, e
		}
		if reason != "" {
			return blocked(f, "final_verify", reason)
		}
	}
	collection := &candidateCollection{SpecSHA256: b.Spec.SHA256, ManifestSHA256: b.Manifest.SHA256, ManifestSizeBytes: runtimeCaptureInteger(len(b.Manifest.Body)), ResourceSetDigest: b.ResourceSetDigest, Resources: []candidateObservation{}}
	for i, v := range m.Resources {
		collection.Resources = append(collection.Resources, candidateObservation{Index: runtimeCaptureInteger(i), ResourceID: v.ID, Path: v.Path, SHA256: v.SHA256, SizeBytes: v.SizeBytes})
		collection.TotalSizeBytes += v.SizeBytes
	}
	digest, e := candidateDigest("team-runtime-candidate-observation/v1", collection)
	if e != nil {
		return nil, e
	}
	facts.Status = "collected"
	facts.ReasonCode = "ok"
	facts.Collection = collection
	facts.CollectionDigest = &digest
	result := &candidateResult{Success: true, Facts: facts, Artifacts: []struct{}{}}
	if e := check(); e != nil {
		return result, e
	}
	return result, nil
}
