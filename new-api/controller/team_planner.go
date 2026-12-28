package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const teamPlannerConcurrency = 4

type teamPlannerWorker struct{ cancel context.CancelFunc }

var teamPlannerWorkers = struct {
	sync.Mutex
	byRun map[string]*teamPlannerWorker
}{byRun: make(map[string]*teamPlannerWorker)}

func teamPlannerEnabled() bool {
	return common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) && common.GetEnvOrDefaultBool("TEAM_PLANNER_ENABLED", false)
}

// EnqueueTeamPlanner returns without waiting for an upstream. Authentication
// material lives only in this bounded worker closure; persisted records contain
// neither the relay token nor a reusable control credential.
func EnqueueTeamPlanner(c *gin.Context, runID string) error {
	if !teamPlannerEnabled() {
		return &dto.TeamProtocolError{Code: "team_planner_disabled", Message: "team planner is disabled", HTTPStatus: http.StatusServiceUnavailable}
	}
	owner := teamRuntimeOwner(c)
	s := service.TeamPlannerService{DB: model.DB}
	run, err := (service.TeamRunService{DB: model.DB}).Read(c.Request.Context(), owner, runID)
	if err != nil {
		return err
	}
	if run.State != "planning" && run.State != "paused" {
		return nil
	}
	authorization := c.GetHeader("Authorization")
	if authorization == "" {
		return &dto.TeamProtocolError{Code: "team_auth_required", Message: "current relay authentication is required", HTTPStatus: 401}
	}
	key, err := s.PlannerControlKey(c.Request.Context(), owner, runID, "turn:"+run.LatestTurnID+":v"+strconv.FormatInt(run.Version, 10))
	if err != nil {
		return err
	}
	attempt, step, err := s.PrepareForControl(c.Request.Context(), owner, runID, key)
	if err != nil {
		return err
	}
	if step.State == "completed" {
		if run.State == "planning" {
			if err = s.ProposeStored(c.Request.Context(), owner, *attempt); err == nil {
				return nil
			}
			attempt, step, err = s.RejectAndPrepareRepair(c.Request.Context(), owner, *attempt, err)
		} else {
			attempt, step, err = s.PrepareRepair(c.Request.Context(), owner, *attempt)
		}
		if err != nil {
			return err
		}
	}
	if step.State != "prepared" {
		return nil
	}
	remoteAddr := net.JoinHostPort(c.ClientIP(), "0")
	teamPlannerWorkers.Lock()
	defer teamPlannerWorkers.Unlock()
	if teamPlannerWorkers.byRun[runID] != nil {
		return nil
	}
	if len(teamPlannerWorkers.byRun) >= teamPlannerConcurrency {
		return &dto.TeamProtocolError{Code: "team_planner_busy", Message: "planner workers are busy; repeat the same start to resume", HTTPStatus: 429, Retryable: true}
	}
	claimed, err := s.Claim(c.Request.Context(), attempt)
	if err != nil || !claimed {
		return err
	}
	rootDeadline, _, err := s.ExecutionDeadlines(c.Request.Context(), *attempt)
	if err != nil {
		return err
	}
	if rootDeadline.IsZero() {
		// Historical requests keep their single shared worker window.
		rootDeadline = time.Now().Add(120 * time.Second)
	}
	ctx, cancel := context.WithDeadline(context.Background(), rootDeadline)
	ctx, unregister := service.RegisterTeamRoleRelayRequest(ctx, runID)
	worker := &teamPlannerWorker{cancel: cancel}
	teamPlannerWorkers.byRun[runID] = worker
	go func() {
		defer unregister()
		defer cancel()
		defer func() {
			teamPlannerWorkers.Lock()
			if teamPlannerWorkers.byRun[runID] == worker {
				delete(teamPlannerWorkers.byRun, runID)
			}
			teamPlannerWorkers.Unlock()
		}()
		runTeamPlannerWorker(ctx, s, owner, *attempt, authorization, remoteAddr)
	}()
	return nil
}

// Stop does not infer completion; the worker's independent observer still
// persists a known terminal result or an unresolved sent operation.
func CancelTeamPlannerRequests(runID string) {
	teamPlannerWorkers.Lock()
	worker := teamPlannerWorkers.byRun[runID]
	teamPlannerWorkers.Unlock()
	if worker != nil {
		worker.cancel()
	}
}

// Optional HTTP resume entry. It cannot supply a prompt, model or another key.
func PlanTeamRun(c *gin.Context) {
	if !teamPlannerEnabled() {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_planner_disabled", Message: "team planner is disabled", HTTPStatus: 503})
		return
	}
	var request struct{}
	if !decodeTeamControl(c, &request) {
		return
	}
	if err := EnqueueTeamPlanner(c, c.Param("run_id")); err != nil {
		teamRuntimeError(c, err)
		return
	}
	// An explicit resume also recovers a committed plan whose first dispatch
	// preparation was interrupted. EnqueueTeamPlanner is a no-op for running
	// runs; no role is executed by this control request.
	dispatches, err := prepareTeamReadyDispatches(c, c.Param("run_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": gin.H{"queued": true, "dispatches": dispatches, "coordination_deferred": len(dispatches.Deferred) != 0}})
}

func newTeamPlannerRelayHandler() http.Handler {
	router := gin.New()
	// Preserve the IP already resolved by the public authenticated request;
	// untrusted forwarded headers are intentionally absent from this request.
	_ = router.SetTrustedProxies(nil)
	router.Use(middleware.BodyStorageCleanup())
	router.Use(func(c *gin.Context) {
		if observer := service.TeamPlannerRelayFromContext(c.Request.Context()); observer != nil {
			c.Set(common.RequestIdKey, "team-planner-"+observer.Attempt.ID)
		}
		c.Next()
	})
	router.POST("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) {
		observer := service.TeamPlannerRelayFromContext(c.Request.Context())
		if observer == nil || teamRuntimeOwner(c) != observer.Owner || !teamPlannerEnabled() {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		if err := service.ValidateTeamModelToken(c, observer.Attempt.Model); err != nil {
			teamRuntimeError(c, err)
			return
		}
		c.Next()
	}, middleware.ModelRequestRateLimit(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
	return router
}

func runTeamPlannerWorker(ctx context.Context, s service.TeamPlannerService, owner service.TeamOwner, attempt model.TeamPlannerAttempt, authorization, remoteAddr string) {
	// The original authenticated worker may correct one deterministic rejection
	// inside the original root deadline. New contracts separately pin each
	// attempt at Claim; legacy contracts retain their shared worker deadline.
	for remaining := 2; remaining > 0; remaining-- {
		repair := runTeamPlannerAttempt(ctx, s, owner, attempt, authorization, remoteAddr)
		if repair == nil || ctx.Err() != nil {
			return
		}
		claimed, err := s.Claim(ctx, repair)
		if err != nil || !claimed {
			return
		}
		attempt = *repair
	}
}

func runTeamPlannerAttempt(ctx context.Context, s service.TeamPlannerService, owner service.TeamOwner, attempt model.TeamPlannerAttempt, authorization, remoteAddr string) (next *model.TeamPlannerAttempt) {
	_, deadline, err := s.ExecutionDeadlines(ctx, attempt)
	if err != nil {
		return nil
	}
	if !deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	observer := &service.TeamPlannerRelay{Service: s, Attempt: attempt, Owner: owner}
	ctx = service.WithTeamPlannerRelay(ctx, observer)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", bytes.NewReader([]byte(attempt.RequestJSON)))
	if err != nil {
		return
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", authorization)
	request.RemoteAddr = remoteAddr
	writer := &teamPlannerResponseWriter{header: make(http.Header), ctx: ctx}
	defer func() {
		panicked := recover() != nil
		finishCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		complete := !panicked && !writer.overflow && writer.status >= 200 && writer.status < 300 && observer.ProviderCompleted() && service.TeamPlannerResponseComplete(writer.body.Bytes())
		known, _ := observer.BillingOutcome()
		if panicked {
			known = false
		}
		if err := observer.FinishObserved(finishCtx, writer.body.Bytes(), complete, panicked); err != nil {
			common.SysLog("team planner journal failed attempt=" + attempt.ID + ": " + err.Error())
			return
		}
		// Deadline cancellation is not zero usage or a refund. Finish above
		// records the original outcome first; this durable guard only fences
		// new plans/repairs and records the assistant's recovery obligation.
		if _, _, err := s.ExecutionDeadlines(finishCtx, attempt); err != nil {
			return
		}
		if complete && known {
			if err := s.ProposeStored(finishCtx, owner, attempt); err != nil {
				if ctx.Err() != nil {
					_ = s.Reject(finishCtx, attempt, err)
					return
				}
				repair, step, repairErr := s.RejectAndPrepareRepair(ctx, owner, attempt, err)
				if repairErr == nil && step.State == "prepared" {
					next = repair
				}
			}
		}
	}()
	newTeamPlannerRelayHandler().ServeHTTP(writer, request)
	return nil
}

// The upstream response is private until terminal and billing checks finish.
// It is never exposed as client chat text or mistaken for a completed task.
type teamPlannerResponseWriter struct {
	header   http.Header
	body     bytes.Buffer
	status   int
	overflow bool
	ctx      context.Context
}

func (w *teamPlannerResponseWriter) Header() http.Header { return w.header }
func (w *teamPlannerResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *teamPlannerResponseWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	if w.overflow || len(body) > dto.TeamContextByteBudget-w.body.Len() {
		w.overflow = true
		return 0, errors.New("planner response exceeds byte budget")
	}
	return w.body.Write(body)
}
func (w *teamPlannerResponseWriter) Flush() {
	if w.status == 0 {
		w.status = 200
	}
}
func (w *teamPlannerResponseWriter) CloseNotify() <-chan bool {
	closed := make(chan bool, 1)
	go func() { <-w.ctx.Done(); closed <- true }()
	return closed
}

var _ io.Writer = (*teamPlannerResponseWriter)(nil)
