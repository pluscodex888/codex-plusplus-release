package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

const teamImageSelfGoldenRoot = "../docs/team-image-self-contract-20261002"

func imageSelfGolden(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(teamImageSelfGoldenRoot, name+".json"))
	require.NoError(t, err)
	return raw
}

func TestTeamImageSelfSharedGoldenDigests(t *testing.T) {
	var manifest struct {
		Schema                     string `json:"schema"`
		SyntheticIdentity          bool   `json:"synthetic_identity"`
		NewNativeExecution         bool   `json:"new_native_execution"`
		DatabaseAuthorizationProof bool   `json:"database_authorization_proof"`
		Files                      []struct {
			Path      string `json:"path"`
			Bytes     int    `json:"bytes"`
			SHA256    string `json:"sha256"`
			JCSSHA256 string `json:"jcs_sha256"`
		} `json:"files"`
		SourceFiles []struct {
			Path   string `json:"path"`
			Bytes  int    `json:"bytes"`
			SHA256 string `json:"sha256"`
		} `json:"source_files"`
	}
	require.NoError(t, common.Unmarshal(imageSelfGolden(t, "manifest"), &manifest))
	require.Equal(t, "team-image-self-fixture-manifest/v1", manifest.Schema)
	require.True(t, manifest.SyntheticIdentity)
	require.False(t, manifest.NewNativeExecution)
	require.False(t, manifest.DatabaseAuthorizationProof)
	require.Len(t, manifest.Files, 6)
	require.Len(t, manifest.SourceFiles, 5)
	names := []string{}
	for _, file := range manifest.Files {
		t.Run(file.Path, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(teamImageSelfGoldenRoot, file.Path))
			require.NoError(t, err)
			require.True(t, utf8.Valid(raw))
			require.False(t, bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
			require.False(t, bytes.Contains(raw, []byte("\r")))
			require.True(t, bytes.HasSuffix(raw, []byte("\n")))
			require.Len(t, raw, file.Bytes)
			require.Equal(t, file.SHA256, TeamBytesDigest(raw))
			digest, err := TeamJSONDigest(raw)
			require.NoError(t, err)
			require.Equal(t, file.JCSSHA256, digest, "Go JCS must match the independently generated fixture digest")
		})
		names = append(names, file.Path)
	}
	require.ElementsMatch(t, []string{"policy.json", "binding.json", "request.json", "result.json", "admission.json", "receipt.json"}, names)
	for _, file := range manifest.SourceFiles {
		raw, err := os.ReadFile(filepath.Join(teamImageSelfGoldenRoot, file.Path))
		require.NoError(t, err)
		require.Len(t, raw, file.Bytes)
		require.Equal(t, file.SHA256, TeamBytesDigest(raw), file.Path)
	}
}

func TestTeamImageSelfSharedGoldenMeasurementsAndProvenance(t *testing.T) {
	policyRaw, bindingRaw := imageSelfGolden(t, "policy"), imageSelfGolden(t, "binding")
	policy, spec, err := parseTeamImageSelfPolicy(policyRaw)
	require.NoError(t, err)
	binding, err := parseTeamImageSelfBinding(bindingRaw)
	require.NoError(t, err)
	args, err := parseTeamImageSelfArgs(imageSelfGolden(t, "request"))
	require.NoError(t, err)
	require.Equal(t, TeamBytesDigest(policyRaw), args.PolicyDigest)
	require.Equal(t, args.PolicyDigest, binding.PolicyDigest)
	require.Equal(t, policy.Spec.Path, args.SpecPath)
	require.Equal(t, policy.Spec.SHA256, args.SpecSHA256)
	require.Equal(t, string(verificationGolden(t, "spec")), policy.Spec.Body)
	rawFacts, err := validateTeamImageSelfFacts(binding, policy, spec, TeamBytesDigest(bindingRaw), imageSelfGolden(t, "result"))
	require.NoError(t, err)
	var facts teamImageSelfFacts
	require.NoError(t, common.Unmarshal(rawFacts, &facts))
	require.Equal(t, "pass", facts.Status)
	require.Len(t, facts.Files, 1)
	require.Len(t, facts.Checks, 4)
	require.True(t, teamImageSelfEvidence(rawFacts))
	require.NotContains(t, string(rawFacts), "submission_id")
	_, err = validateTeamImageVerificationFacts(verificationGolden(t, "binding"), imageSelfGolden(t, "result"))
	require.Error(t, err, "self facts cannot satisfy an independent review contract")

	var original struct {
		Facts teamImageVerificationFacts `json:"facts"`
	}
	require.NoError(t, common.Unmarshal(verificationGolden(t, "result"), &original))
	// The validator normalizes the numeric JSON view; raw-byte hashes above
	// remain separate from equality of the complete measurement content.
	require.JSONEq(t, string(mustImageEvidenceJSON(t, original.Facts.Files)), string(mustImageEvidenceJSON(t, facts.Files)))
	require.JSONEq(t, string(mustImageEvidenceJSON(t, original.Facts.Checks)), string(mustImageEvidenceJSON(t, facts.Checks)))
	var measured struct {
		ExitCode int    `json:"actual_exit_code"`
		Stdout   string `json:"stdout"`
	}
	require.NoError(t, common.Unmarshal(verificationGolden(t, "measurement"), &measured))
	require.Zero(t, measured.ExitCode)
	var frame struct {
		Fact struct {
			Source json.RawMessage `json:"source"`
		} `json:"fact"`
	}
	require.NoError(t, common.Unmarshal([]byte(measured.Stdout), &frame))
	require.JSONEq(t, string(frame.Fact.Source), string(facts.Files[0].Observed))
	var asset struct {
		Base64 string `json:"base64"`
		SHA256 string `json:"sha256"`
		Size   int    `json:"size_bytes"`
	}
	require.NoError(t, common.Unmarshal(verificationGolden(t, "asset"), &asset))
	imageBytes, err := base64.StdEncoding.DecodeString(asset.Base64)
	require.NoError(t, err)
	require.Len(t, imageBytes, asset.Size)
	require.Equal(t, asset.SHA256, TeamBytesDigest(imageBytes))
	require.Equal(t, asset.SHA256, binding.Artifacts[0].SHA256)
	image, err := png.Decode(bytes.NewReader(imageBytes))
	require.NoError(t, err)
	require.Equal(t, 3, image.Bounds().Dx())
	require.Equal(t, 2, image.Bounds().Dy())

	var manifest struct {
		Producer struct {
			OperationID string          `json:"operation_id"`
			TaskID      string          `json:"task_id"`
			GrantID     string          `json:"grant_id"`
			Request     json.RawMessage `json:"request"`
			Result      json.RawMessage `json:"result"`
			Digest      string          `json:"result_jcs_sha256"`
		} `json:"synthetic_producer"`
	}
	require.NoError(t, common.Unmarshal(imageSelfGolden(t, "manifest"), &manifest))
	producer := binding.Artifacts[0].Producer
	require.Equal(t, "crop_operation", producer.Kind)
	require.Equal(t, binding.TaskID, producer.TaskID)
	require.Equal(t, binding.GrantID, producer.GrantID)
	require.Equal(t, manifest.Producer.OperationID, producer.OperationID)
	require.Equal(t, manifest.Producer.TaskID, producer.TaskID)
	require.Equal(t, manifest.Producer.GrantID, producer.GrantID)
	require.Equal(t, "operation:"+producer.OperationID, binding.Artifacts[0].EvidenceRef)
	digest, err := TeamJSONDigest(manifest.Producer.Result)
	require.NoError(t, err)
	require.Equal(t, manifest.Producer.Digest, digest)
	require.Equal(t, digest, producer.ResultDigest)
	request := model.TeamDocument(manifest.Producer.Request)
	requestDigest, err := TeamJSONDigest(manifest.Producer.Request)
	require.NoError(t, err)
	_, err = validateTeamImageOperationResult(model.TeamToolOperation{ToolName: "crop_image", RequestJSON: &request, RequestDigest: requestDigest}, manifest.Producer.Result, "completed")
	require.NoError(t, err, "synthetic producer still follows the real crop result wire shape")
}

func TestTeamImageSelfSharedGoldenWireProjection(t *testing.T) {
	bindingRaw, resultRaw := imageSelfGolden(t, "binding"), imageSelfGolden(t, "result")
	binding, err := parseTeamImageSelfBinding(bindingRaw)
	require.NoError(t, err)
	resultDigest, err := TeamJSONDigest(resultRaw)
	require.NoError(t, err)
	frozen := model.TeamDocument(bindingRaw)
	op := model.TeamToolOperation{ID: binding.OperationID, RunID: binding.RunID, TaskID: binding.TaskID, GrantID: binding.GrantID,
		OperationKey: binding.OperationKey, ToolName: teamImageVerificationTool, State: "completed",
		VerificationBindingJSON: &frozen, VerificationBindingDigest: TeamBytesDigest(bindingRaw),
		ResultJSON: model.TeamDocument(resultRaw), ResultDigest: resultDigest}
	admission := TeamImageSelfAdmissionFor(op)
	require.NotNil(t, admission)
	require.Equal(t, bindingRaw, []byte(admission.BindingJSON))
	require.JSONEq(t, string(imageSelfGolden(t, "admission")), string(mustImageEvidenceJSON(t, admission)))
	// These rows are synthetic test data. Calling the real receipt projection
	// verifies its fields and digests, not plan/grant/native execution authority.
	contexts, owner, _ := teamContextFixture(t)
	require.NoError(t, contexts.DB.AutoMigrate(&model.TeamRun{}, &model.TeamToolOperation{}))
	require.NoError(t, contexts.DB.Create(&model.TeamRun{ID: binding.RunID, OwnerKey: teamScopeKey(owner.UserID, owner.AnswerUserID), ClientInstanceID: binding.ClientInstanceID}).Error)
	require.NoError(t, contexts.DB.Create(&op).Error)
	s := TeamRunService{DB: contexts.DB}
	receipt, err := s.ImageSelfToolReceipt(context.Background(), owner, op.ID, binding.ClientInstanceID)
	require.NoError(t, err)
	require.JSONEq(t, string(imageSelfGolden(t, "receipt")), string(mustImageEvidenceJSON(t, receipt)))
	require.Equal(t, resultDigest, receipt.ResultDigest)
}
