package main

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"time"
)

// Internal input from the capture's current authority, not a model or wire API.
// A collection binding proves static source identity, not browser authorization.
type teamRuntimeResourcesInput struct {
	Root, BindingBody, BindingDigest string
	RootIdentity                     teamDirectoryIdentity
	Scope                            candidateScope
	ExpiresAtMS                      int64
}

type teamRuntimeResourceData struct {
	Index    int
	Resource runtimeCandidateResource
	Bytes    []byte
}

type teamRuntimeResourceFile struct {
	path, sha, identity string
	size, limit         int64
	lease               *teamPixelLease
}

// Owns the original bytes and the pinned root/ancestor/leaf handles together.
// assertCurrent must be a side-effect-free check of the original owner/epoch.
// The pointer cannot outlive cancellation, replacement, or its first error.
type teamRuntimeResources struct {
	mu       sync.Mutex
	ctx      context.Context
	cancel   context.CancelFunc
	stop     func() bool
	current  func() error
	input    teamRuntimeResourcesInput
	manifest runtimeCandidateManifest
	files    []teamRuntimeResourceFile
	routes   map[string]int
	failed   error
}

func runtimeResourceError(code string) error { return errors.New("team_runtime_resources_" + code) }

func openTeamRuntimeResources(ctx context.Context, in teamRuntimeResourcesInput, current func() error) (*teamRuntimeResources, error) {
	if ctx == nil || current == nil || in.RootIdentity.Volume == "" || in.RootIdentity.File == "" ||
		in.ExpiresAtMS <= time.Now().UnixMilli() || in.ExpiresAtMS > time.Now().Add(120*time.Second).UnixMilli() {
		return nil, runtimeResourceError("input")
	}
	b, m, err := parseCandidateBinding([]byte(in.BindingBody))
	if err != nil {
		return nil, err
	}
	canonical, err := candidateCanonicalRaw([]byte(in.BindingBody))
	if err != nil || string(canonical) != in.BindingBody || teamNativeDigest(canonical) != in.BindingDigest || !reflect.DeepEqual(in.Scope, b.Scope) {
		return nil, runtimeResourceError("binding")
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(in.ExpiresAtMS))
	r := &teamRuntimeResources{ctx: ctx, cancel: cancel, current: current, input: in, manifest: m, routes: map[string]int{}}
	r.files = []teamRuntimeResourceFile{
		{path: b.Spec.Path, sha: b.Spec.SHA256, size: int64(len(b.Spec.Body)), limit: 16384},
		{path: b.Manifest.Path, sha: b.Manifest.SHA256, size: int64(len(b.Manifest.Body)), limit: 65536},
	}
	for i, resource := range m.Resources {
		r.routes[resource.RequestPath] = i
		r.files = append(r.files, teamRuntimeResourceFile{path: resource.Path, sha: resource.SHA256, size: int64(resource.SizeBytes), limit: 16777216})
	}
	// No callbacks see r until all initial reads and the final pass succeed.
	identities := map[string]bool{}
	for i := range r.files {
		if err = r.checkLocked(); err != nil {
			return nil, err
		}
		f := &r.files[i]
		f.lease, f.identity, err = openRuntimeCandidateFile(in.Root, f.path, &in.RootIdentity, f.limit)
		if err != nil {
			return nil, r.failLocked(err)
		}
		if f.identity == "" || identities[f.identity] {
			return nil, r.failLocked(runtimeResourceError("physical_alias"))
		}
		identities[f.identity] = true
		if int64(len(f.lease.raw)) != f.size || teamNativeDigest(f.lease.raw) != f.sha {
			return nil, r.failLocked(runtimeResourceError("bytes"))
		}
	}
	if err = r.verifyLocked(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.stop = context.AfterFunc(ctx, func() { r.Close() })
	err = r.checkLocked()
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return r, nil
}

func clearRuntimeBytes(raw []byte) {
	for i := range raw {
		raw[i] = 0
	}
}

func (r *teamRuntimeResources) failLocked(err error) error {
	if r.failed == nil {
		r.failed = err
		r.cancel()
		if r.stop != nil {
			r.stop()
		}
		for i := len(r.files) - 1; i >= 0; i-- {
			if l := r.files[i].lease; l != nil {
				clearRuntimeBytes(l.raw)
				l.raw = nil
				l.close()
				r.files[i].lease = nil
			}
		}
	}
	return r.failed
}

func (r *teamRuntimeResources) checkLocked() error {
	if r.failed != nil {
		return r.failed
	}
	if err := r.ctx.Err(); err != nil {
		return r.failLocked(err)
	}
	if err := r.current(); err != nil {
		return r.failLocked(err)
	}
	for _, f := range r.files {
		if f.lease != nil {
			if err := f.lease.check(); err != nil {
				return r.failLocked(err)
			}
		}
	}
	return nil
}

func (r *teamRuntimeResources) Check() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.checkLocked()
}

func (r *teamRuntimeResources) Read(requestPath string) (teamRuntimeResourceData, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.checkLocked(); err != nil {
		return teamRuntimeResourceData{}, err
	}
	i, ok := r.routes[requestPath]
	if !ok {
		return teamRuntimeResourceData{}, r.failLocked(runtimeResourceError("unknown_path"))
	}
	return teamRuntimeResourceData{Index: i, Resource: r.manifest.Resources[i], Bytes: append([]byte(nil), r.files[i+2].lease.raw...)}, nil
}

func (r *teamRuntimeResources) verifyLocked() error {
	if err := r.checkLocked(); err != nil {
		return err
	}
	for _, f := range r.files {
		l, identity, err := openRuntimeCandidateFile(r.input.Root, f.path, &r.input.RootIdentity, f.limit)
		if l != nil {
			if err == nil && (identity != f.identity || int64(len(l.raw)) != f.size || teamNativeDigest(l.raw) != f.sha) {
				err = runtimeResourceError("final_bytes")
			}
			clearRuntimeBytes(l.raw)
			l.raw = nil
			l.close()
		}
		if err != nil {
			return r.failLocked(err)
		}
		if err = r.checkLocked(); err != nil {
			return err
		}
	}
	return nil
}

func (r *teamRuntimeResources) Verify() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.verifyLocked()
}

func (r *teamRuntimeResources) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failLocked(runtimeResourceError("closed"))
}
