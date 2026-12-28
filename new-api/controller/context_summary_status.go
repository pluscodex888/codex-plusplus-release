package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// ContextSummaryStatus exposes operational metadata only. It cannot create a
// session, renew retention, change purpose or trigger a paid/free invocation.
func ContextSummaryStatus(c *gin.Context) {
	contextSummaryStatusUsing(c, model.NewContextSummaryStore(model.DB, nil))
}

func contextSummaryStatusUsing(c *gin.Context, store *model.ContextSummaryStore) {
	owner := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	if owner <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "context_summary_owner_required"})
		return
	}
	sessionID, branch, jobID := c.Query("session_id"), c.Query("branch"), c.Query("job_id")
	if sessionID == "" || len(sessionID) > 256 || len(branch) > 256 || len(jobID) > 64 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "context_summary_query_invalid"})
		return
	}
	scope := model.ContextSummaryScope{OwnerUserID: owner, SessionID: sessionID}
	session, err := store.Session(c.Request.Context(), scope)
	if err != nil {
		if errors.Is(err, model.ErrContextSummaryNotFound) || errors.Is(err, model.ErrContextSummaryExpired) {
			c.JSON(http.StatusNotFound, gin.H{"error": "context_summary_not_found"})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "context_summary_store_unavailable"})
		return
	}
	quota, err := store.Quota(c.Request.Context(), scope)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "context_summary_store_unavailable"})
		return
	}
	view := gin.H{"expires_at": session.ExpiresAt, "used": quota.Used, "reserved": quota.Reserved, "remaining": quota.Remaining, "next_eligible_at": quota.NextEligibleAt}
	if jobID != "" {
		job, readErr := store.GetJob(c.Request.Context(), scope, jobID)
		if readErr != nil || job.LifecycleEpoch != session.LifecycleEpoch {
			c.JSON(http.StatusNotFound, gin.H{"error": "context_summary_job_not_found"})
			return
		}
		view["job"] = gin.H{"id": job.ID, "state": job.State, "purpose": job.Purpose, "billing_owner": job.BillingOwner, "deadline": job.Deadline, "attempts": job.InvocationCount, "last_error": job.LastError}
	}
	// Progress polling must never load the potentially multi-megabyte source.
	snapshot, err := store.Metadata(c.Request.Context(), scope, branch)
	if err == nil {
		view["source_revision"] = snapshot.Revision
		view["summary_revision"] = snapshot.SummaryRevision
		view["summary_source_revision"] = snapshot.SummarySourceRevision
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, view)
}
