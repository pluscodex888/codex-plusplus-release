package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/modelidentity"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/serverassistant"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/waitcompat"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
)

func (e *CodexExecutor) openServerAssistant(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*http.Response, *helps.UsageReporter, error) {
	if auth == nil {
		return nil, nil, nil
	}
	card := serverassistant.CardConfigFromMetadata(auth.Metadata, auth.Attributes)
	if card.Enabled && opts.Alt != "" {
		return nil, nil, &serverassistant.ReplyError{Code: "server_assistant_request_unsupported", Stage: "input", Outcome: "not_started", Cause: errors.New("alternate response mode is not supported by server assistant")}
	}
	envelope, _ := opts.Metadata[serverassistant.EnvelopeMetadataKey].(*serverassistant.Envelope)
	// Admission receipts can finish before the usage reporter is constructed.
	// Join their private audit to the already selected credential without
	// treating this observation as an executed generation or another usage row.
	if card.Enabled {
		account, _ := auth.Metadata["email"].(string)
		logging.GetRelayAudit(ctx).SetCard(auth.EnsureIndex(), auth.ID, account)
		if err := serverassistant.AdmitActiveUserRequest(ctx, auth.ID, envelope, req.Payload); err != nil {
			reporter := helps.NewExecutorUsageReporter(ctx, e, req.Model, auth)
			reporter.PublishFailure(ctx, err)
			return nil, reporter, err
		}
	}
	response, err := serverassistant.OpenReplyWithOptions(ctx, envelope, card, req.Model, serverassistant.ReplyOptions{
		ModelIdentity: modelidentity.FromMetadata(opts.Metadata), WaitRequest: waitcompat.FromMetadata(opts.Metadata),
	})
	if response == nil && err == nil {
		return nil, nil, nil
	}
	reporter := helps.NewExecutorUsageReporter(ctx, e, req.Model, auth)
	reporter.ObserveUpstreamSession(opts.Headers, opts.OriginalRequest)
	if err != nil {
		reporter.PublishFailure(ctx, err)
		return nil, reporter, err
	}
	helps.RecordAPIResponseMetadata(ctx, e.cfg, response.StatusCode, response.Header.Clone())
	return response, reporter, nil
}

// consumeServerAssistant preserves the original event stream and uses the same
// response translator/accounting as Codex. No request translation, identity
// substitution or cross-account reasoning replay is applied to PC input.
func (e *CodexExecutor) consumeServerAssistant(ctx context.Context, response *http.Response, reporter *helps.UsageReporter, emit func([]byte, []byte) error) error {
	defer response.Body.Close()
	audit := &helps.StreamAuditReader{Reader: response.Body, UpstreamRequestID: response.Header.Get("X-Oai-Request-Id")}
	reporter.SetResponseCapture(audit.Snapshot)
	scanner := bufio.NewScanner(audit)
	scanner.Buffer(nil, 128<<20)
	var events helps.SSEEventDecoder
	outputItems := make(map[int64][]byte)
	var fallbackItems [][]byte
	var completed []byte
	for scanner.Scan() {
		line := bytes.Clone(scanner.Bytes())
		helps.AppendAPIResponseChunk(ctx, e.cfg, line)
		data := events.Push(line)
		if data != nil {
			switch gjson.GetBytes(data, "type").String() {
			case "error", "response.failed", "response.error", "response.incomplete", "server_assistant.error":
				return &serverassistant.ReplyError{Code: "server_assistant_generation_failed", Stage: "generation", Outcome: "accepted", ProviderEvent: bytes.Clone(data), UpstreamHeaders: response.Header.Clone()}
			case "response.output_item.done":
				collectCodexOutputItemDone(data, outputItems, &fallbackItems)
			case "response.completed":
				completed = patchCodexCompletedOutput(data, outputItems, fallbackItems)
				continue // release completion only after EOF and commit trailers
			}
		}
		if len(completed) != 0 {
			continue
		}
		if err := emit(line, data); err != nil {
			return err
		}
	}
	if scanner.Err() != nil || len(completed) == 0 {
		cause := scanner.Err()
		if cause == nil {
			cause = io.ErrUnexpectedEOF
		}
		return &serverassistant.ReplyError{Code: "server_assistant_reply_incomplete", Stage: "stream_read", Outcome: "accepted", Cause: cause, UpstreamHeaders: response.Header.Clone()}
	}
	if err := serverassistant.VerifyReplyCommit(ctx, response); err != nil {
		return err
	}
	if err := emit(append([]byte("data: "), completed...), completed); err != nil {
		return err
	}
	audit.Finish("response_completed")
	if detail, ok := helps.ParseCodexUsage(completed); ok {
		reporter.Publish(ctx, detail)
	} else {
		reporter.EnsurePublished(ctx)
	}
	return nil
}

func (e *CodexExecutor) executeServerAssistant(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, bool, error) {
	if opts.Alt == "responses/compact" {
		return e.executeServerAssistantCompact(ctx, auth, req, opts)
	}
	response, reporter, err := e.openServerAssistant(ctx, auth, req, opts)
	defer func() { e.archiveServerAssistantFailure(ctx, auth, opts, err) }()
	if err != nil {
		return cliproxyexecutor.Response{}, true, err
	}
	if response == nil {
		return cliproxyexecutor.Response{}, false, nil
	}
	var completed []byte
	err = e.consumeServerAssistant(ctx, response, reporter, func(_ []byte, data []byte) error {
		if gjson.GetBytes(data, "type").String() == "response.completed" {
			completed = bytes.Clone(data)
		}
		return nil
	})
	if err != nil {
		reporter.PublishFailure(ctx, err)
		return cliproxyexecutor.Response{}, true, err
	}
	var param any
	payload := sdktranslator.TranslateNonStream(ctx, sdktranslator.FromString("codex"), cliproxyexecutor.ResponseFormatOrSource(opts), req.Model, opts.OriginalRequest, req.Payload, completed, &param)
	return cliproxyexecutor.Response{Payload: payload, Headers: response.Header.Clone()}, true, nil
}

func (e *CodexExecutor) streamServerAssistant(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, bool, error) {
	response, reporter, err := e.openServerAssistant(ctx, auth, req, opts)
	if err != nil {
		e.archiveServerAssistantFailure(ctx, auth, opts, err)
		return nil, true, err
	}
	if response == nil {
		return nil, false, nil
	}
	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		var param any
		err := e.consumeServerAssistant(ctx, response, reporter, func(line, _ []byte) error {
			for _, payload := range sdktranslator.TranslateStream(ctx, sdktranslator.FromString("codex"), cliproxyexecutor.ResponseFormatOrSource(opts), req.Model, opts.OriginalRequest, req.Payload, line, &param) {
				if len(payload) == 0 {
					continue
				}
				select {
				case out <- cliproxyexecutor.StreamChunk{Payload: payload}:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
		if err != nil {
			reporter.PublishFailure(ctx, err)
			if !serverassistant.IsNoReplay(err) {
				err = &serverassistant.ReplyError{Code: "server_assistant_reply_interrupted", Stage: "stream_delivery", Outcome: "accepted", Cause: err}
			}
			e.archiveServerAssistantFailure(ctx, auth, opts, err)
			select {
			case out <- cliproxyexecutor.StreamChunk{Err: err}:
			case <-ctx.Done():
			}
		}
	}()
	return &cliproxyexecutor.StreamResult{Headers: response.Header.Clone(), Chunks: out}, true, nil
}

func (e *CodexExecutor) archiveServerAssistantFailure(ctx context.Context, auth *cliproxyauth.Auth, opts cliproxyexecutor.Options, failure error) {
	if failure == nil || auth == nil {
		return
	}
	envelope, _ := opts.Metadata[serverassistant.EnvelopeMetadataKey].(*serverassistant.Envelope)
	root := filepath.Join(logging.ResolveLogDirectory(e.cfg), "server-assistant-failures")
	if err := serverassistant.ArchiveFailure(root, logging.GetRequestID(ctx), auth.ID, envelope, failure, time.Now()); err != nil {
		log.WithError(err).Error("server assistant daily failure archive write failed")
	}
}
