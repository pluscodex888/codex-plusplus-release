package controller

import (
	"context"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// This authenticated write endpoint receives bytes only. It does not claim
// adoption by a task, grant repository access or turn on team execution.
func ReceiveTeamProjectDocument(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2*service.TeamProjectStoredDocumentLimit+8192)
	body, readErr := io.ReadAll(c.Request.Body)
	var input service.TeamProjectDocumentInput
	if readErr != nil || common.ValidateJSONNoDuplicateObjectKeys(body) != nil || common.DecodeJsonStrict(body, &input) != nil {
		teamFailure(c, http.StatusBadRequest, "invalid document payload")
		return
	}
	document, err := (service.TeamProjectDocumentService{DB: model.DB}).ReceiveInline(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), input)
	if err != nil {
		teamDashboardResponse(c, nil, err)
		return
	}
	// Do not serialize the internal model (storage, binding or authorization refs).
	teamOK(c, gin.H{
		"document_id": document.DocumentID, "version_id": document.ID,
		"revision": document.Revision, "logical_path": document.LogicalPath,
		"kind": document.Kind, "content_sha256": document.ContentSHA256,
		"bytes": document.Bytes, "received_at": document.ReceivedAt,
		"source_git_commit": document.SourceGitCommit, "archive_git_commit": document.ArchiveGitCommit,
		"availability": document.Availability,
	})
}

func DownloadTeamProjectDocument(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	version, ok := teamDocumentReadVersion(c)
	if !ok {
		return
	}
	project, record, err := (service.TeamDashboardService{DB: model.DB}).ResolvedDocumentRecord(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), c.Param("document_id"), c.Param("version_id"), version)
	if err != nil {
		teamDashboardResponse(c, nil, err)
		return
	}
	document := *record
	if document.ReceivedAt <= 0 {
		teamFailure(c, 409, "document bytes have not been received")
		return
	}
	if document.ContentEncoding == "object-v1" {
		downloadTeamProjectObject(c, *project, document)
		return
	}
	body, err := service.TeamProjectDocumentBytes(document)
	if err != nil {
		teamFailure(c, 409, "document bytes unavailable or integrity check failed")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "sandbox")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(document.LogicalPath)}))
	c.Header("X-Document-SHA256", document.ContentSHA256)
	c.Header("Content-Length", strconv.Itoa(len(body)))
	if c.Request.Method == http.MethodHead {
		c.Header("Content-Type", "application/octet-stream")
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, "application/octet-stream", body)
}

func RestoreTeamProjectDocument(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	version, ok := teamDocumentReadVersion(c)
	if !ok {
		return
	}
	recovery, err := service.ConfiguredTeamProjectObjectRecoveryService(model.DB)
	if err != nil {
		teamDashboardResponse(c, nil, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	progress, err := recovery.RestoreDocument(ctx, c.GetInt("id"), c.Param("project_id"), c.Param("document_id"), c.Param("version_id"), version)
	teamDashboardResponse(c, progress, err)
}

// Only one byte range is accepted. It avoids multipart buffering and preserves
// the browser's native resumable download with the same authenticated scope.
func teamProjectDownloadRange(value string, size int64) (offset, length int64, ok bool) {
	if size < 0 {
		return 0, 0, false
	}
	if value == "" {
		return 0, size, true
	}
	if !strings.HasPrefix(value, "bytes=") || strings.Contains(value, ",") || size == 0 {
		return 0, 0, false
	}
	first, last, found := strings.Cut(strings.TrimPrefix(value, "bytes="), "-")
	if !found {
		return 0, 0, false
	}
	if first == "" {
		n, err := strconv.ParseInt(last, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		if n > size {
			n = size
		}
		return size - n, n, true
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	end := size - 1
	if last != "" {
		end, err = strconv.ParseInt(last, 10, 64)
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= size {
			end = size - 1
		}
	}
	return start, end - start + 1, true
}

func downloadTeamProjectObject(c *gin.Context, project model.TeamProject, document model.TeamProjectDocumentVersion) {
	store, err := service.ConfiguredTeamProjectBlobStore(model.DB)
	if err != nil {
		teamDashboardResponse(c, nil, err)
		return
	}
	rangeValue := c.GetHeader("Range")
	// A different If-Range validator must yield the complete representation.
	etag := `"` + document.ID + `"`
	if c.Request.Method == http.MethodHead || c.GetHeader("If-Range") != "" && c.GetHeader("If-Range") != etag {
		rangeValue = ""
	}
	offset, length, valid := teamProjectDownloadRange(rangeValue, document.Bytes)
	if !valid {
		c.Header("Content-Range", "bytes */"+strconv.FormatInt(document.Bytes, 10))
		teamFailure(c, http.StatusRequestedRangeNotSatisfiable, "invalid document byte range")
		return
	}
	readLength := length
	if c.Request.Method == http.MethodHead {
		readLength = 0
	}
	stream, err := store.OpenStream(c.Request.Context(), project.OwnerKey, project.ID, document.ObjectRef, offset, readLength)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		teamFailure(c, http.StatusConflict, "stored document body is unavailable; restore the archived version")
		return
	}
	if err != nil {
		teamDashboardResponse(c, nil, err)
		return
	}
	defer stream.Close()
	if stream.Bytes != document.Bytes || stream.PlainSHA256 != document.ContentSHA256 {
		teamFailure(c, http.StatusConflict, "document object version does not match its receipt")
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Security-Policy", "sandbox")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(document.LogicalPath)}))
	c.Header("Content-Length", strconv.FormatInt(length, 10))
	c.Header("X-Document-SHA256", document.ContentSHA256)
	c.Header("ETag", etag)
	c.Header("Accept-Ranges", "bytes")
	status := http.StatusOK
	if rangeValue != "" {
		status = http.StatusPartialContent
		c.Header("Content-Range", "bytes "+strconv.FormatInt(offset, 10)+"-"+strconv.FormatInt(offset+length-1, 10)+"/"+strconv.FormatInt(document.Bytes, 10))
	}
	c.Status(status)
	if c.Request.Method == http.MethodHead {
		return
	}
	if _, err = io.CopyN(c.Writer, stream, length); err != nil {
		// Headers may already be sent. Never append a JSON success/error body to
		// an incomplete original; Content-Length lets the client detect truncation.
		_ = c.Error(err)
		c.Abort()
	}
}
