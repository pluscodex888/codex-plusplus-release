//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func selfGolden(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "runtime", "test", "fixtures", "team-image-self-v1", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func selfFixture(t *testing.T) teamImageSelfCommand {
	t.Helper()
	review, _ := verificationFixture(t) // Creates actual golden spec/PNG, not authority.
	policy, binding := selfGolden(t, "policy"), selfGolden(t, "binding")
	var b imageSelfBinding
	if decodeImageSelfStrict(binding, &b) != nil {
		t.Fatal("binding fixture")
	}
	var args teamImageSelfInput
	if decodeImageSelfStrict(selfGolden(t, "request"), &args) != nil {
		t.Fatal("request fixture")
	}
	return teamImageSelfCommand{Version: 1, Action: "verify_image_assets", OperationKey: b.OperationKey, OperationID: b.OperationID, Root: review.Root, RootIdentity: review.RootIdentity, ExpiresAtMS: time.Now().Add(25 * time.Second).UnixMilli(),
		Scope:      teamImageSelfScope{b.ProjectID, b.RunID, b.TaskID, b.GrantID, b.ClientInstanceID, b.WorkspaceID, b.WorkspaceEpoch, b.PlanVersion, b.WorkerEpoch, b.InputSnapshotID, b.BundleDigest},
		PolicyBody: string(policy), PolicyDigest: teamNativeDigest(policy), BindingBody: string(binding), BindingDigest: teamNativeDigest(binding), Arguments: args}
}

func selfRun(c teamImageSelfCommand) (bytes.Buffer, error) {
	raw, _ := json.Marshal(c)
	var out bytes.Buffer
	err := runTeamImageSelf(context.Background(), bytes.NewReader(append(raw, '\n')), &out)
	return out, err
}

func TestTeamImageSelfWindowsGoldenAndReviewIsolation(t *testing.T) {
	c := selfFixture(t)
	out, err := selfRun(c)
	if err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Primitive string          `json:"primitive"`
		State     string          `json:"state"`
		Result    json.RawMessage `json:"result"`
	}
	if json.Unmarshal(out.Bytes(), &frame) != nil || frame.State != "completed" || frame.Primitive != teamImageSelfPrimitive {
		t.Fatal(out.String())
	}
	var actual, want any
	json.Unmarshal(frame.Result, &actual)
	json.Unmarshal(selfGolden(t, "result"), &want)
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("golden mismatch: %s", frame.Result)
	}
	for _, forbidden := range []string{"submission_id", "artifacts", "base64", "preview", "test_outcome"} {
		if bytes.Contains(frame.Result, []byte(forbidden)) {
			t.Fatal(forbidden)
		}
	}
	raw, _ := json.Marshal(c)
	var old bytes.Buffer
	if runTeamVerification(context.Background(), bytes.NewReader(raw), &old) == nil || old.Len() != 0 {
		t.Fatal("self entered review primitive")
	}
	var probe bytes.Buffer
	if runTeamImageSelf(context.Background(), strings.NewReader(`{"version":1,"action":"probe"}`), &probe) != nil || !strings.Contains(probe.String(), teamImageSelfPrimitive) {
		t.Fatal(probe.String())
	}
}

func TestTeamImageSelfWindowsStrictBoundaries(t *testing.T) {
	for _, mode := range []string{"owner_scope", "grant", "operation", "policy_sha", "binding_sha", "selector", "same_task_grant", "self_image_source", "coverage", "partial_assets", "casefold", "duplicate", "numeric", "cancel", "expired", "physical_root"} {
		t.Run(mode, func(t *testing.T) {
			c := selfFixture(t)
			var b imageSelfBinding
			json.Unmarshal([]byte(c.BindingBody), &b)
			switch mode {
			case "owner_scope":
				c.Scope.WorkspaceID = "foreign-workspace"
			case "grant":
				c.Scope.GrantID = strings.Repeat("e", 32)
			case "operation":
				c.OperationID = strings.Repeat("e", 32)
			case "policy_sha":
				c.PolicyBody += " "
			case "binding_sha":
				c.BindingBody += " "
			case "selector":
				c.Arguments.SpecPath = "docs/other.json"
			case "same_task_grant":
				b.Artifacts[0].Producer.GrantID = strings.Repeat("e", 32)
			case "self_image_source":
				b.Artifacts[0].Producer = imageSelfProducer{Kind: "image_artifact", TaskID: b.TaskID, ArtifactID: strings.Repeat("e", 32), ModelStepID: strings.Repeat("f", 32), SourceDigest: strings.Repeat("d", 64), LocalCommitID: "commit"}
				b.Artifacts[0].EvidenceRef = "image-artifact:" + strings.Repeat("e", 32)
			case "coverage":
				c.PolicyBody = strings.Replace(c.PolicyBody, `"slice-machine-rules"`, `"foreign-rules"`, 1)
				c.PolicyDigest = teamNativeDigest([]byte(c.PolicyBody))
				c.Arguments.PolicyDigest = c.PolicyDigest
				b.PolicyDigest = c.PolicyDigest
			case "partial_assets":
				b.Artifacts = nil
			case "expired":
				c.ExpiresAtMS = time.Now().Add(-time.Second).UnixMilli()
			case "physical_root":
				id := *c.RootIdentity
				id.File = "1"
				c.RootIdentity = &id
			}
			if mode == "same_task_grant" || mode == "self_image_source" || mode == "coverage" || mode == "partial_assets" {
				raw, _ := json.Marshal(b)
				c.BindingBody = string(raw)
				c.BindingDigest = teamNativeDigest(raw)
			}
			raw, _ := json.Marshal(c)
			switch mode {
			case "casefold":
				raw = bytes.Replace(raw, []byte(`"operation_id":`), []byte(`"Operation_id":`), 1)
			case "duplicate":
				raw = bytes.Replace(raw, []byte(`"version":1`), []byte(`"version":1,"version":1`), 1)
			case "numeric":
				raw = bytes.Replace(raw, []byte(`"plan_version":1`), []byte(`"plan_version":1.000000000000001`), 1)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancel" {
				cancel()
			}
			var out bytes.Buffer
			if err := runTeamImageSelf(ctx, bytes.NewReader(raw), &out); err == nil || out.Len() != 0 {
				t.Fatalf("%s emitted success: %s (%v)", mode, out.String(), err)
			}
		})
	}
}

func TestTeamImageSelfWindowsMeasurementsRemainComplete(t *testing.T) {
	for _, mode := range []string{"asset_missing", "asset_changed", "spec_missing", "spec_changed", "unsupported_format", "source_changed", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			c := selfFixture(t)
			s, b, err := selectTeamImageSelf(c)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "asset_missing" {
				if err = os.Remove(filepath.Join(c.Root, "assets/slice.png")); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "spec_missing" {
				if err = os.Remove(filepath.Join(c.Root, s.policy.Spec.Path)); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "asset_changed" || mode == "unsupported_format" {
				data := []byte("GIF89a changed")
				if err = os.WriteFile(filepath.Join(c.Root, "assets/slice.png"), data, 0600); err != nil {
					t.Fatal(err)
				}
				if mode == "unsupported_format" {
					b.Artifacts[0].SHA256 = teamNativeDigest(data)
				}
			}
			if mode == "spec_changed" {
				if err = os.WriteFile(filepath.Join(c.Root, s.policy.Spec.Path), []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			reads := map[string]int{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f, err := measureTeamImageSelf(ctx, s, b, c.BindingDigest, func(name string, limit int64) ([]byte, []byte, error) {
				reads[name]++
				if name == "assets/slice.png" && mode == "source_changed" && reads[name] > 1 {
					return nil, nil, errTeamVerificationChanged
				}
				if name == "assets/slice.png" && mode == "cancel" {
					cancel()
					return nil, nil, ctx.Err()
				}
				return teamVerificationReadFile(c.Root, name, c.RootIdentity, limit)
			}, ctx.Err)
			if mode == "cancel" {
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := "blocked"
			if mode == "unsupported_format" || mode == "source_changed" {
				want = "inconclusive"
			}
			if f.Status != want || len(f.Files) != 1 || len(f.Checks) != 4 {
				t.Fatal(f)
			}
			for _, check := range f.Checks {
				if check.Actual != nil || check.Status != want {
					t.Fatal("invented passing check", check)
				}
			}
		})
	}
}

func TestTeamImageSelfWindowsLostRootIsNotCompleted(t *testing.T) {
	for _, mode := range []string{"missing", "file", "directory"} {
		t.Run(mode, func(t *testing.T) {
			c := selfFixture(t)
			// Only rename this test's exact t.TempDir inside the authorized scratch root.
			requireNativeTestTempRoot(t)
			root, err := filepath.Abs(c.Root)
			if err != nil {
				t.Fatal(err)
			}
			relative, err := filepath.Rel(os.TempDir(), root)
			if err != nil || relative == "." || relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				t.Fatal("test root escaped the authorized scratch root")
			}
			moved := root + "-self-fixture"
			if err = os.Rename(root, moved); err != nil {
				t.Fatal(err)
			}
			defer func() {
				// The replacement is an empty directory or one exact regular file.
				if mode != "missing" {
					if err := os.Remove(root); err != nil {
						t.Error(err)
					}
				}
				if err := os.Rename(moved, root); err != nil {
					t.Error(err)
				}
			}()
			if mode == "file" {
				err = os.WriteFile(root, []byte("replacement"), 0600)
			}
			if mode == "directory" {
				err = os.Mkdir(root, 0700)
			}
			if err != nil {
				t.Fatal(err)
			}
			out, err := selfRun(c)
			var rootFailure *teamVerificationRootError
			if err == nil || !errors.As(err, &rootFailure) || out.Len() != 0 {
				t.Fatalf("lost root became a terminal report: %s (%v)", out.String(), err)
			}
		})
	}
}
