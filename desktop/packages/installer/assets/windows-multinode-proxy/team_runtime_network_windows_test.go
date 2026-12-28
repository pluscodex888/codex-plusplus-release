//go:build windows

package main

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestTeamRuntimeNetworkABI(t *testing.T) {
	// These are WinSDK amd64 C ABI sizes/offsets, not sizeof-derived expectations.
	checks := map[string][2]uintptr{
		"pointer":           {unsafe.Sizeof(uintptr(0)), 8},
		"session":           {unsafe.Sizeof(teamRuntimeWFPSession{}), 72},
		"session.sid":       {unsafe.Offsetof(teamRuntimeWFPSession{}.SID), 48},
		"session.kernel":    {unsafe.Offsetof(teamRuntimeWFPSession{}.KernelMode), 64},
		"blob":              {unsafe.Sizeof(teamRuntimeWFPBlob{}), 16},
		"value":             {unsafe.Sizeof(teamRuntimeWFPValue{}), 16},
		"value.data":        {unsafe.Offsetof(teamRuntimeWFPValue{}.Data), 8},
		"sublayer":          {unsafe.Sizeof(teamRuntimeWFPSubLayer{}), 72},
		"sublayer.weight":   {unsafe.Offsetof(teamRuntimeWFPSubLayer{}.Weight), 64},
		"condition":         {unsafe.Sizeof(teamRuntimeWFPCondition{}), 40},
		"condition.value":   {unsafe.Offsetof(teamRuntimeWFPCondition{}.Value), 24},
		"action":            {unsafe.Sizeof(teamRuntimeWFPAction{}), 20},
		"filter":            {unsafe.Sizeof(teamRuntimeWFPFilter{}), 200},
		"filter.layer":      {unsafe.Offsetof(teamRuntimeWFPFilter{}.Layer), 64},
		"filter.weight":     {unsafe.Offsetof(teamRuntimeWFPFilter{}.Weight), 96},
		"filter.conditions": {unsafe.Offsetof(teamRuntimeWFPFilter{}.Conditions), 120},
		"filter.action":     {unsafe.Offsetof(teamRuntimeWFPFilter{}.Action), 128},
		"filter.context":    {unsafe.Offsetof(teamRuntimeWFPFilter{}.Context), 152},
		"filter.reserved":   {unsafe.Offsetof(teamRuntimeWFPFilter{}.Reserved), 168},
		"filter.id":         {unsafe.Offsetof(teamRuntimeWFPFilter{}.ID), 176},
		"filter.effective":  {unsafe.Offsetof(teamRuntimeWFPFilter{}.Effective), 184},
	}
	for name, sizes := range checks {
		t.Run(name, func(t *testing.T) {
			if sizes[0] != sizes[1] {
				t.Fatalf("ABI got %d want %d", sizes[0], sizes[1])
			}
		})
	}
	for i, id := range []string{
		"{7956fda3-8929-40b9-8b56-3a66d6a61e75}", "{62331a49-377a-4a2b-b556-65567390c519}",
		"{42c85cd0-65d3-4647-863d-1a098bbbaf4a}", "{552ac34f-40af-4202-aec2-d629ed430e34}",
	} {
		want, err := windows.GUIDFromString(id)
		if err != nil || teamRuntimeWFPLayers[i] != want {
			t.Fatalf("layer %d", i)
		}
	}
	if teamRuntimeWFPDynamic != 1 || teamRuntimeWFPSID != 13 || teamRuntimeWFPBlock != 0x1001 || teamRuntimeWFPAuthn != 10 {
		t.Fatal("SDK constants")
	}
	want, _ := windows.GUIDFromString("{a29d7f68-5faa-434e-b888-7ca76292ecb0}")
	if teamRuntimeWFPPackage != want {
		t.Fatal("package condition GUID")
	}
}

type teamRuntimeNetworkFake struct {
	t             *testing.T
	calls         []string
	fail          string
	failErr       error
	closeFailures int
	keepRules     bool
	mutate        func(*teamRuntimeNetworkRule)
	sub           windows.GUID
	filters       int
	opens         int
	rules         map[uint64]teamRuntimeNetworkRule
}

func (a *teamRuntimeNetworkFake) call(name string) error {
	a.calls = append(a.calls, name)
	if name == a.fail {
		return fmt.Errorf("%s: %w", name, a.failErr)
	}
	return nil
}
func (a *teamRuntimeNetworkFake) open(s *teamRuntimeWFPSession) (windows.Handle, error) {
	if s.Flags != teamRuntimeWFPDynamic || s.Timeout != 2000 || s.KernelMode != 0 || s.SID != nil || s.Username != nil {
		a.t.Fatal("non-dynamic or privileged session")
	}
	if err := a.call("open"); err != nil {
		return 0, err
	}
	a.opens++
	return windows.Handle(a.opens), nil
}
func (a *teamRuntimeNetworkFake) close(h windows.Handle) error {
	if err := a.call("close"); err != nil {
		return err
	}
	if a.closeFailures > 0 {
		a.closeFailures--
		return syscall.ERROR_ACCESS_DENIED
	}
	if h == 1 && !a.keepRules {
		a.rules = nil
	}
	return nil
}
func (a *teamRuntimeNetworkFake) begin(windows.Handle) error  { return a.call("begin") }
func (a *teamRuntimeNetworkFake) commit(windows.Handle) error { return a.call("commit") }
func (a *teamRuntimeNetworkFake) abort(windows.Handle) error  { return a.call("abort") }
func (a *teamRuntimeNetworkFake) addSubLayer(_ windows.Handle, s *teamRuntimeWFPSubLayer) error {
	if s.Flags != 0 || s.ProviderKey != nil || s.ProviderData.Size != 0 || s.ProviderData.Data != nil || s.Weight != 0xffff || s.Key == (windows.GUID{}) {
		a.t.Fatal("persistent/provider or invalid sublayer")
	}
	a.sub = s.Key
	return a.call("sublayer")
}
func (a *teamRuntimeNetworkFake) addFilter(_ windows.Handle, f *teamRuntimeWFPFilter) (uint64, error) {
	i := a.filters
	a.filters++
	if f.Flags != 0 || f.ProviderKey != nil || f.ProviderData.Size != 0 || f.Weight.Type != 0 || f.Weight.Data != nil ||
		f.NumConditions != 1 || f.Conditions == nil || f.Layer != teamRuntimeWFPLayers[i] || f.SubLayer != a.sub ||
		f.Action.Type != teamRuntimeWFPBlock || f.Action.Key != (windows.GUID{}) || f.Context != ([2]uint64{}) || f.Reserved != nil {
		a.t.Fatal("filter is not exact transient block")
	}
	c := f.Conditions
	if c.Field != teamRuntimeWFPPackage || c.Match != 0 || c.Value.Type != teamRuntimeWFPSID || c.Value.Data == nil {
		a.t.Fatal("missing SID restriction")
	}
	if err := a.call(fmt.Sprintf("filter%d", i)); err != nil {
		return 0, err
	}
	if a.rules == nil {
		a.rules = make(map[uint64]teamRuntimeNetworkRule)
	}
	id := uint64(i + 100)
	a.rules[id] = teamRuntimeNetworkRule{ID: id, Key: f.Key, Layer: f.Layer, SubLayer: f.SubLayer, Flags: f.Flags, Action: f.Action.Type,
		Count: f.NumConditions, Field: c.Field, Match: c.Match, Type: c.Value.Type, SID: (*windows.SID)(c.Value.Data).String()}
	return id, nil
}
func (a *teamRuntimeNetworkFake) rule(_ windows.Handle, id uint64) (teamRuntimeNetworkRule, error) {
	if err := a.call("query"); err != nil {
		return teamRuntimeNetworkRule{}, err
	}
	r, ok := a.rules[id]
	if !ok {
		return r, syscall.Errno(windows.FWP_E_FILTER_NOT_FOUND)
	}
	if a.mutate != nil {
		a.mutate(&r)
	}
	return r, nil
}
func teamRuntimeNetworkTestIdentity(t *testing.T) *teamRuntimeAppContainer {
	t.Helper()
	sid, err := windows.StringToSid("S-1-15-2-111-222-333-444-555-666-777")
	if err != nil {
		t.Fatal(err)
	}
	return &teamRuntimeAppContainer{sid: sid}
}

func TestTeamRuntimeNetworkTransaction(t *testing.T) {
	api := &teamRuntimeNetworkFake{t: t}
	a := teamRuntimeNetworkTestIdentity(t)
	f, err := openTeamRuntimeNetworkFenceWithAPI(a, api)
	if err != nil {
		t.Fatal(err)
	}
	if f.sid == a.sid {
		t.Fatal("caller SID was not copied")
	}
	want := []string{"open", "begin", "sublayer", "filter0", "filter1", "filter2", "filter3", "commit", "query", "query", "query", "query"}
	if !reflect.DeepEqual(api.calls, want) {
		t.Fatalf("transaction %v", api.calls)
	}
	ids := f.FilterIDs()
	ids[0] = 999
	if f.FilterIDs()[0] != 100 {
		t.Fatal("ID copy changed fence")
	}
	if err = f.verifyRemoved(); err == nil {
		t.Fatal("open fence claimed removed")
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	before := len(api.calls)
	if err = f.Close(); err != nil || len(api.calls) != before {
		t.Fatal("Close not idempotent")
	}
	if err = f.verifyActive(); err == nil {
		t.Fatal("closed fence claimed active")
	}
	if err = f.verifyRemoved(); err != nil {
		t.Fatal(err)
	}
	if api.opens != 2 || len(api.rules) != 0 {
		t.Fatal("removal did not use fresh engine")
	}
}

func TestTeamRuntimeNetworkCreationFailureCleanup(t *testing.T) {
	for _, stage := range []string{"open", "begin", "sublayer", "filter0", "filter1", "filter2", "filter3", "commit", "query"} {
		t.Run(stage, func(t *testing.T) {
			original := syscall.ERROR_ACCESS_DENIED
			api := &teamRuntimeNetworkFake{t: t, fail: stage, failErr: original}
			f, err := openTeamRuntimeNetworkFenceWithAPI(teamRuntimeNetworkTestIdentity(t), api)
			if f != nil || !errors.Is(err, original) || !strings.Contains(err.Error(), stage) {
				t.Fatalf("original failure lost %v", err)
			}
			abort, close := 0, 0
			for _, name := range api.calls {
				if name == "abort" {
					abort++
				}
				if name == "close" {
					close++
				}
			}
			wantClose, wantAbort := 1, 1
			if stage == "open" {
				wantClose = 0
				wantAbort = 0
			}
			if stage == "begin" || stage == "query" {
				wantAbort = 0
			}
			if abort != wantAbort || close != wantClose || len(api.rules) != 0 {
				t.Fatalf("cleanup %v", api.calls)
			}
		})
	}
}

func TestTeamRuntimeNetworkRuleEvidence(t *testing.T) {
	for name, mutate := range map[string]func(*teamRuntimeNetworkRule){
		"sid":                 func(r *teamRuntimeNetworkRule) { r.SID = "S-1-15-2-999-222-333-444-555-666-777" },
		"layer":               func(r *teamRuntimeNetworkRule) { r.Layer = windows.GUID{} },
		"sublayer":            func(r *teamRuntimeNetworkRule) { r.SubLayer = windows.GUID{} },
		"filter-key":          func(r *teamRuntimeNetworkRule) { r.Key = windows.GUID{} },
		"id":                  func(r *teamRuntimeNetworkRule) { r.ID++ },
		"persistent":          func(r *teamRuntimeNetworkRule) { r.Flags = 1 },
		"permit":              func(r *teamRuntimeNetworkRule) { r.Action = 0x1002 },
		"unconditional":       func(r *teamRuntimeNetworkRule) { r.Count = 0 },
		"different-condition": func(r *teamRuntimeNetworkRule) { r.Field = windows.GUID{} },
		"not-equal":           func(r *teamRuntimeNetworkRule) { r.Match = 10 },
		"not-sid":             func(r *teamRuntimeNetworkRule) { r.Type = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			api := &teamRuntimeNetworkFake{t: t, mutate: mutate}
			f, err := openTeamRuntimeNetworkFenceWithAPI(teamRuntimeNetworkTestIdentity(t), api)
			if f != nil || err == nil || !strings.Contains(err.Error(), "identity mismatch") || len(api.rules) != 0 {
				t.Fatalf("bad rule accepted/retained: %v", err)
			}
		})
	}
}

func TestTeamRuntimeNetworkReadbackFlags(t *testing.T) {
	// BFE may add INDEXED while retaining the same transient exact-SID rule.
	// Creation still submits flags=0 (asserted by the fake); no other bit is safe.
	for _, tc := range []struct {
		name    string
		flags   uint32
		allowed bool
	}{
		{"plain", 0, true},
		{"indexed", 0x40, true},
		{"persistent", 1, false},
		{"indexed-persistent", 0x41, false},
		{"disabled", 0x20, false},
		{"indexed-disabled", 0x60, false},
		{"boottime", 2, false},
		{"indexed-boottime", 0x42, false},
		{"unknown", 0x80000000, false},
		{"indexed-unknown", 0x80000040, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &teamRuntimeNetworkFake{t: t, mutate: func(r *teamRuntimeNetworkRule) { r.Flags = tc.flags }}
			f, err := openTeamRuntimeNetworkFenceWithAPI(teamRuntimeNetworkTestIdentity(t), api)
			if tc.allowed {
				if err != nil || f == nil {
					t.Fatalf("safe readback rejected: %v", err)
				}
				if err = f.verifyActive(); err != nil {
					t.Fatal(err)
				}
				if err = f.Close(); err != nil {
					t.Fatal(err)
				}
			} else if f != nil || err == nil || !strings.Contains(err.Error(), "identity mismatch") {
				t.Fatalf("unsafe flags accepted: %#x err=%v", tc.flags, err)
			}
			if len(api.rules) != 0 {
				t.Fatal("filter cleanup not completed")
			}
		})
	}
}

func TestTeamRuntimeNetworkCloseAndRemovalFailures(t *testing.T) {
	api := &teamRuntimeNetworkFake{t: t}
	f, err := openTeamRuntimeNetworkFenceWithAPI(teamRuntimeNetworkTestIdentity(t), api)
	if err != nil {
		t.Fatal(err)
	}
	api.closeFailures = 1
	if err = f.Close(); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) || f.engine == 0 {
		t.Fatalf("close failure lost handle %v", err)
	}
	api.keepRules = true
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.verifyRemoved(); err == nil || !strings.Contains(err.Error(), "remains") {
		t.Fatalf("residual filter accepted %v", err)
	}
	api.rules = nil
	api.fail = "query"
	api.failErr = syscall.ERROR_ACCESS_DENIED
	if err = f.verifyRemoved(); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatalf("query denial counted as removed %v", err)
	}
	api.fail = ""
	if err = f.verifyRemoved(); err != nil {
		t.Fatal(err)
	}
}

func TestTeamRuntimeNetworkInvalidIdentityHasNoOSCalls(t *testing.T) {
	wrong, _ := windows.StringToSid("S-1-5-18")
	for _, a := range []*teamRuntimeAppContainer{nil, {}, {sid: wrong}} {
		api := &teamRuntimeNetworkFake{t: t}
		if f, err := openTeamRuntimeNetworkFenceWithAPI(a, api); f != nil || err == nil || len(api.calls) != 0 {
			t.Fatal("invalid identity reached WFP")
		}
	}
}

func TestTeamRuntimeNetworkFailedCleanupRetainsOwner(t *testing.T) {
	for _, stage := range []string{"begin", "filter2", "query"} {
		t.Run(stage, func(t *testing.T) {
			api := &teamRuntimeNetworkFake{t: t, fail: stage, failErr: windows.ERROR_INVALID_DATA, closeFailures: 1}
			f, err := openTeamRuntimeNetworkFenceWithAPI(teamRuntimeNetworkTestIdentity(t), api)
			if f == nil || f.engine == 0 || !errors.Is(err, windows.ERROR_INVALID_DATA) || !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
				t.Fatalf("lost cleanup owner or error: fence=%v err=%v", f, err)
			}
			api.fail = ""
			if err = f.Close(); err != nil || f.engine != 0 || len(api.rules) != 0 {
				t.Fatalf("failed cleanup retry: %v", err)
			}
		})
	}
	api := &teamRuntimeNetworkFake{t: t}
	f, err := openTeamRuntimeNetworkFenceWithAPI(teamRuntimeNetworkTestIdentity(t), api)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	api.closeFailures = 1
	if err = f.verifyRemoved(); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) || f.queryEngine == 0 {
		t.Fatalf("lost query cleanup owner: %v", err)
	}
	if err = f.Close(); err != nil || f.queryEngine != 0 {
		t.Fatalf("query close retry: %v", err)
	}
	if err = f.verifyRemoved(); err != nil {
		t.Fatal(err)
	}
}
