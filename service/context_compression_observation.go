package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"gorm.io/gorm"
)

type compressionEvaluationRecorder struct {
	writer *ContextCompressionEvaluationWriter
	ppm    uint32
}

var compressionEvaluationOnline atomic.Pointer[compressionEvaluationRecorder]

// Start only after normal database readiness. This observes existing work; it
// does not translate, summarize, rescore, or enable another inference path.
// Default: one percent of eligible JSON scoring calls, queue capacity 128.
func StartContextCompressionEvaluationRecording(db *gorm.DB) func() {
	noop := func() {}
	if db == nil || strings.TrimSpace(os.Getenv("CONTEXT_COMPRESSION_ENDPOINT")) == "" {
		return noop
	}
	enabled, ppm, valid := compressionEvaluationRecordingConfig(os.Getenv("CONTEXT_COMPRESSION_EVAL_ENABLED"), os.Getenv("CONTEXT_COMPRESSION_EVAL_SAMPLE_PPM"))
	if !valid {
		common.SysLog("context_compression_evaluation recording_disabled invalid_config")
		return noop
	}
	if !enabled || ppm == 0 {
		return noop
	}
	w, err := NewContextCompressionEvaluationWriter(model.NewContextCompressionEvaluationStore(db), 128, 2*time.Second)
	if err != nil {
		common.SysLog("context_compression_evaluation recording_disabled writer_unavailable")
		return noop
	}
	r := &compressionEvaluationRecorder{writer: w, ppm: ppm}
	if !compressionEvaluationOnline.CompareAndSwap(nil, r) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = w.Close(ctx)
		return noop
	}
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				logCompressionEvaluationStats(w, "running")
			case <-stop:
				return
			}
		}
	}()
	common.SysLog(fmt.Sprintf("context_compression_evaluation recording_started sample_ppm=%d arm=en_summary", ppm))
	var once sync.Once
	return func() {
		once.Do(func() {
			compressionEvaluationOnline.CompareAndSwap(r, nil)
			close(stop)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			state := "drained"
			if w.Close(ctx) != nil {
				state = "drain_incomplete"
			}
			logCompressionEvaluationStats(w, state)
		})
	}
}

func compressionEvaluationRecordingConfig(enabledRaw, ppmRaw string) (bool, uint32, bool) {
	enabled, ppm := true, uint64(10000)
	var err error
	if enabledRaw != "" {
		enabled, err = strconv.ParseBool(enabledRaw)
		if err != nil {
			return false, 0, false
		}
	}
	if ppmRaw != "" {
		ppm, err = strconv.ParseUint(ppmRaw, 10, 32)
		if err != nil || ppm > 1000000 {
			return false, 0, false
		}
	}
	return enabled, uint32(ppm), true
}

func logCompressionEvaluationStats(w *ContextCompressionEvaluationWriter, state string) {
	s := w.Stats()
	common.SysLog(fmt.Sprintf("context_compression_evaluation state=%s queued=%d persisted=%d failed=%d dropped=%d", state, s.Queued, s.Persisted, s.Failed, s.Dropped))
}

func sampledCompressionEvaluation() (*compressionEvaluationRecorder, string) {
	r := compressionEvaluationOnline.Load()
	if r == nil || r.ppm == 0 {
		return nil, ""
	}
	var nonce [20]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, ""
	}
	if binary.BigEndian.Uint32(nonce[:4])%1000000 >= r.ppm {
		return nil, ""
	}
	return r, "online-" + hex.EncodeToString(nonce[4:])
}

type observedEnglishCompressor struct {
	inner           contextsummary.EnglishCompressor
	model, revision string
	scorerRan       bool
	problemReason   string
}

func (o *observedEnglishCompressor) Compress(ctx context.Context, segments []contextsummary.LinguaSegment) (contextsummary.LinguaResponse, error) {
	result, err := o.inner.Compress(ctx, segments)
	if err == nil {
		o.model, o.revision = result.Model, result.Revision
		for _, segment := range result.Segments {
			o.scorerRan = o.scorerRan || segment.ScorerRan
			switch segment.ReasonCode {
			case "inference_failed", "forced_content_not_preserved", "invalid_model_output":
				o.problemReason = segment.ReasonCode
			}
		}
	}
	return result, err
}

func compressionObservationSHA(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Records the exact JSON returned by this scoring stage. It is not a claim
// that a downstream publisher accepted it, nor a quality evaluation. Queue
// entries contain metadata only; all text remains on the synchronous stack.
func (r *compressionEvaluationRecorder) record(runID string, original, final []byte, report contextsummary.LinguaReport, scorer *observedEnglishCompressor, elapsed time.Duration) {
	if r == nil || scorer == nil {
		return
	}
	status, reason := "retained", "no_reduction"
	if len(final) < len(original) && compressionObservationSHA(final) != compressionObservationSHA(original) {
		status, reason = "applied", "scored"
	} else if report.State == "unavailable" || report.State == "rejected" {
		status, reason = "fallback", "inference_failed"
	} else if report.Candidates == 0 {
		reason = "protected_retained"
	}
	// Preserve operational failures in the sampled durable metadata, including a
	// rejected segment alongside other successfully shortened segments.
	if report.State == "rejected" || report.Rejected > 0 || scorer.problemReason == "forced_content_not_preserved" || scorer.problemReason == "invalid_model_output" {
		reason = "candidate_rejected"
		if status != "applied" {
			status = "fallback"
		}
	} else if scorer.problemReason == "inference_failed" {
		reason = "inference_failed"
		if status != "applied" {
			status = "fallback"
		}
	}
	modelName, revision := scorer.model, scorer.revision
	if modelName == "" {
		modelName = "unknown"
	}
	if revision == "" {
		revision = "unknown"
	}
	outputBytes, wallMS := int64(len(final)), elapsed.Milliseconds()
	arm := model.ContextCompressionArm{Arm: "en_summary", InputSHA256: compressionObservationSHA(original), OutputSHA256: compressionObservationSHA(final), InputBytes: int64(len(original)), OutputBytes: &outputBytes, WallMS: &wallMS, Status: status, ReasonCode: reason, ScorerRan: scorer.scorerRan}
	input := model.ContextCompressionComparison{RunID: runID, SampleSHA256: arm.InputSHA256, SampleMode: "production_shadow", TargetRatePPM: 800000, PipelineVersion: "english_summary_json_v1", Model: modelName, ModelRevision: revision, Tokenizer: "unmeasured", Arms: []model.ContextCompressionArm{arm}}
	// A digest of this metadata receipt, not an invented retained source file.
	metadata, err := common.Marshal(struct {
		Observation model.ContextCompressionComparison
		Report      contextsummary.LinguaReport
	}{input, report})
	if err != nil {
		return
	}
	input.SourceEvidenceSHA256 = compressionObservationSHA(metadata)
	code := r.writer.TrySubmitObservation(input)
	if code == "invalid" || code == "closed" {
		common.SysLog("context_compression_evaluation observation_not_queued " + code)
	}
	// Queue-full and failed writes are visible in periodic/shutdown counters;
	// neither is reported as persisted, and neither changes the business result.
}
