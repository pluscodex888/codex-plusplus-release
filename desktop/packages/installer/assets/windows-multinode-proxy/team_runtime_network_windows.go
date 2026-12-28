//go:build windows

package main

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Layouts/constants are from Microsoft's fwpmtypes.h/fwptypes.h/fwpmu.h:
// https://github.com/microsoft/win32metadata/tree/main/generation/WinSDK/RecompiledIdlHeaders
// This internal amd64 fence changes neither WFAS profiles nor service state.
// Its caller must keep it alive until the complete owned process job is empty.
const (
	teamRuntimeWFPDynamic = 1
	teamRuntimeWFPSID     = 13
	teamRuntimeWFPBlock   = 0x1001
	teamRuntimeWFPIndexed = 0x40 // FWPM_FILTER_FLAG_INDEXED: classification lookup optimization
	teamRuntimeWFPAuthn   = 10   // RPC_C_AUTHN_WINNT
	teamRuntimeWFPTimeout = 2000
)

var teamRuntimeWFPLayers = [4]windows.GUID{
	{Data1: 0xc38d57d1, Data2: 0x05a7, Data3: 0x4c33, Data4: [8]byte{0x90, 0x4f, 0x7f, 0xbc, 0xee, 0xe6, 0x0e, 0x82}},
	{Data1: 0x4a72393b, Data2: 0x319f, Data3: 0x44bc, Data4: [8]byte{0x84, 0xc3, 0xba, 0x54, 0xdc, 0xb3, 0xb6, 0xb4}},
	{Data1: 0xe1cd9fe7, Data2: 0xf4b5, Data3: 0x4273, Data4: [8]byte{0x96, 0xc0, 0x59, 0x2e, 0x48, 0x7b, 0x86, 0x50}},
	{Data1: 0xa3b42c97, Data2: 0x9f04, Data3: 0x4672, Data4: [8]byte{0xb8, 0x7e, 0xce, 0xe9, 0xc4, 0x83, 0x25, 0x7f}},
}

var teamRuntimeWFPPackage = windows.GUID{Data1: 0x71bc78fa, Data2: 0xf17c, Data3: 0x4997, Data4: [8]byte{0xa6, 0x02, 0x6a, 0xbb, 0x26, 0x1f, 0x35, 0x1c}}

type teamRuntimeWFPDisplay struct{ Name, Description *uint16 }
type teamRuntimeWFPSession struct {
	Key            windows.GUID
	Display        teamRuntimeWFPDisplay
	Flags, Timeout uint32
	ProcessID      uint32
	SID            *windows.SID
	Username       *uint16
	KernelMode     int32
}
type teamRuntimeWFPBlob struct {
	Size uint32
	Data *byte
}

// Only EMPTY and SID arms are used. Keep SID as a real Go pointer, not uintptr.
type teamRuntimeWFPValue struct {
	Type uint32
	Data unsafe.Pointer
}
type teamRuntimeWFPSubLayer struct {
	Key          windows.GUID
	Display      teamRuntimeWFPDisplay
	Flags        uint32
	ProviderKey  *windows.GUID
	ProviderData teamRuntimeWFPBlob
	Weight       uint16
}
type teamRuntimeWFPCondition struct {
	Field windows.GUID
	Match uint32
	Value teamRuntimeWFPValue
}
type teamRuntimeWFPAction struct {
	Type uint32
	Key  windows.GUID
}
type teamRuntimeWFPFilter struct {
	Key           windows.GUID
	Display       teamRuntimeWFPDisplay
	Flags         uint32
	ProviderKey   *windows.GUID
	ProviderData  teamRuntimeWFPBlob
	Layer         windows.GUID
	SubLayer      windows.GUID
	Weight        teamRuntimeWFPValue
	NumConditions uint32
	Conditions    *teamRuntimeWFPCondition
	Action        teamRuntimeWFPAction
	Context       [2]uint64 // union(UINT64, GUID): 16 bytes, aligned to 8
	Reserved      *windows.GUID
	ID            uint64
	Effective     teamRuntimeWFPValue
}

type teamRuntimeNetworkRule struct {
	ID            uint64
	Key, Layer    windows.GUID
	SubLayer      windows.GUID
	Flags, Action uint32
	Count         uint32
	Field         windows.GUID
	Match, Type   uint32
	SID           string
}

// The seam covers only this transaction's OS calls, for cleanup fault tests.
type teamRuntimeNetworkAPI interface {
	open(*teamRuntimeWFPSession) (windows.Handle, error)
	close(windows.Handle) error
	begin(windows.Handle) error
	commit(windows.Handle) error
	abort(windows.Handle) error
	addSubLayer(windows.Handle, *teamRuntimeWFPSubLayer) error
	addFilter(windows.Handle, *teamRuntimeWFPFilter) (uint64, error)
	rule(windows.Handle, uint64) (teamRuntimeNetworkRule, error)
}

type teamRuntimeNetworkFence struct {
	mu          sync.Mutex
	api         teamRuntimeNetworkAPI
	engine      windows.Handle
	queryEngine windows.Handle
	sid         *windows.SID
	subLayer    windows.GUID
	keys        [4]windows.GUID
	ids         [4]uint64
}

func openTeamRuntimeNetworkFence(a *teamRuntimeAppContainer) (*teamRuntimeNetworkFence, error) {
	if !a.valid() || runtime.GOARCH != "amd64" {
		return nil, errors.New("team_runtime_network: invalid AppContainer or unsupported ABI")
	}
	api, err := newTeamRuntimeNetworkNative()
	if err != nil {
		return nil, err
	}
	return openTeamRuntimeNetworkFenceWithAPI(a, api)
}

func teamRuntimeNetworkSession() *teamRuntimeWFPSession {
	name, _ := windows.UTF16PtrFromString("Team runtime ephemeral network fence")
	return &teamRuntimeWFPSession{Display: teamRuntimeWFPDisplay{Name: name}, Flags: teamRuntimeWFPDynamic, Timeout: teamRuntimeWFPTimeout}
}

// On an OS cleanup failure this returns a nonnil owner together with an error.
// The caller must not launch a child and must retain/Close that owner again.
func openTeamRuntimeNetworkFenceWithAPI(a *teamRuntimeAppContainer, api teamRuntimeNetworkAPI) (result *teamRuntimeNetworkFence, err error) {
	if !a.valid() || api == nil || runtime.GOARCH != "amd64" {
		return nil, errors.New("team_runtime_network: invalid AppContainer or unsupported ABI")
	}
	sid, err := a.sid.Copy()
	if err != nil {
		return nil, fmt.Errorf("team_runtime_network copy SID: %w", err)
	}
	f := &teamRuntimeNetworkFence{api: api, sid: sid}
	if f.subLayer, err = windows.GenerateGUID(); err != nil {
		return nil, fmt.Errorf("team_runtime_network sublayer GUID: %w", err)
	}
	for i := range f.keys {
		if f.keys[i], err = windows.GenerateGUID(); err != nil {
			return nil, fmt.Errorf("team_runtime_network filter GUID %d: %w", i, err)
		}
	}
	if f.engine, err = api.open(teamRuntimeNetworkSession()); err != nil {
		return nil, err
	}
	if f.engine == 0 {
		return nil, errors.New("team_runtime_network: engine returned zero handle")
	}
	transaction := false
	defer func() {
		if err != nil {
			if transaction {
				err = errors.Join(err, api.abort(f.engine))
			}
			if closeErr := api.close(f.engine); closeErr != nil {
				err = errors.Join(err, closeErr)
				result = f
			} else {
				f.engine = 0
			}
		}
	}()
	if err = api.begin(f.engine); err != nil {
		return nil, err
	}
	transaction = true
	name, _ := windows.UTF16PtrFromString("Team runtime exact package deny")
	sub := teamRuntimeWFPSubLayer{Key: f.subLayer, Display: teamRuntimeWFPDisplay{Name: name}, Weight: 0xffff}
	if err = api.addSubLayer(f.engine, &sub); err != nil {
		return nil, err
	}
	condition := teamRuntimeWFPCondition{Field: teamRuntimeWFPPackage, Value: teamRuntimeWFPValue{Type: teamRuntimeWFPSID, Data: unsafe.Pointer(sid)}}
	for i, layer := range teamRuntimeWFPLayers {
		filter := teamRuntimeWFPFilter{Key: f.keys[i], Display: sub.Display, Layer: layer, SubLayer: f.subLayer,
			NumConditions: 1, Conditions: &condition, Action: teamRuntimeWFPAction{Type: teamRuntimeWFPBlock}}
		if f.ids[i], err = api.addFilter(f.engine, &filter); err != nil {
			return nil, fmt.Errorf("team_runtime_network add filter %d: %w", i, err)
		}
		if f.ids[i] == 0 {
			return nil, errors.New("team_runtime_network: zero filter ID")
		}
		for _, old := range f.ids[:i] {
			if old == f.ids[i] {
				return nil, errors.New("team_runtime_network: duplicate filter ID")
			}
		}
	}
	if err = api.commit(f.engine); err != nil {
		return nil, err
	}
	transaction = false
	// A successful add/commit alone is not our active-rule evidence.
	if err = f.verifyActive(); err != nil {
		return nil, err
	}
	runtime.KeepAlive(sid)
	return f, nil
}

func (f *teamRuntimeNetworkFence) FilterIDs() [4]uint64 {
	if f == nil {
		return [4]uint64{}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ids
}

func (f *teamRuntimeNetworkFence) verifyActive() error {
	if f == nil {
		return errors.New("team_runtime_network: nil fence")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.engine == 0 {
		return errors.New("team_runtime_network: fence closed")
	}
	for i, id := range f.ids {
		rule, err := f.api.rule(f.engine, id)
		if err != nil {
			return fmt.Errorf("team_runtime_network verify filter %d: %w", i, err)
		}
		if rule.ID != id || rule.Key != f.keys[i] || rule.Layer != teamRuntimeWFPLayers[i] || rule.SubLayer != f.subLayer ||
			(rule.Flags != 0 && rule.Flags != teamRuntimeWFPIndexed) || rule.Action != teamRuntimeWFPBlock || rule.Count != 1 || rule.Field != teamRuntimeWFPPackage ||
			rule.Match != 0 || rule.Type != teamRuntimeWFPSID || rule.SID != f.sid.String() {
			// Only this ephemeral rule's identifiers and fixed policy fields are
			// logged. Do not hide an OS readback difference behind a generic error.
			want := teamRuntimeNetworkRule{ID: id, Key: f.keys[i], Layer: teamRuntimeWFPLayers[i], SubLayer: f.subLayer,
				Action: teamRuntimeWFPBlock, Count: 1, Field: teamRuntimeWFPPackage, Type: teamRuntimeWFPSID, SID: f.sid.String()}
			return fmt.Errorf("team_runtime_network: active filter %d identity mismatch: got=%+v want=%+v allowed_flags=0|0x%08x", i, rule, want, teamRuntimeWFPIndexed)
		}
	}
	return nil
}

// Close is retryable if the OS reports failure, and otherwise idempotent. IDs
// remain available for a separate engine's post-close reclamation query.
func (f *teamRuntimeNetworkFence) Close() (err error) {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.engine != 0 {
		if closeErr := f.api.close(f.engine); closeErr != nil {
			err = closeErr
		} else {
			f.engine = 0
		}
	}
	if f.queryEngine != 0 {
		if closeErr := f.api.close(f.queryEngine); closeErr != nil {
			err = errors.Join(err, closeErr)
		} else {
			f.queryEngine = 0
		}
	}
	return err
}

func (f *teamRuntimeNetworkFence) verifyRemoved() (err error) {
	if f == nil {
		return errors.New("team_runtime_network: nil fence")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.engine != 0 {
		return errors.New("team_runtime_network: fence still open")
	}
	if f.queryEngine != 0 {
		if closeErr := f.api.close(f.queryEngine); closeErr != nil {
			return closeErr
		}
		f.queryEngine = 0
	}
	engine, err := f.api.open(teamRuntimeNetworkSession())
	if err != nil {
		return err
	}
	if engine == 0 {
		return errors.New("team_runtime_network: query engine returned zero handle")
	}
	f.queryEngine = engine
	defer func() {
		if closeErr := f.api.close(engine); closeErr != nil {
			err = errors.Join(err, closeErr)
		} else {
			f.queryEngine = 0
		}
	}()
	for i, id := range f.ids {
		_, queryErr := f.api.rule(engine, id)
		if errors.Is(queryErr, syscall.Errno(windows.FWP_E_FILTER_NOT_FOUND)) {
			continue
		}
		if queryErr != nil {
			return fmt.Errorf("team_runtime_network verify removal %d: %w", i, queryErr)
		}
		return fmt.Errorf("team_runtime_network: filter %d remains after close", i)
	}
	return nil
}

type teamRuntimeNetworkNative struct {
	engineOpen, engineClose, txnBegin, txnCommit, txnAbort *windows.LazyProc
	subLayerAdd, filterAdd, filterGet, free                *windows.LazyProc
}

func newTeamRuntimeNetworkNative() (*teamRuntimeNetworkNative, error) {
	dll := windows.NewLazySystemDLL("fwpuclnt.dll")
	n := &teamRuntimeNetworkNative{dll.NewProc("FwpmEngineOpen0"), dll.NewProc("FwpmEngineClose0"), dll.NewProc("FwpmTransactionBegin0"),
		dll.NewProc("FwpmTransactionCommit0"), dll.NewProc("FwpmTransactionAbort0"), dll.NewProc("FwpmSubLayerAdd0"),
		dll.NewProc("FwpmFilterAdd0"), dll.NewProc("FwpmFilterGetById0"), dll.NewProc("FwpmFreeMemory0")}
	for _, proc := range []*windows.LazyProc{n.engineOpen, n.engineClose, n.txnBegin, n.txnCommit, n.txnAbort, n.subLayerAdd, n.filterAdd, n.filterGet, n.free} {
		if err := proc.Find(); err != nil {
			return nil, fmt.Errorf("team_runtime_network load %s: %w", proc.Name, err)
		}
	}
	return n, nil
}

// Like LazyProc.Call, pointer arguments must escape before conversion. This
// wrapper must not leave a stack pointer hidden in uintptr across a Go call.
//
//go:uintptrescapes
func teamRuntimeWFPCall(proc *windows.LazyProc, args ...uintptr) error {
	status, _, _ := proc.Call(args...)
	if uint32(status) != 0 {
		return fmt.Errorf("team_runtime_network %s (0x%08x): %w", proc.Name, uint32(status), syscall.Errno(uint32(status)))
	}
	return nil
}

func (n *teamRuntimeNetworkNative) open(session *teamRuntimeWFPSession) (windows.Handle, error) {
	var h windows.Handle
	err := teamRuntimeWFPCall(n.engineOpen, 0, teamRuntimeWFPAuthn, 0, uintptr(unsafe.Pointer(session)), uintptr(unsafe.Pointer(&h)))
	runtime.KeepAlive(session)
	return h, err
}
func (n *teamRuntimeNetworkNative) close(h windows.Handle) error {
	return teamRuntimeWFPCall(n.engineClose, uintptr(h))
}
func (n *teamRuntimeNetworkNative) begin(h windows.Handle) error {
	return teamRuntimeWFPCall(n.txnBegin, uintptr(h), 0)
}
func (n *teamRuntimeNetworkNative) commit(h windows.Handle) error {
	return teamRuntimeWFPCall(n.txnCommit, uintptr(h))
}
func (n *teamRuntimeNetworkNative) abort(h windows.Handle) error {
	return teamRuntimeWFPCall(n.txnAbort, uintptr(h))
}
func (n *teamRuntimeNetworkNative) addSubLayer(h windows.Handle, sub *teamRuntimeWFPSubLayer) error {
	err := teamRuntimeWFPCall(n.subLayerAdd, uintptr(h), uintptr(unsafe.Pointer(sub)), 0)
	runtime.KeepAlive(sub)
	return err
}
func (n *teamRuntimeNetworkNative) addFilter(h windows.Handle, filter *teamRuntimeWFPFilter) (uint64, error) {
	var id uint64
	err := teamRuntimeWFPCall(n.filterAdd, uintptr(h), uintptr(unsafe.Pointer(filter)), 0, uintptr(unsafe.Pointer(&id)))
	runtime.KeepAlive(filter)
	return id, err
}
func (n *teamRuntimeNetworkNative) rule(h windows.Handle, id uint64) (teamRuntimeNetworkRule, error) {
	var filter *teamRuntimeWFPFilter
	if err := teamRuntimeWFPCall(n.filterGet, uintptr(h), uintptr(id), uintptr(unsafe.Pointer(&filter))); err != nil {
		return teamRuntimeNetworkRule{}, err
	}
	if filter == nil {
		return teamRuntimeNetworkRule{}, errors.New("team_runtime_network: null queried filter")
	}
	defer n.free.Call(uintptr(unsafe.Pointer(&filter)))
	rule := teamRuntimeNetworkRule{ID: filter.ID, Key: filter.Key, Layer: filter.Layer, SubLayer: filter.SubLayer,
		Flags: filter.Flags, Action: filter.Action.Type, Count: filter.NumConditions}
	if filter.NumConditions == 1 && filter.Conditions != nil {
		c := filter.Conditions
		rule.Field, rule.Match, rule.Type = c.Field, c.Match, c.Value.Type
		if c.Value.Type == teamRuntimeWFPSID && c.Value.Data != nil {
			sid := (*windows.SID)(c.Value.Data)
			if sid.IsValid() {
				rule.SID = sid.String()
			}
		}
	}
	return rule, nil
}
