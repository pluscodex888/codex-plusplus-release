//go:build windows

package main

import (
	"context"
	"errors"
)

// This runner reuses the original resource lease, Fetch, stable sampler and
// evidence formatter. It owns only an authenticated internal Electron target;
// its teardown is not an AppContainer/WFP/Job receipt. Installed registration
// must separately bind the actual dedicated host process and environment.
type teamRuntimeCaptureElectronRunner struct {
	process                         *teamRuntimePipeProcess
	transport                       *teamRuntimeElectronTransport
	cdp                             *teamRuntimeCDP
	environment                     teamRuntimeCaptureEnvironment
	fonts                           func(context.Context, string) (string, error)
	observeText                     bool
	page                            *teamRuntimePage
	rendererImage                   string
	webContentsID                   int
	rendererIdentity                teamRuntimeElectronRendererIdentity
	rendererBefore, rendererAfter   teamRuntimeRendererLeaseWitness
	rendererLease                   *teamRuntimeRendererLease
	jobImagesBefore, jobImagesAfter []teamRuntimeJobImage
}

func (r *teamRuntimeCaptureElectronRunner) Capture(ctx context.Context, resources *teamRuntimeResources, c teamRuntimeCaptureCommand, s runtimeCaptureSpec) (*teamRuntimeCaptureOutput, error) {
	if r == nil || r.process == nil || r.transport == nil || r.transport.base != r.process || r.cdp == nil || r.cdp.pipe != r.transport || !r.observeText && r.fonts == nil || r.page != nil ||
		!validTeamRuntimeCaptureEnvironment(r.environment, s) || r.environment.RenderBackend != "electron-offscreen-software" ||
		r.transport.attachment.Profile != "internal-electron-capture/v1" || r.transport.key != c.Key || r.rendererImage == "" || r.webContentsID < 1 {
		return nil, errTeamRuntimeCapture
	}
	page, err := openTeamRuntimeElectronPage(ctx, r.cdp, resources, teamRuntimePageEnvironment{
		Locale: r.environment.Locale, Timezone: r.environment.Timezone, ColorScheme: r.environment.ColorScheme}, r.transport.attachment)
	if err != nil {
		return nil, err
	}
	r.page = page
	if r.jobImagesBefore, err = auditTeamRuntimeJobImages(r.process.job, []string{r.rendererImage}); err != nil {
		return nil, err
	}
	// Navigation may replace the renderer. Authenticate only the actual loaded
	// page, then retain the same native process object across every measurement.
	identity, err := r.transport.RendererIdentity(ctx)
	if err != nil || identity.WebContentsID != r.webContentsID {
		return nil, errors.Join(err, runtimeElectronError("renderer_loaded_identity"))
	}
	lease, err := openTeamRuntimeRendererLease(r.process.job, identity.PID, r.rendererImage)
	r.rendererLease = lease
	if err != nil {
		return nil, err
	}
	if err = lease.RestrictedToken(); err != nil {
		return nil, err
	}
	r.rendererBefore, err = lease.Check(identity.PID, r.rendererImage)
	if err != nil {
		return nil, err
	}
	r.rendererIdentity = identity
	// Establish any read-only DOM node handles before measurement fences begin.
	// CDP DOM.querySelector can itself emit DOM.setChildNodes; those events must
	// be drained, not mistaken for a stable observation made during the fence.
	var measured *teamRuntimeStableObservation
	if r.observeText {
		measured, err = page.MeasureText(ctx)
	} else {
		if _, err = r.fonts(ctx, page.session); err != nil {
			return nil, err
		}
		measured, err = page.Measure(ctx, r.fonts)
	}
	if err != nil {
		return nil, err
	}
	after, err := r.transport.RendererIdentity(ctx)
	if err != nil || after != identity {
		return nil, errors.Join(err, runtimeElectronError("renderer_capture_identity_changed"))
	}
	if r.rendererAfter, err = lease.Check(after.PID, r.rendererImage); err != nil {
		return nil, err
	}
	if r.jobImagesAfter, err = auditTeamRuntimeJobImages(r.process.job, []string{r.rendererImage}); err != nil {
		return nil, err
	}
	if err = lease.RestrictedToken(); err != nil {
		return nil, err
	}
	if err = r.closeRendererLease(); err != nil {
		return nil, err
	}
	loaded, err := page.fetch.Snapshot()
	if err != nil {
		return nil, err
	}
	return runtimeCapturePageOutput(c, s, r.environment, measured, loaded)
}

func (r *teamRuntimeCaptureElectronRunner) closeRendererLease() error {
	if r.rendererLease == nil {
		return nil
	}
	err := r.rendererLease.Close()
	if err == nil {
		r.rendererLease = nil
	}
	return err
}

func (r *teamRuntimeCaptureElectronRunner) Close() error {
	if r == nil || r.process == nil || r.transport == nil || r.transport.base != r.process || r.cdp == nil || r.cdp.pipe != r.transport {
		return errTeamRuntimeCapture
	}
	if r.page != nil {
		r.page.Close()
	}
	err := errors.Join(r.cdp.Close(), r.transport.Close())
	if err != nil {
		err = errors.Join(err, r.process.Close())
	}
	exit, waitErr := r.process.Wait()
	if exit.ActiveProcesses != 0 || exit.ExitCode != 0 || exit.Terminated {
		waitErr = errors.Join(waitErr, errTeamRuntimePipeExit)
	}
	return errors.Join(err, waitErr, r.process.Close(), r.closeRendererLease())
}
