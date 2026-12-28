package service

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const teamVisualRequestBatch = 32

var teamVisualRequestMonitor = struct {
	sync.Mutex
	running bool
	after   string
	wake    chan struct{}
}{wake: make(chan struct{}, 1)}

func wakeTeamVisualRequestMonitor() {
	select {
	case teamVisualRequestMonitor.wake <- struct{}{}:
	default:
	}
}

func startTeamVisualRequestMonitor() {
	teamVisualRequestMonitor.Lock()
	if !teamVisualRequestMonitor.running {
		teamVisualRequestMonitor.running = true
		go runTeamVisualRequestMonitor()
	}
	teamVisualRequestMonitor.Unlock()
}

// One loop per process, deduplicated by the real grant, at most 32 checks per
// two-second pass with a single one-second DB deadline. No connection is held
// between ticks. Every instance checks its own requests, including non-master.
func runTeamVisualRequestMonitor() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	nextCheck := time.Time{}
	for {
		select {
		case <-ticker.C:
		case <-teamVisualRequestMonitor.wake:
		}
		teamVisualRequestMonitor.Lock()
		pending := teamVisualRequestSnapshot()
		if len(pending) == 0 {
			teamVisualRequestMonitor.running = false
			teamVisualRequestMonitor.after = ""
			teamVisualRequestMonitor.Unlock()
			return
		}
		after := teamVisualRequestMonitor.after
		teamVisualRequestMonitor.Unlock()
		if time.Now().Before(nextCheck) {
			continue
		}
		nextCheck = time.Now().Add(2 * time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		next, err := checkTeamVisualRequests(ctx, pending, after)
		cancel()
		teamVisualRequestMonitor.Lock()
		teamVisualRequestMonitor.after = next
		teamVisualRequestMonitor.Unlock()
		if err != nil {
			common.SysError("team visual withdrawal request check deferred: " + err.Error())
		}
	}
}

func teamVisualRequestSnapshot() map[string]*TeamRoleRelay {
	teamRoleRelayRequests.Lock()
	defer teamRoleRelayRequests.Unlock()
	result := map[string]*TeamRoleRelay{}
	for _, requests := range teamRoleRelayRequests.active {
		for _, request := range requests {
			o := request.observer
			if request.ctx.Err() == nil && o != nil && o.Authorization != nil && len(o.Authorization.Bundle.VisualDesignRefs) > 0 {
				result[o.Authorization.Metadata.GrantID] = o
			}
		}
	}
	return result
}

func checkTeamVisualRequests(ctx context.Context, pending map[string]*TeamRoleRelay, after string) (string, error) {
	ids := make([]string, 0, len(pending))
	for id := range pending {
		if id > after {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return "", nil
	}
	if len(ids) > teamVisualRequestBatch {
		ids = ids[:teamVisualRequestBatch]
	}
	var firstErr error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return after, err
		}
		o := pending[id]
		decision, err := teamVisualGrantRevocation(o.Service.DB.WithContext(ctx), o.Authorization.Run, id, false)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
		} else if decision != "" {
			cancelTeamVisualGrantRequests(id)
		}
		after = id
	}
	return after, firstErr
}

func cancelTeamVisualGrantRequests(grantID string) {
	teamRoleRelayRequests.Lock()
	defer teamRoleRelayRequests.Unlock()
	for _, requests := range teamRoleRelayRequests.active {
		for _, request := range requests {
			if request.observer != nil && request.observer.Authorization != nil && request.observer.Authorization.Metadata.GrantID == grantID {
				request.cancel(errTeamVisualGrantRevoked)
			}
		}
	}
}
