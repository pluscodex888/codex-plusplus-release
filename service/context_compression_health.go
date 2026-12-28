package service

import (
	"context"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

type CompressionAttemptHealth struct {
	State      string `json:"state"`
	Reason     string `json:"reason"`
	ObservedAt int64  `json:"observed_at"`
	Scored     int    `json:"scored"`
	Applied    int    `json:"applied"`
	Retained   int    `json:"retained"`
	Rejected   int    `json:"rejected"`
}

var compressionHealthRuntime struct {
	sync.RWMutex
	last    *CompressionAttemptHealth
	problem *CompressionAttemptHealth
}

// This observes the existing synchronous result only. It neither performs
// inference nor changes the returned summary, admission, billing or retries.
func recordCompressionHealth(report contextsummary.LinguaReport, workerReason string) {
	value := CompressionAttemptHealth{State: "retained", Reason: "no_reduction", ObservedAt: time.Now().UnixMilli(),
		Scored: report.Scored, Applied: report.Compressed, Retained: report.Fallback, Rejected: report.Rejected}
	switch {
	case report.State == "unavailable":
		value.State, value.Reason = "unavailable", "worker_unavailable"
	case report.State == "rejected" || report.Rejected > 0:
		value.State, value.Reason = "fallback", "candidate_rejected"
	case workerReason == "inference_failed":
		value.State, value.Reason = "fallback", "scoring_failed"
	case workerReason == "forced_content_not_preserved" || workerReason == "invalid_model_output":
		value.State, value.Reason = "fallback", "candidate_rejected"
	case report.Candidates == 0:
		value.State, value.Reason = "skipped", "no_candidates"
	case report.Compressed > 0:
		value.State, value.Reason = "applied", "reduction_observed"
	}
	compressionHealthRuntime.Lock()
	defer compressionHealthRuntime.Unlock()
	compressionHealthRuntime.last = &value
	if value.State == "unavailable" || value.State == "fallback" {
		compressionHealthRuntime.problem = &value
	}
}

type CompressionHealth struct {
	ObservedAt       int64                     `json:"observed_at"`
	Configuration    string                    `json:"configuration"`
	LastAttempt      *CompressionAttemptHealth `json:"last_attempt"`
	LastProblem      *CompressionAttemptHealth `json:"last_problem"`
	CommonGeneration CommonGenerationHealth    `json:"common_generation"`
	GPTNative        CompressionNativeConfig   `json:"gpt_native"`
	Recording        CompressionRecording      `json:"recording"`
	Samples          CompressionHealthSamples  `json:"samples"`
}

type CompressionNativeConfig struct {
	PrimaryEnabled bool `json:"primary_enabled"`
	CaptureEnabled bool `json:"capture_enabled"`
}

type CompressionRecording struct {
	State     string                             `json:"state"`
	SamplePPM uint32                             `json:"sample_ppm"`
	Counters  *ContextCompressionEvaluationStats `json:"counters"`
}

type CompressionHealthSamples struct {
	State             string `json:"state"`
	WindowHours       int    `json:"window_hours"`
	Limit             int    `json:"limit"`
	Observed          int    `json:"observed"`
	Fallback          int    `json:"fallback"`
	QualityEvaluated  int    `json:"quality_evaluated"`
	QualityFailed     int    `json:"quality_failed"`
	LatestAt          *int64 `json:"latest_at"`
	LatestProblemAt   *int64 `json:"latest_problem_at"`
	LatestProblemCode string `json:"latest_problem_code"`
}

// No outbound health probe is made by an admin page. Configuration and actual
// attempts are separate; no observation or scorer success proves recall quality.
func GetContextCompressionHealth(ctx context.Context) CompressionHealth {
	now := time.Now()
	result := CompressionHealth{ObservedAt: now.UnixMilli(), Configuration: "unconfigured",
		Samples: CompressionHealthSamples{State: "unknown", WindowHours: 24, Limit: 100}}
	endpoint := strings.TrimSpace(os.Getenv("CONTEXT_COMPRESSION_ENDPOINT"))
	if endpoint != "" {
		result.Configuration = "invalid"
		u, err := url.Parse(endpoint)
		if err == nil && u.Scheme == "http" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.Path == "/compress" {
			ip := net.ParseIP(u.Hostname())
			if ip != nil && ip.IsLoopback() && strings.TrimSpace(os.Getenv("CONTEXT_COMPRESSION_TOKEN")) != "" {
				result.Configuration = "configured"
			}
		}
	}
	result.GPTNative = CompressionNativeConfig{
		PrimaryEnabled: operation_setting.IsGPTNativeDualEnabled() && !strings.EqualFold(strings.TrimSpace(os.Getenv("CONTEXT_SUMMARY_GPT_NATIVE_PRIMARY_ENABLED")), "false"),
		CaptureEnabled: os.Getenv("CONTEXT_SUMMARY_NATIVE_CHECKPOINT_ENABLED") == "1" && os.Getenv("CONTEXT_SUMMARY_NATIVE_CHECKPOINT_DISABLED") != "1",
	}
	compressionHealthRuntime.RLock()
	if compressionHealthRuntime.last != nil {
		copy := *compressionHealthRuntime.last
		result.LastAttempt = &copy
	}
	if compressionHealthRuntime.problem != nil {
		copy := *compressionHealthRuntime.problem
		result.LastProblem = &copy
	}
	compressionHealthRuntime.RUnlock()
	result.CommonGeneration = commonGenerationHealthSnapshot()
	enabled, ppm, valid := compressionEvaluationRecordingConfig(os.Getenv("CONTEXT_COMPRESSION_EVAL_ENABLED"), os.Getenv("CONTEXT_COMPRESSION_EVAL_SAMPLE_PPM"))
	result.Recording = CompressionRecording{State: "inactive", SamplePPM: ppm}
	if !valid {
		result.Recording.State = "invalid"
	} else if !enabled || ppm == 0 {
		result.Recording.State = "disabled"
	} else if r := compressionEvaluationOnline.Load(); r != nil {
		stats := r.writer.Stats()
		result.Recording.State, result.Recording.SamplePPM, result.Recording.Counters = "active", r.ppm, &stats
	}
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := model.ReadContextCompressionHealthSamples(readCtx, now)
	if err != nil {
		return result // Unknown is not zero observations or a passing assessment.
	}
	result.Samples.State = "observed"
	result.Samples.Observed = len(rows)
	for _, row := range rows {
		if result.Samples.LatestAt == nil {
			stamp := row.CreatedAt
			result.Samples.LatestAt = &stamp
		}
		problemAt, problemCode := int64(0), ""
		if row.Status == "failed" || row.ReasonCode == "candidate_rejected" || row.ReasonCode == "inference_failed" || row.Status == "fallback" && row.ReasonCode != "no_reduction" && row.ReasonCode != "protected_retained" {
			result.Samples.Fallback++
			problemAt, problemCode = row.CreatedAt, "scoring_fallback"
			if row.ReasonCode == "candidate_rejected" {
				problemCode = "candidate_rejected"
			}
		}
		if row.QualityStatus == "evaluated" && row.QualityPassed != nil {
			result.Samples.QualityEvaluated++
			if !*row.QualityPassed {
				result.Samples.QualityFailed++
				problemAt, problemCode = row.CreatedAt, "quality_failed"
				if row.EvaluatedAt != nil {
					problemAt = *row.EvaluatedAt
				}
			}
		}
		if problemAt > 0 && (result.Samples.LatestProblemAt == nil || problemAt > *result.Samples.LatestProblemAt) {
			result.Samples.LatestProblemAt, result.Samples.LatestProblemCode = &problemAt, problemCode
		}
	}
	return result
}
