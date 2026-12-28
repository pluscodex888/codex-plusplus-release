package service

import (
	"encoding/json"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const teamCommandTestFactsLimit = 1024 * 1024

func teamCommandTestInvalid() error {
	return teamProtocolError("team_command_test_invalid", 409, "fixed command test does not match its frozen contract")
}

// Static limits are part of v1, not values chosen by a model or renewed lease.
// Facts include process metadata in addition to the 256 KiB observed-value cap.
func TeamCommandTestBudgetV1() dto.TeamCommandTestBudget {
	return dto.TeamCommandTestBudget{SpecBytes: 32768, SourceBytes: 262144, CaseCount: 16, ValueBytes: 16384,
		OutputBytes: 262144, FrameBytes: 32768, CasePipeBytes: 131072, CaseMilliseconds: 2000,
		OperationMilliseconds: 30000, CleanupMilliseconds: 2000, MemoryBytes: 268435456, Processes: 1, FactsBytes: teamCommandTestFactsLimit}
}

// Unlike the older file/image decoder, finite JSON values may include null and
// fractions. Keep their RawMessage bytes, exact decimal values and SHA intact.
func decodeTeamCommandTestJSON(raw []byte, out any, limit int) error {
	if len(raw) == 0 || len(raw) > limit || !utf8.Valid(raw) || common.DecodeJsonStrict(raw, out) != nil {
		return teamCommandTestInvalid()
	}
	// JCS is used only to reject invalid Unicode, never to replace value bytes
	// or to compare case numbers (0.1 and 0.10000000000000001 are different).
	if _, err := TeamJSONDigest(raw); err != nil {
		return teamCommandTestInvalid()
	}
	var value any
	if common.DecodeJsonStrict(raw, &value) != nil || !teamCommandTestShape(value, reflect.TypeOf(out).Elem()) {
		return teamCommandTestInvalid()
	}
	return nil
}

// Require exact DTO keys and required-field presence; Go's default decoder
// otherwise accepts case aliases and silently fills missing scalar fields.
func teamCommandTestShape(value any, typ reflect.Type) bool {
	if typ == reflect.TypeOf(json.RawMessage{}) {
		return true
	}
	if value == nil {
		return false
	}
	if typ.Kind() == reflect.Pointer {
		return teamCommandTestShape(value, typ.Elem())
	}
	switch typ.Kind() {
	case reflect.Struct:
		fields, ok := value.(map[string]any)
		if !ok {
			return false
		}
		allowed := map[string]bool{}
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			tag := strings.Split(field.Tag.Get("json"), ",")
			key := tag[0]
			allowed[key] = true
			v, exists := fields[key]
			if !exists {
				if len(tag) < 2 || tag[1] != "omitempty" {
					return false
				}
				continue
			}
			if !teamCommandTestShape(v, field.Type) {
				return false
			}
		}
		for key := range fields {
			if !allowed[key] {
				return false
			}
		}
	case reflect.Slice:
		items, ok := value.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			if !teamCommandTestShape(item, typ.Elem()) {
				return false
			}
		}
	}
	return true
}

func teamCommandTestValue(raw []byte) (any, error) {
	if len(raw) == 0 || len(raw) > 16384 || !utf8.Valid(raw) {
		return nil, teamCommandTestInvalid()
	}
	var value any
	if common.DecodeJsonStrict(raw, &value) != nil {
		return nil, teamCommandTestInvalid()
	}
	if _, err := TeamJSONDigest(raw); err != nil {
		return nil, teamCommandTestInvalid()
	}
	var valid func(any) bool
	valid = func(v any) bool {
		switch n := v.(type) {
		case json.Number:
			f, err := strconv.ParseFloat(string(n), 64)
			if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
				return false
			}
			r, ok := teamCommandTestRational(n)
			return ok && (!r.IsInt() || math.Abs(f) <= 9007199254740991)
		case map[string]any:
			for _, child := range n {
				if !valid(child) {
					return false
				}
			}
		case []any:
			for _, child := range n {
				if !valid(child) {
					return false
				}
			}
		}
		return true
	}
	if !valid(value) {
		return nil, teamCommandTestInvalid()
	}
	return value, nil
}

// Bound rational expansion before big.Rat sees an attacker-controlled exponent.
// Zero mantissas have the same exact value at every exponent and need no power.
func teamCommandTestRational(n json.Number) (*big.Rat, bool) {
	s := string(n)
	mantissa, exponent, hasExponent := strings.Cut(strings.ToLower(s), "e")
	if strings.Trim(mantissa, "-+.0") == "" {
		return new(big.Rat), true
	}
	if hasExponent {
		e, err := strconv.ParseInt(exponent, 10, 32)
		if err != nil || e > int64(len(s)+400) || e < -int64(len(s)+400) {
			return nil, false
		}
	}
	return new(big.Rat).SetString(s)
}

func teamCommandTestEqual(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		xr, xok := teamCommandTestRational(x)
		yr, yok := teamCommandTestRational(y)
		return xok && yok && xr.Cmp(yr) == 0
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for key, v := range x {
			w, exists := y[key]
			if !exists || !teamCommandTestEqual(v, w) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i, v := range x {
			if !teamCommandTestEqual(v, y[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}

func ParseTeamCommandTestSpec(raw []byte) (*dto.TeamCommandTestSpec, error) {
	var s dto.TeamCommandTestSpec
	if decodeTeamCommandTestJSON(raw, &s, 32768) != nil || s.Schema != "team-command-test-spec/v1" || s.RunnerProfile != dto.TeamCommandTestProfile ||
		!validTeamIdentifier(s.EntryFileID) || s.Export != "run" || len(s.Cases) < 1 || len(s.Cases) > 16 || len(s.Coverage) < 1 || len(s.Coverage) > 128 {
		return nil, teamCommandTestInvalid()
	}
	cases, covered, acceptance := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, c := range s.Cases {
		if !validTeamIdentifier(c.CaseID) || cases[c.CaseID] {
			return nil, teamCommandTestInvalid()
		}
		cases[c.CaseID] = true
		if _, err := teamCommandTestValue(c.Input); err != nil {
			return nil, err
		}
		if _, err := teamCommandTestValue(c.Expected); err != nil {
			return nil, err
		}
	}
	for _, c := range s.Coverage {
		if !validTeamIdentifier(c.AcceptanceID) || acceptance[c.AcceptanceID] || len(c.CaseIDs) < 1 || len(c.CaseIDs) > 16 {
			return nil, teamCommandTestInvalid()
		}
		acceptance[c.AcceptanceID] = true
		seen := map[string]bool{}
		for _, id := range c.CaseIDs {
			if !cases[id] || seen[id] {
				return nil, teamCommandTestInvalid()
			}
			seen[id], covered[id] = true, true
		}
	}
	if len(cases) != len(covered) {
		return nil, teamCommandTestInvalid()
	}
	return &s, nil
}

func ParseTeamCommandTestArgs(raw []byte) (*dto.TeamCommandTestArgs, error) {
	var a dto.TeamCommandTestArgs
	if decodeTeamCommandTestJSON(raw, &a, 4096) != nil || !teamSHA256Digest(a.PolicyDigest) || !teamSHA256Digest(a.SpecSHA256) ||
		!validTeamVerificationPath(a.SpecPath) || !strings.HasSuffix(a.SpecPath, ".json") || !teamDocumentRegistryControlID(a.SubmissionID) {
		return nil, teamCommandTestInvalid()
	}
	return &a, nil
}

// This checks a historical frozen contract, not current authorization. Do not
// use a successful parse as a grant check, a runtime probe or a replay permit.
func ParseTeamCommandTestBinding(raw []byte) (*dto.TeamCommandTestBinding, *dto.TeamCommandTestSpec, error) {
	var b dto.TeamCommandTestBinding
	if decodeTeamCommandTestJSON(raw, &b, 65536) != nil || b.Schema != "team-command-test-binding/v1" || b.RunnerProfile != dto.TeamCommandTestProfile ||
		b.Budget != TeamCommandTestBudgetV1() || b.PlanVersion < 1 || b.PlanVersion > 9007199254740991 || b.WorkerEpoch < 1 || b.WorkerEpoch > 9007199254740991 {
		return nil, nil, teamCommandTestInvalid()
	}
	for _, id := range []string{b.OperationID, b.GrantID, b.ProjectID, b.RunID, b.TaskID, b.InputSnapshotID, b.Source.TaskID, b.Source.SubmissionID, b.Source.ReceiptID, b.Source.OperationID, b.Spec.ContextReceiptID} {
		if !teamDocumentRegistryControlID(id) {
			return nil, nil, teamCommandTestInvalid()
		}
	}
	for _, id := range []string{b.ReviewerRoleKey, b.Source.RoleKey, b.ClientInstanceID, b.WorkspaceID, b.WorkspaceEpoch, b.Source.FileID, b.Runtime.CandidateID} {
		if !validTeamIdentifier(id) {
			return nil, nil, teamCommandTestInvalid()
		}
	}
	for _, sha := range []string{b.OperationKey, b.OwnerKey, b.BundleDigest, b.PolicyDigest, b.Source.ResultDigest, b.Source.BundleDigest, b.Source.SHA256, b.Spec.SHA256,
		b.Runtime.NodeSHA256, b.Runtime.RunnerSHA256, b.Runtime.WorkerSHA256, b.Runtime.IsolationEvidenceDigest} {
		if !teamSHA256Digest(sha) {
			return nil, nil, teamCommandTestInvalid()
		}
	}
	if b.Source.TaskID == b.TaskID || b.Source.RoleKey == b.ReviewerRoleKey || !validTeamVerificationPath(b.Source.Path) || !strings.HasSuffix(b.Source.Path, ".cjs") ||
		b.Source.ArtifactRef != "artifact:"+b.Source.OperationID+":"+b.Source.Path ||
		!validTeamVerificationPath(b.Spec.Path) || !strings.HasSuffix(b.Spec.Path, ".json") || b.Spec.InputRef != "file:"+b.Spec.Path || b.Spec.InputKey != "command_test_spec" ||
		TeamBytesDigest([]byte(b.Spec.Body)) != b.Spec.SHA256 || b.Runtime.Platform != "windows" && b.Runtime.Platform != "linux" ||
		len(b.Runtime.NodeVersion) > 128 || !regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`).MatchString(b.Runtime.NodeVersion) {
		return nil, nil, teamCommandTestInvalid()
	}
	for _, stamp := range []int64{b.AdmittedAtMS, b.ExpiresAtMS, b.GrantExpiresAtMS, b.TaskDeadlineMS} {
		if stamp < 1 || stamp > 9007199254740991 {
			return nil, nil, teamCommandTestInvalid()
		}
	}
	if b.ExpiresAtMS <= b.AdmittedAtMS || b.ExpiresAtMS-b.AdmittedAtMS > b.Budget.OperationMilliseconds || b.ExpiresAtMS > b.GrantExpiresAtMS || b.ExpiresAtMS > b.TaskDeadlineMS {
		return nil, nil, teamCommandTestInvalid()
	}
	spec, err := ParseTeamCommandTestSpec([]byte(b.Spec.Body))
	if err != nil || spec.EntryFileID != b.Source.FileID {
		return nil, nil, teamCommandTestInvalid()
	}
	return &b, spec, nil
}

func teamCommandTestDecimal(s string) bool {
	n, err := strconv.ParseUint(s, 10, 64)
	return err == nil && n != 0 && strconv.FormatUint(n, 10) == s
}

func teamCommandTestLinuxStarted(s dto.TeamCommandTestLinuxStarted) bool {
	if s.Version != 1 || !regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`).MatchString(s.BoundaryID) {
		return false
	}
	for _, p := range []dto.TeamCommandTestLinuxIdentity{s.Supervisor, s.AppServer} {
		if p.PID <= 1 || p.PID > 2147483647 || p.ParentPID < 1 || p.ParentPID > 2147483647 || !teamCommandTestDecimal(p.StartTimeTicks) ||
			!regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`).MatchString(p.BootID) {
			return false
		}
	}
	return s.Supervisor.PID != s.AppServer.PID && s.AppServer.ParentPID == s.Supervisor.PID && s.AppServer.BootID == s.Supervisor.BootID
}

// A complete shape is not proof of a live sandbox. The eventual receipt reader
// must bind this to the original native owner journal and registered runtime.
func teamCommandTestExit(f dto.TeamCommandTestCaseFact, platform string) (int64, bool) {
	if platform == "windows" && f.Windows != nil && f.Linux == nil {
		s, e := f.Windows.Started, f.Windows.Exit
		if s == nil || e == nil || s.PID <= 0 || s.PID > 4294967295 || e.PID != s.PID || !teamCommandTestDecimal(s.ProcessCreatedAt100ns) ||
			!regexp.MustCompile(`^S-1-15-2-[0-9]+(?:-[0-9]+){6}$`).MatchString(s.SID) || len(s.FilterIDs) != 4 ||
			e.ExitCode < 0 || e.ExitCode > 4294967295 || e.Terminated || e.ActiveProcesses != 0 || !e.NetworkRulesRemoved {
			return 0, false
		}
		seen := map[string]bool{}
		for _, component := range strings.Split(strings.TrimPrefix(s.SID, "S-1-15-2-"), "-") {
			n, err := strconv.ParseUint(component, 10, 32)
			if err != nil || strconv.FormatUint(n, 10) != component {
				return 0, false
			}
		}
		for _, id := range s.FilterIDs {
			if !teamCommandTestDecimal(id) || seen[id] {
				return 0, false
			}
			seen[id] = true
		}
		return e.ExitCode, true
	}
	if platform == "linux" && f.Linux != nil && f.Windows == nil {
		s, e := f.Linux.Started, f.Linux.Exit
		if s == nil || e == nil || !teamCommandTestLinuxStarted(*s) || e.Version != 1 || e.BoundaryID != s.BoundaryID || e.Started != *s ||
			e.Reason != "app_server_exit" || !e.NoChildren || e.ReapedCount < 1 || e.AppServerExitCode == nil || e.AppServerSignal != "" ||
			*e.AppServerExitCode < 0 || *e.AppServerExitCode > 255 {
			return 0, false
		}
		return *e.AppServerExitCode, true
	}
	return 0, false
}

// Future operation journal hook: caller supplies immutable admitted binding
// bytes and the exact result bytes. No DB, process, grant, capability or receipt
// dispatch changes occur here. Unknown facts can be retained, never accepted.
func ValidateTeamCommandTestResult(bindingRaw, factsRaw []byte) (*dto.TeamCommandTestFacts, error) {
	b, spec, err := ParseTeamCommandTestBinding(bindingRaw)
	if err != nil {
		return nil, err
	}
	var f dto.TeamCommandTestFacts
	if decodeTeamCommandTestJSON(factsRaw, &f, teamCommandTestFactsLimit) != nil || f.Schema != "team-command-test-facts/v1" ||
		f.OperationID != b.OperationID || f.BindingDigest != TeamBytesDigest(bindingRaw) || f.SpecSHA256 != b.Spec.SHA256 || f.SourceSHA256 != b.Source.SHA256 ||
		f.Runtime != b.Runtime || len(f.Cases) > len(spec.Cases) || len(f.SourceFileIdentity) > 1024 || !utf8.ValidString(f.SourceFileIdentity) {
		return nil, teamCommandTestInvalid()
	}
	status, outputBytes := "pass", 0
	for i, c := range f.Cases {
		want := spec.Cases[i]
		if c.CaseID != want.CaseID || c.InputSHA256 != TeamBytesDigest(want.Input) || c.DurationMS < 0 || c.DurationMS > b.Budget.OperationMilliseconds+b.Budget.CleanupMilliseconds ||
			c.StartedAtMS < b.AdmittedAtMS || c.StartedAtMS > b.ExpiresAtMS || c.DurationMS > b.ExpiresAtMS+b.Budget.CleanupMilliseconds-c.StartedAtMS ||
			c.ErrorCode != "" && !validTeamIdentifier(c.ErrorCode) || c.Windows != nil && c.Linux != nil ||
			b.Runtime.Platform == "windows" && c.Linux != nil || b.Runtime.Platform == "linux" && c.Windows != nil {
			return nil, teamCommandTestInvalid()
		}
		var observed any
		if c.ObservedJSON != nil {
			raw := []byte(*c.ObservedJSON)
			observed, err = teamCommandTestValue(raw)
			if err != nil || c.OutputSHA256 != TeamBytesDigest(raw) {
				return nil, teamCommandTestInvalid()
			}
			outputBytes += len(raw)
		} else if c.OutputSHA256 != "" {
			return nil, teamCommandTestInvalid()
		}
		derived := "unknown"
		exit, complete := teamCommandTestExit(c, b.Runtime.Platform)
		if complete && c.ErrorCode == "" && c.DurationMS <= b.Budget.CaseMilliseconds+b.Budget.CleanupMilliseconds {
			switch c.ReplyKind {
			case "value":
				if exit == 0 && c.ObservedJSON != nil {
					expected, e := teamCommandTestValue(want.Expected)
					if e != nil {
						return nil, e
					}
					derived = "fail"
					if teamCommandTestEqual(observed, expected) {
						derived = "pass"
					}
				}
			case "exception":
				// The fixed runner exits 1. Windows' older primitive also accepts
				// other nonzero exits; its wire adapter must narrow that behavior.
				if exit == 1 && c.ObservedJSON == nil {
					derived = "fail"
				}
			}
		}
		if c.Status != derived {
			return nil, teamCommandTestInvalid()
		}
		if derived == "unknown" {
			status = "unknown"
		} else if derived == "fail" && status == "pass" {
			status = "fail"
		}
	}
	if outputBytes > int(b.Budget.OutputBytes) {
		return nil, teamCommandTestInvalid()
	}
	if len(f.Cases) != len(spec.Cases) || !f.SourceRevalidated || !f.RuntimeRevalidated || f.SnapshotSHA256 != b.Source.SHA256 || strings.TrimSpace(f.SourceFileIdentity) == "" {
		status = "unknown"
	}
	if f.Status != status {
		return nil, teamCommandTestInvalid()
	}
	return &f, nil
}
