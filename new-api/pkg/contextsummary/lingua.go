package contextsummary

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

// LinguaClient only talks to an explicitly configured local inference worker.
// It has no provider credentials, retries, redirects, file reads or model calls.
type LinguaClient struct {
	Endpoint string
	Token    string
	Client   *http.Client
}

type LinguaSegment struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type LinguaResult struct {
	ID               string `json:"id"`
	Text             string `json:"text"`
	OriginTokens     int    `json:"origin_tokens"`
	CompressedTokens int    `json:"compressed_tokens"`
	Status           string `json:"status"`
	ReasonCode       string `json:"reason_code"`
	ScorerRan        bool   `json:"scorer_ran"`
}

type LinguaResponse struct {
	SchemaVersion int            `json:"schema_version"`
	Model         string         `json:"model"`
	Revision      string         `json:"revision"`
	Segments      []LinguaResult `json:"segments"`
}

type EnglishCompressor interface {
	Compress(context.Context, []LinguaSegment) (LinguaResponse, error)
}

// LinguaReport contains counters only; neither text nor worker error bodies may
// be logged. Skipped/unavailable is not reported as a successful compression.
type LinguaReport struct {
	State       string
	Candidates  int
	Compressed  int
	BytesBefore int
	BytesAfter  int
	Scored      int
	Fallback    int
	Rejected    int
}

var errLinguaUnavailable = errors.New("context_lingua_unavailable")
var linguaTokens = regexp.MustCompile(`[\p{L}\p{N}_]+|[^\s\p{L}\p{N}_]`)
var linguaHTTPTransport = &http.Transport{Proxy: nil, MaxIdleConns: 4, MaxIdleConnsPerHost: 2, IdleConnTimeout: time.Minute}

func (c LinguaClient) Compress(ctx context.Context, segments []LinguaSegment) (LinguaResponse, error) {
	var out LinguaResponse
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/compress" {
		return out, errLinguaUnavailable
	}
	// A literal loopback address avoids DNS rebinding and accidentally exporting
	// conversation text to a configured public URL. Remote inference is not this API.
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() || len(segments) == 0 || len(segments) > 128 {
		return out, errLinguaUnavailable
	}
	request := struct {
		SchemaVersion int             `json:"schema_version"`
		Segments      []LinguaSegment `json:"segments"`
		Rate          float64         `json:"rate"`
		ForceTokens   []string        `json:"force_tokens"`
	}{1, segments, 0.8, []string{".", ",", ":", ";", "!", "?", "not", "no", "never", "only", "unless", "if", "before", "after"}}
	raw, err := common.Marshal(request)
	if err != nil || len(raw) > 64<<10 {
		return out, errLinguaUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(raw))
	if err != nil {
		return out, errLinguaUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	client := http.Client{Timeout: 30 * time.Second, Transport: linguaHTTPTransport}
	if c.Client != nil {
		client = *c.Client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return out, errLinguaUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return out, errLinguaUnavailable
	}
	result, err := io.ReadAll(io.LimitReader(response.Body, (128<<10)+1))
	if err != nil || len(result) > 128<<10 || common.DecodeJsonStrict(result, &out) != nil ||
		out.SchemaVersion != 1 || out.Model == "" || out.Revision == "" || len(out.Segments) != len(segments) {
		return LinguaResponse{}, errLinguaUnavailable
	}
	for i, value := range out.Segments {
		if value.ID != segments[i].ID || !utf8.ValidString(value.Text) || strings.TrimSpace(value.Text) == "" ||
			value.OriginTokens <= 0 || value.CompressedTokens <= 0 || value.CompressedTokens > value.OriginTokens {
			return LinguaResponse{}, errLinguaUnavailable
		}
		if !validLinguaResult(value, segments[i].Text) {
			return LinguaResponse{}, errLinguaUnavailable
		}
	}
	return out, nil
}

// CompressEnglishBody never sends exact literals, protected relations or
// provenance to a scorer. Every structured collection is considered, so a
// long English decision, uncertainty, or omission is not silently left out
// merely because it is not a background fact. Old zh/mixed bodies remain
// readable without migration.
// Model availability and rejected candidates preserve the original valid body.
func CompressEnglishBody(ctx context.Context, body *Body, compressor EnglishCompressor) (*Body, LinguaReport) {
	report := LinguaReport{State: "skipped"}
	if body == nil || compressor == nil {
		report.State = "disabled"
		return body, report
	}
	if !strings.EqualFold(body.Language, "en") && !strings.HasPrefix(strings.ToLower(body.Language), "en-") {
		return body, report
	}
	type factCollection struct {
		name string
		list []Fact
	}
	collections := []factCollection{
		{name: "background", list: body.BackgroundFacts},
		{name: "decision", list: body.Decisions},
		{name: "uncertainty", list: body.Uncertainties},
		{name: "omitted", list: body.OmittedDetails},
	}
	var input []LinguaSegment
	for _, collection := range collections {
		for i, fact := range collection.list {
			if CanCompressEnglishText(fact.Text) && len(input) < 128 {
				id := strconv.Itoa(i)
				if collection.name != "background" {
					id = collection.name + ":" + id
				}
				input = append(input, LinguaSegment{ID: id, Text: fact.Text})
			}
		}
	}
	report.Candidates = len(input)
	if len(input) == 0 {
		return body, report
	}
	response, err := compressor.Compress(ctx, input)
	if err != nil || ctx.Err() != nil {
		report.State = "unavailable"
		return body, report
	}
	if len(response.Segments) != len(input) {
		report.State = "rejected"
		return body, report
	}
	// Reconstruct the same schema. The scorer cannot invent facts, change their
	// source_refs, or touch an ineligible collection, even if its output is malformed.
	next := *body
	// Preserve the distinction between a valid empty JSON array and null when
	// the body is serialized again. ParseV2 accepts only arrays, so turning an
	// empty collection into nil here can add bytes ("null" vs "[]") and erase a
	// real scorer reduction at the JSON boundary.
	next.BackgroundFacts = cloneFacts(body.BackgroundFacts)
	next.Decisions = cloneFacts(body.Decisions)
	next.Uncertainties = cloneFacts(body.Uncertainties)
	next.OmittedDetails = cloneFacts(body.OmittedDetails)
	for i, original := range input {
		candidate := response.Segments[i]
		if candidate.ScorerRan {
			report.Scored++
		}
		if candidate.ID != original.ID || !validLinguaResult(candidate, original.Text) {
			report.Rejected++
			report.Fallback++
			continue
		}
		if candidate.Status != "applied" {
			report.Fallback++
			continue
		}
		projected, safe, reduced := evaluateBackgroundProjection(original.Text, candidate.Text)
		if !safe {
			report.Rejected++
			report.Fallback++
			continue
		}
		if !reduced {
			report.Fallback++
			continue
		}
		collection, indexText, found := strings.Cut(original.ID, ":")
		if !found {
			collection, indexText = "background", original.ID
		}
		index, parseErr := strconv.Atoi(indexText)
		if parseErr != nil {
			report.Rejected++
			report.Fallback++
			continue
		}
		var target []Fact
		switch collection {
		case "background":
			target = next.BackgroundFacts
		case "decision":
			target = next.Decisions
		case "uncertainty":
			target = next.Uncertainties
		case "omitted":
			target = next.OmittedDetails
		default:
			report.Rejected++
			report.Fallback++
			continue
		}
		if index < 0 || index >= len(target) {
			report.Rejected++
			report.Fallback++
			continue
		}
		target[index].Text = projected
		report.Compressed++
		report.BytesBefore += len(original.Text)
		report.BytesAfter += len(projected)
	}
	if report.Compressed == 0 {
		report.State = "unchanged"
		return body, report
	}
	report.State = "compressed"
	return &next, report
}

func cloneFacts(facts []Fact) []Fact {
	if facts == nil {
		return nil
	}
	return append([]Fact{}, facts...)
}

func validLinguaResult(value LinguaResult, original string) bool {
	if value.OriginTokens <= 0 || value.CompressedTokens <= 0 || value.CompressedTokens > value.OriginTokens {
		return false
	}
	switch value.Status {
	case "applied":
		return value.ScorerRan && value.ReasonCode == "compressed" && len(value.Text) < len(original) && value.CompressedTokens < value.OriginTokens
	case "skipped":
		return !value.ScorerRan && (value.ReasonCode == "short_segment" || value.ReasonCode == "rate_one") &&
			value.Text == original && value.CompressedTokens == value.OriginTokens
	case "fallback":
		switch value.ReasonCode {
		case "no_reduction", "forced_content_not_preserved", "invalid_model_output", "inference_failed":
			return value.Text == original && value.CompressedTokens == value.OriginTokens
		}
	}
	return false
}

// A model deletion is a proposal, not a semantic-equivalence proof. Project its
// actual selections onto the immutable original: retain all content words,
// relations, quantities, punctuation and their ordering. Only a complete known
// narrative preamble and proposed definite-article deletions may be adopted.
// Indefinite articles remain exact ("a few", "a dozen", letter "a", etc.).
func safeBackgroundProjection(original, candidate string) (string, bool) {
	text, _, reduced := evaluateBackgroundProjection(original, candidate)
	return text, reduced
}

// A valid proposal may contain no deletion that this policy permits adopting.
// Restoring all proposed deletions leaves the original safe and unchanged; it
// is no reduction, rather than a failed safety check. Keep both outcomes apart
// without relaxing any admission, token-order, or protected-content rule.
func evaluateBackgroundProjection(original, candidate string) (text string, safe, reduced bool) {
	if !CanCompressEnglishText(original) || !extractiveReduction(original, candidate) {
		return original, false, false
	}
	base := original
	prefixBytes := 0
	for _, prefix := range []string{
		"The following is background information. ",
		"The following background information is provided for context. ",
		"The background discussion notes that ",
	} {
		if strings.HasPrefix(original, prefix) && linguaTokenSelection(strings.TrimPrefix(original, prefix), candidate) != nil {
			base, prefixBytes = strings.TrimPrefix(original, prefix), len(prefix)
			break
		}
	}
	selected := linguaTokenSelection(base, candidate)
	if selected == nil {
		return original, false, false
	}
	spans := linguaTokens.FindAllStringIndex(base, -1)
	var out strings.Builder
	position := 0
	removed := prefixBytes > 0
	for i, span := range spans {
		word := base[span[0]:span[1]]
		if selected[i] || (word != "the" && word != "The") || i+1 >= len(spans) {
			continue
		}
		// Delete an article only when separated from its following word by
		// whitespace. Preserve punctuation/line boundaries and original casing.
		gap := base[span[1]:spans[i+1][0]]
		if gap == "" || strings.TrimSpace(gap) != "" || strings.ContainsAny(gap, "\r\n") ||
			(word == "The" && !neutralEnglishSentenceOpener(base, span[0], word)) {
			continue
		}
		nextToken := base[spans[i+1][0]:spans[i+1][1]]
		if nextToken == "" || nextToken[0] < 'A' || nextToken[0] > 'z' {
			continue
		}
		out.WriteString(base[position:span[0]])
		position = spans[i+1][0]
		removed = true
	}
	out.WriteString(base[position:])
	result := out.String()
	if !removed {
		return original, true, false
	}
	if !extractiveReduction(original, result) {
		return original, false, false
	}
	return result, true, true
}

// The scorer may remove words but may not add, reorder or change their casing.
// Returning indices lets the safety projection retain every unapproved removal.
func linguaTokenSelection(original, candidate string) []bool {
	before, after := linguaTokens.FindAllString(original, -1), linguaTokens.FindAllString(candidate, -1)
	selected := make([]bool, len(before))
	pos := 0
	for _, word := range after {
		for pos < len(before) && before[pos] != word {
			pos++
		}
		if pos == len(before) {
			return nil
		}
		selected[pos] = true
		pos++
	}
	return selected
}

func extractiveReduction(original, candidate string) bool {
	if len(candidate) >= len(original) || strings.TrimSpace(candidate) == "" || !utf8.ValidString(candidate) {
		return false
	}
	before, after := linguaTokens.FindAllString(original, -1), linguaTokens.FindAllString(candidate, -1)
	// Keep a conservative floor independent of the worker's token accounting.
	if len(after)*2 < len(before) || len(after) < 3 {
		return false
	}
	pos := 0
	for _, token := range after {
		for pos < len(before) && before[pos] != token {
			pos++
		}
		if pos == len(before) {
			return false
		}
		pos++
	}
	return true
}
