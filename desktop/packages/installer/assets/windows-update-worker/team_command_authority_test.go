package main

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const workerAuthorityTestReleased = `{"schema":"team-command-runtime-authority/v1","status":"released","runtime":{"fixture":"same-resource-set"}}`

func workerAuthorityTestOperations() workerTeamCommandAuthorityOperations {
	return workerTeamCommandAuthorityOperations{func(string) error { return nil }, func(string) error { return nil }, func(string) error { return nil }, os.Rename, os.Remove}
}

func TestWorkerTeamCommandAuthorityOrdinaryMetadataHasNoNewGate(t *testing.T) {
	for name, data := range map[string]string{"absent": "", "disabled": workerTeamCommandAuthorityDisabled, "pending": `{"schema":"team-command-runtime-authority/v1","status":"pending"}`, "invalid": `{bad`, "other-schema": `{"schema":"other","status":"released"}`} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, workerTeamCommandAuthorityName)
			if data != "" {
				if err := os.WriteFile(target, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Nil operations prove no new path/ACL/write gate for ordinary legacy state.
			status, err := revokeWorkerTeamCommandAuthority(root, workerTeamCommandAuthorityOperations{})
			if err != nil || status == "revoked" || status == "retained-released" {
				t.Fatalf("status=%s err=%v", status, err)
			}
			if data != "" {
				after, _ := os.ReadFile(target)
				if string(after) != data {
					t.Fatal("ordinary metadata changed")
				}
			}
		})
	}
}

func TestWorkerTeamCommandAuthoritySameResourcesAreRevokedBeforeOldWatcher(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, workerTeamCommandAuthorityName)
	resource := filepath.Join(root, "resource-release.json")
	if err := os.WriteFile(target, []byte(workerAuthorityTestReleased), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(resource, []byte("unchanged-resource-set"), 0600); err != nil {
		t.Fatal(err)
	}
	status, err := revokeWorkerTeamCommandAuthority(root, workerAuthorityTestOperations())
	if err != nil || status != "revoked" {
		t.Fatalf("status=%s err=%v", status, err)
	}
	data, _ := os.ReadFile(target)
	if string(data) != workerTeamCommandAuthorityDisabled {
		t.Fatal("historical Watcher could inherit old released declaration")
	}
	data, _ = os.ReadFile(resource)
	if string(data) != "unchanged-resource-set" {
		t.Fatal("ordinary resource manifest changed")
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 2 {
		t.Fatal("temporary files leaked")
	}
}

func TestWorkerTeamCommandAuthorityRemovalFallbackAndReadback(t *testing.T) {
	for _, kind := range []string{"replace-denied", "replace-false-success", "replace-removed", "remove-denied", "remove-false-success"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, workerTeamCommandAuthorityName)
			if err := os.WriteFile(target, []byte(workerAuthorityTestReleased), 0600); err != nil {
				t.Fatal(err)
			}
			operations := workerAuthorityTestOperations()
			denied := errors.New("offline sharing violation")
			operations.replaceAtomic = func(from, to string) error {
				if filepath.Dir(from) != root || to != target {
					t.Fatal("unexpected write target")
				}
				if kind == "replace-false-success" {
					return nil
				}
				if kind == "replace-removed" {
					if err := os.Remove(to); err != nil {
						t.Fatal(err)
					}
					return denied
				}
				return denied
			}
			if kind == "remove-denied" {
				operations.remove = func(string) error { return denied }
			}
			if kind == "remove-false-success" {
				operations.remove = func(string) error { return nil }
			}
			status, err := revokeWorkerTeamCommandAuthority(root, operations)
			if kind == "remove-denied" || kind == "remove-false-success" {
				if err == nil || status != "retained-released" {
					t.Fatalf("stale release accepted: %s %v", status, err)
				}
				data, _ := os.ReadFile(target)
				if string(data) != workerAuthorityTestReleased {
					t.Fatal("preflight failure did not preserve old file")
				}
			} else if err != nil || status != "revoked" {
				t.Fatalf("fallback failed: %s %v", status, err)
			} else if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("removal not verified")
			}
			entries, _ := os.ReadDir(root)
			for _, entry := range entries {
				if entry.Name() != workerTeamCommandAuthorityName {
					t.Fatal("temporary files leaked")
				}
			}
		})
	}
}

func TestWorkerTeamCommandAuthorityProtectedBoundaryFailureDoesNotWrite(t *testing.T) {
	for _, kind := range []string{"root", "path", "acl"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, workerTeamCommandAuthorityName)
			if err := os.WriteFile(target, []byte(workerAuthorityTestReleased), 0600); err != nil {
				t.Fatal(err)
			}
			operations := workerAuthorityTestOperations()
			denied := func(string) error { return errors.New("offline unprotected") }
			switch kind {
			case "root":
				operations.validateRoot = denied
			case "path":
				operations.validatePath = denied
			case "acl":
				operations.verifyProtection = denied
			}
			operations.replaceAtomic = func(string, string) error { t.Fatal("unsafe write"); return nil }
			operations.remove = func(string) error { t.Fatal("unsafe delete"); return nil }
			status, err := revokeWorkerTeamCommandAuthority(root, operations)
			if err == nil || status != "retained-released" {
				t.Fatalf("unsafe root accepted: %s %v", status, err)
			}
		})
	}
}

func TestWorkerTeamCommandAuthorityUnknownIsNotRevocationSuccess(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, workerTeamCommandAuthorityName)
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	status, err := revokeWorkerTeamCommandAuthority(root, workerTeamCommandAuthorityOperations{})
	if status != "unknown" || err == nil {
		t.Fatalf("unknown metadata claimed success: %s %v", status, err)
	}
}

func TestWorkerTeamCommandAuthorityPreflightPrecedesIrreversibleApply(t *testing.T) {
	if _, err := parser.ParseFile(token.NewFileSet(), "apply.go", nil, 0); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("apply.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	begin := strings.Index(source, "func applyBundle(")
	end := strings.Index(source[begin:], "\nfunc applyManagedHostOverlay(")
	if begin < 0 || end < 0 {
		t.Fatal("apply entry missing")
	}
	body := source[begin : begin+end]
	preflight := strings.Index(body, "revokeWorkerTeamCommandAuthority(")
	reject := strings.Index(body, `if commandAuthorityStatus == "retained-released"`)
	if preflight < 0 || reject < preflight {
		t.Fatal("released rejection missing")
	}
	for _, call := range []string{"captureManagedHostWatcherRecoveryAnchor(", "runtime.LockOSThread()", "acquireWriterMutex(ctx)", "stopWatcherService()", "prepareManagedHostUpdateHandoff(", "ensureIncomingWatcher()"} {
		index := strings.Index(body, call)
		if index < reject {
			t.Fatalf("preflight rejection does not precede %s", call)
		}
	}
	if !strings.Contains(body[preflight:reject], `recordCustomerTarAdvisory(request, "team-command-authority-"+commandAuthorityStatus`) {
		t.Fatal("unknown/revocation failure diagnostic missing")
	}
	if !strings.Contains(body[reject:strings.Index(body, "watcherRecoveryAnchor :=")], `return workerResult{}, fail("retryable", "team-command-authority-revocation-failed"`) {
		t.Fatal("preflight failure continues to service stop")
	}
}

func TestWorkerTeamCommandAuthorityFinalCheckRetainsGuardBeforeAnyStop(t *testing.T) {
	data, err := os.ReadFile("apply.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	guarded := strings.Index(source, "finalCommandAuthorityStatus, finalCommandAuthorityErr := commandAuthorityPreflight()")
	deferredRelease := strings.Index(source, "defer func() {\n\t\tif mutexHeld {")
	handoff := strings.Index(source, "handoff, handoffErr := prepareManagedHostUpdateHandoff(")
	stop := strings.Index(source, "_, stopWatcherErr := stopWatcherService()")
	if guarded < deferredRelease || guarded > handoff || handoff > stop {
		t.Fatal("final check is not guarded and reversible before handoff/stop")
	}
	// Completion now has its own deferred mutex. Inspect executing statements;
	// a textual match inside a deferred completion closure is not an early release.
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "apply.go", data, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(file, func(node ast.Node) bool {
		if _, deferred := node.(*ast.DeferStmt); deferred {
			return false
		}
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		position := fset.Position(call.Pos()).Offset
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if ok && selector.Sel.Name == "ReleaseMutex" && position >= guarded && position < stop {
			t.Fatal("guard released before stopping the old publisher")
		}
		return true
	})
	timeout := strings.Index(source, `if reason == "writer-mutex-timeout" {`)
	forcedStop := strings.Index(source[timeout:], "_, _ = stopWatcherService()") + timeout
	branch := source[timeout:forcedStop]
	if !strings.Contains(branch, "status, preflightErr := commandAuthorityPreflight()") || !strings.Contains(branch, `commandAuthorityWasReleased = status == "revoked" || status == "retained-released"`) {
		t.Fatal("late released declaration is not checked before timeout force-stop")
	}
	if !strings.Contains(branch, "if commandAuthorityWasReleased {") || !strings.Contains(branch, "runtime.UnlockOSThread()") || !strings.Contains(branch, `return workerResult{}, fail("retryable", "team-command-authority-writer-busy"`) {
		t.Fatal("contended command publisher may be stopped before final preflight")
	}
	caller, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(caller)
	apply := strings.Index(text, "result, err := applyBundle(")
	for _, close := range []string{"defer agentJobFence.Close()", "defer windows.CloseHandle(agentJobLifetime)"} {
		index := strings.Index(text, close)
		if index < 0 || index > apply {
			t.Fatal("inherited Agent handles not closed on preflight rejection")
		}
	}
	watcher, err := os.ReadFile(filepath.Join("..", "windows-service-host", "team_command_authority_host.go"))
	if err != nil {
		t.Fatal(err)
	}
	publisher := string(watcher)
	acquire := strings.Index(publisher, "acquireWatcherCycleLock(watcherCycleMutexName, 0)")
	publication := strings.Index(publisher, "if err := publishProtectedTeamCommandAuthority(data);")
	if acquire < 0 || acquire > publication || !strings.Contains(publisher[acquire:publication], "defer lock.Release()") {
		t.Fatal("old publisher does not participate in existing writer guard")
	}
}

func TestWorkerTeamCommandInhibitAdmissionAndCompletionWiring(t *testing.T) {
	data, err := os.ReadFile("apply.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	begin := strings.Index(source, "beginWorkerTeamCommandInhibit(commandAuthorityRoot, request.AttemptID")
	read := strings.Index(source, "commandAuthorityStatus, commandAuthorityErr := commandAuthorityPreflight()")
	lock := strings.Index(source, "mutex, err := acquireWriterMutex(ctx)")
	if begin < 0 || begin > read || read > lock {
		t.Fatal("independent inhibit must precede authority read and writer wait")
	}
	owned := strings.Index(source, "// Mutex ownership is still reversible here.")
	handoff := strings.Index(source, "handoff, handoffErr := prepareManagedHostUpdateHandoff(")
	if owned < 0 || handoff < owned || !strings.Contains(source[owned:handoff], "ensureCommandInhibit()") || !strings.Contains(source[owned:handoff], `if commandInhibit == nil && (commandAuthorityWasReleased || finalCommandAuthorityStatus == "revoked")`) {
		t.Fatal("failed initial begin must be retried before takeover; known released cannot continue without deny")
	}
	if !strings.Contains(source, "if handoffSucceeded && resultErr == nil && completionErr == nil && commandInhibit != nil {") {
		t.Fatal("completion not bound to actual successful handoff")
	}
}

func TestWorkerTeamCommandAuthorityFinalReadSeesLateFirstPublication(t *testing.T) {
	root := t.TempDir()
	status, err := revokeWorkerTeamCommandAuthority(root, workerAuthorityTestOperations())
	if err != nil || status != "absent" {
		t.Fatalf("initial state: %s %v", status, err)
	}
	target := filepath.Join(root, workerTeamCommandAuthorityName)
	if err := os.WriteFile(target, []byte(workerAuthorityTestReleased), 0600); err != nil {
		t.Fatal(err)
	}
	// The apply caller now owns the existing writer mutex. A late declaration
	// is re-read regardless of the initial absent/disabled observation.
	status, err = revokeWorkerTeamCommandAuthority(root, workerAuthorityTestOperations())
	if err != nil || status != "revoked" {
		t.Fatalf("late release retained: %s %v", status, err)
	}
	data, _ := os.ReadFile(target)
	if string(data) != workerTeamCommandAuthorityDisabled {
		t.Fatal("late authority remains eligible")
	}
}
