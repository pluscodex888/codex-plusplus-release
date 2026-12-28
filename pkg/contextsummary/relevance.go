package contextsummary

import (
	"math"
	"sort"
	"strings"
	"time"
)

const MaxRelevanceScore = 10000
const MaxRelevanceUserEvents = 16

// RelevanceTerm is a normalized semantic assertion, never a raw word count.
// Entity is a stable domain identity; Relation must name a meaningful property.
// Value contains a non-secret value/identity, or a controlled secret reference.
type RelevanceTerm struct {
	Entity   string
	Relation string
	Value    string
	Negated  bool
}

type RelevanceEventKind string

const (
	RelevanceOriginalUser       RelevanceEventKind = "original_user"
	RelevanceAuthorizedProgress RelevanceEventKind = "authorized_progress"
	RelevanceModel              RelevanceEventKind = "model"
	RelevanceSummary            RelevanceEventKind = "summary"
	RelevanceLog                RelevanceEventKind = "log"
	RelevanceRetry              RelevanceEventKind = "retry"
	RelevanceQuote              RelevanceEventKind = "quote"
)

// OriginalEventID is resolved at authenticated ingestion, not assigned by a
// summarizer. Copies/edits/retries of one original event retain its identity;
// actual distinct progress receipts have distinct original event identities.
type RelevanceEvent struct {
	SourceEventID   string
	OriginalEventID string
	Kind            RelevanceEventKind
	Term            RelevanceTerm
	At              time.Time
}

type RelevanceDisposition string

const (
	RelevanceCurrent    RelevanceDisposition = "current"
	RelevanceCanceled   RelevanceDisposition = "canceled"
	RelevanceSuperseded RelevanceDisposition = "superseded"
)

// RelevanceRecord is a projection of existing current authority. Callers must
// resolve scope, revision and cancellation before scoring. These fields are
// not accepted from generated summaries and never become a second ledger.
type RelevanceRecord struct {
	Ref             string
	Scope           string
	TaskID          string
	Revision        uint64
	CurrentRevision uint64
	Disposition     RelevanceDisposition
	Terms           []RelevanceTerm
	Events          []RelevanceEvent
}

type RelevanceQuery struct {
	Scope        string
	TaskID       string
	ExplicitRefs []string
	Terms        []RelevanceTerm
}

type RelevanceBreakdown struct {
	Explicit           int
	Task               int
	Semantic           int
	ExactMatches       int
	RelationMatches    int
	EntityMatches      int
	Frequency          int
	Recency            int
	DistinctUserEvents int
	LatestActivityAt   time.Time
}

type RelevanceScore struct {
	Ref   string
	Score int
	// Eligible means usable ranking metadata, never execution permission.
	Eligible  bool
	Reason    string
	Breakdown RelevanceBreakdown
}

// DeriveRelevance returns deterministic retrieval/precision priorities only.
// It never changes task state, grants permission, refreshes TTL, deletes data
// or authorizes sending a request. Missing/unusable metadata has zero weight;
// callers retain source coverage and exact protected records independently.
// An explicitly selected ref outranks a selected task, which outranks every
// unselected task even at maximum frequency. Canceled/stale records stay zero.
// The 7-day half-life/30-day cutoff are ranking heuristics, not retention rules.
func DeriveRelevance(query RelevanceQuery, records []RelevanceRecord, now time.Time) []RelevanceScore {
	if len(records) > MaxSourceRecords || len(query.Terms) > 32 || len(query.ExplicitRefs) > MaxSourceRecords {
		return nil // No weights; never truncate the caller's source collection.
	}
	explicit := make(map[string]bool, len(query.ExplicitRefs))
	for _, ref := range query.ExplicitRefs {
		explicit[ref] = true
	}
	refs := make(map[string]int, len(records))
	for _, record := range records {
		if record.Scope == query.Scope {
			refs[record.Ref]++
		}
	}
	result := make([]RelevanceScore, 0, len(records))
	for _, record := range records {
		score := RelevanceScore{Ref: record.Ref}
		switch {
		case strings.TrimSpace(query.Scope) == "" || now.IsZero():
			score.Reason = "invalid_query"
		case record.Scope != query.Scope:
			score.Reason = "outside_scope"
		case record.Ref == "" || refs[record.Ref] != 1:
			score.Reason = "ambiguous_reference"
		case record.Disposition == RelevanceCanceled || record.Disposition == RelevanceSuperseded:
			score.Reason = string(record.Disposition)
		case record.Disposition != RelevanceCurrent || record.Revision == 0 || record.CurrentRevision == 0:
			score.Reason = "unresolved_authority"
		case record.Revision != record.CurrentRevision:
			score.Reason = "stale_revision"
		case len(record.Terms) > 32 || len(record.Events) > MaxSourceRecords:
			score.Reason = "metadata_limit"
		default:
			score.Eligible, score.Reason = true, "derived_only"
			if query.TaskID != "" && record.TaskID == query.TaskID {
				score.Breakdown.Task = 6000
			}
			terms := make(map[RelevanceTerm]bool, len(record.Terms))
			for _, term := range record.Terms {
				if normalized, ok := meaningfulRelevanceTerm(term); ok {
					terms[normalized] = true
				}
			}
			queryTerms := make(map[RelevanceTerm]bool, len(query.Terms))
			for _, term := range query.Terms {
				if normalized, ok := meaningfulRelevanceTerm(term); ok {
					queryTerms[normalized] = true
				}
			}
			for term := range queryTerms {
				best := 0
				for candidate := range terms {
					if candidate.Entity != term.Entity {
						continue
					}
					best = max(best, 100)
					if candidate.Relation == term.Relation && candidate.Negated == term.Negated {
						best = max(best, 500)
						if candidate.Value == term.Value {
							best = 1000
						}
					}
				}
				switch best {
				case 1000:
					score.Breakdown.ExactMatches++
				case 500:
					score.Breakdown.RelationMatches++
				case 100:
					score.Breakdown.EntityMatches++
				}
				score.Breakdown.Semantic = min(2000, score.Breakdown.Semantic+best)
			}
			// Frequency/time qualify structured relevant evidence. They cannot
			// turn repeated unrelated prose into a meaningful query match.
			if explicit[record.Ref] || score.Breakdown.Task > 0 || score.Breakdown.Semantic > 0 || len(query.Terms) == 0 {
				seen := map[string]bool{}
				activity := map[string]time.Time{}
				for _, event := range record.Events {
					term, valid := meaningfulRelevanceTerm(event.Term)
					if !valid || !terms[term] || event.SourceEventID == "" || event.OriginalEventID == "" || event.At.IsZero() || event.At.After(now) {
						continue
					}
					if event.Kind != RelevanceOriginalUser && event.Kind != RelevanceAuthorizedProgress {
						continue
					}
					if event.Kind == RelevanceOriginalUser {
						seen[event.OriginalEventID] = true
					}
					key := string(event.Kind) + ":" + event.OriginalEventID
					// Re-uploading the same event with a later observation time
					// cannot freshen its real activity or add another mention.
					if prior, exists := activity[key]; !exists || event.At.Before(prior) {
						activity[key] = event.At
					}
				}
				for _, at := range activity {
					if at.After(score.Breakdown.LatestActivityAt) {
						score.Breakdown.LatestActivityAt = at
					}
				}
				score.Breakdown.DistinctUserEvents = min(MaxRelevanceUserEvents, len(seen))
				score.Breakdown.Frequency = int(math.Round(1000 * math.Log1p(float64(score.Breakdown.DistinctUserEvents)) / math.Log1p(MaxRelevanceUserEvents)))
				age := now.Sub(score.Breakdown.LatestActivityAt)
				if !score.Breakdown.LatestActivityAt.IsZero() && age >= 0 && age <= 30*24*time.Hour {
					score.Breakdown.Recency = int(math.Round(500 * math.Exp2(-float64(age)/float64(7*24*time.Hour))))
				}
			}
			score.Score = score.Breakdown.Task + score.Breakdown.Semantic + score.Breakdown.Frequency + score.Breakdown.Recency
			if explicit[record.Ref] {
				score.Breakdown.Explicit = MaxRelevanceScore - score.Score
				score.Score = MaxRelevanceScore
			}
		}
		result = append(result, score)
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Score != result[j].Score {
			return result[i].Score > result[j].Score
		}
		return result[i].Ref < result[j].Ref
	})
	return result
}

func meaningfulRelevanceTerm(term RelevanceTerm) (RelevanceTerm, bool) {
	term.Entity, term.Relation, term.Value = strings.TrimSpace(term.Entity), strings.TrimSpace(term.Relation), strings.TrimSpace(term.Value)
	if term.Entity == "" || term.Value == "" || len(term.Entity) > 256 || len(term.Value) > 1024 {
		return RelevanceTerm{}, false
	}
	switch term.Relation {
	case "goal", "state", "owner", "priority", "depends_on", "decision", "reason", "constraint", "technology", "deployment", "thread", "resource":
		return term, true
	default:
		return RelevanceTerm{}, false
	}
}
