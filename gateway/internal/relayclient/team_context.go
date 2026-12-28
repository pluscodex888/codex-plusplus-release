package relayclient

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
)

const TeamContextCapability = "team-context/v1"
const TeamProjectMetadataCapability = "team-project-metadata/v1"
const MaxTeamControlBodyBytes = 4 << 20

var ErrTeamControlResponseTooLarge = errors.New("team control response exceeds transport budget")
var teamControlID = regexp.MustCompile(`^[a-f0-9]{32}$`)

type TeamControlRequest struct {
	Action        string
	ProjectID     string
	RunID         string
	CandidateID   string
	TaskID        string
	Body          []byte
	AfterSequence uint64
}

// TeamControlRoute is an HTTP allowlist, not a scheduler or a model router.
func TeamControlRoute(request TeamControlRequest) (method, path string, ok bool) {
	if len(request.Body) > MaxTeamControlBodyBytes || request.AfterSequence > math.MaxInt64 {
		return "", "", false
	}
	if request.AfterSequence != 0 && request.Action != "run_events" {
		return "", "", false
	}
	if request.TaskID != "" && request.Action != "role_bundle_get" {
		return "", "", false
	}
	for _, id := range []string{request.ProjectID, request.RunID, request.CandidateID, request.TaskID} {
		if id != "" && !teamControlID.MatchString(id) {
			return "", "", false
		}
	}
	method = http.MethodPost
	switch request.Action {
	case "role_bundle_get":
		if request.ProjectID != "" || request.RunID == "" || request.CandidateID != "" || request.TaskID == "" {
			return "", "", false
		}
		method, path = http.MethodGet, "team/runs/"+request.RunID+"/tasks/"+request.TaskID+"/bundle"
	case "project_adopt":
		if request.ProjectID != "" || request.RunID != "" || request.CandidateID != "" {
			return "", "", false
		}
		path = "team/projects/adopt"
	case "project_context":
		if request.ProjectID == "" || request.RunID != "" || request.CandidateID != "" {
			return "", "", false
		}
		path = "team/projects/" + request.ProjectID + "/context"
	case "project_capabilities":
		if request.ProjectID != "" || request.RunID != "" || request.CandidateID != "" || request.TaskID != "" {
			return "", "", false
		}
		method, path = http.MethodGet, "team/projects/capabilities"
	case "project_list":
		if request.ProjectID != "" || request.RunID != "" || request.CandidateID != "" || request.TaskID != "" {
			return "", "", false
		}
		path = "team/projects/list"
	case "project_workspace_bind":
		if request.ProjectID == "" || request.RunID != "" || request.CandidateID != "" || request.TaskID != "" {
			return "", "", false
		}
		path = "team/projects/" + request.ProjectID + "/workspace-binding"
	case "project_resident_setting":
		if request.ProjectID == "" || request.RunID != "" || request.CandidateID != "" || request.TaskID != "" {
			return "", "", false
		}
		path = "team/projects/" + request.ProjectID + "/resident-setting"
	case "run_start":
		if request.ProjectID != "" || request.RunID != "" || request.CandidateID != "" {
			return "", "", false
		}
		path = "team/runs"
	case "run_get", "run_events", "run_cancel", "grant_issue", "operation_admit", "operation_result", "run_reconcile", "role_result":
		if request.ProjectID != "" || request.RunID == "" || request.CandidateID != "" {
			return "", "", false
		}
		path = "team/runs/" + request.RunID
		switch request.Action {
		case "run_get":
			method = http.MethodGet
		case "run_events":
			method, path = http.MethodGet, path+"/events"
		case "run_cancel":
			path += "/cancel"
		case "grant_issue":
			path += "/grants"
		case "operation_admit":
			path += "/operations/admit"
		case "operation_result":
			path += "/operations/result"
		case "run_reconcile":
			path += "/reconcile"
		case "role_result":
			path += "/results"
		}
	case "handoff_ack":
		if request.ProjectID != "" || request.RunID == "" || request.CandidateID == "" {
			return "", "", false
		}
		path = "team/runs/" + request.RunID + "/handoffs/" + request.CandidateID + "/ack"
	default:
		return "", "", false
	}
	if method == http.MethodGet && len(request.Body) != 0 || method == http.MethodPost && len(request.Body) == 0 {
		return "", "", false
	}
	return method, path, true
}

func (c *Client) TeamControl(ctx context.Context, baseURL, apiKey string, control TeamControlRequest) (int, []byte, error) {
	method, path, ok := TeamControlRoute(control)
	if !ok {
		return 0, nil, errors.New("invalid team control request")
	}
	endpoint := relayAPIEndpoint(baseURL, path)
	if control.Action == "run_events" {
		endpoint += "?after=" + strconv.FormatUint(control.AfterSequence, 10)
	}
	request, err := c.request(ctx, method, endpoint, apiKey, control.Body)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-AiOpenTool-Team-Protocol", TeamContextCapability)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, MaxTeamControlBodyBytes+1))
	if err != nil {
		return 0, nil, err
	}
	if len(body) > MaxTeamControlBodyBytes {
		return 0, nil, ErrTeamControlResponseTooLarge
	}
	return response.StatusCode, body, nil
}

type teamContextCatalogKey struct{}

// Only the gateway's completed connection negotiation calls this function.
func WithTeamContextCatalog(ctx context.Context) context.Context {
	return context.WithValue(ctx, teamContextCatalogKey{}, true)
}
