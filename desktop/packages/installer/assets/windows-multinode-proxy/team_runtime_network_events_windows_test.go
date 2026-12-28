//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Test-only, read-only observation of an already enabled WFP event log. These
// layouts are the WinSDK fwpmtypes.h/fwptypes.h amd64 ABI, not product capability.
// https://github.com/microsoft/win32metadata/tree/main/generation/WinSDK/RecompiledIdlHeaders
// A missing/overwritten event is incomplete evidence, never proof of a drop.
const (
	teamRuntimeDropClassify      = 3
	teamRuntimeDropUint32        = 3
	teamRuntimeDropRequiredFlags = 0x0000051f // protocol, addresses, ports, IP version, package SID
)

type teamRuntimeDropBlob struct {
	Size uint32
	Data *byte
}

type teamRuntimeDropValue struct {
	Type uint32
	Data uint64 // only the inline UINT32 arm is used
}

type teamRuntimeDropCondition struct {
	Field windows.GUID
	Match uint32
	Value teamRuntimeDropValue
}

type teamRuntimeDropTemplate struct {
	Since, Until windows.Filetime
	Count        uint32
	Conditions   *teamRuntimeDropCondition
}

type teamRuntimeDropHeader2 struct {
	Timestamp             windows.Filetime
	Flags, IPVersion      uint32
	Protocol              uint8
	Local, Remote         [4]uint32 // UINT32/16-byte union: size 16, alignment 4
	LocalPort, RemotePort uint16
	ScopeID               uint32
	AppID                 teamRuntimeDropBlob
	UserSID               *windows.SID
	AddressFamily         uint32
	PackageSID            *windows.SID
}

type teamRuntimeDropClassify2 struct {
	FilterID                                                 uint64
	LayerID                                                  uint16
	ReauthReason, OriginalProfile, CurrentProfile, Direction uint32
	IsLoopback                                               int32
	VSwitchID                                                teamRuntimeDropBlob
	VSwitchSourcePort, VSwitchDestinationPort                uint32
}

type teamRuntimeDropEvent2 struct {
	Header teamRuntimeDropHeader2
	Type   uint32
	Drop   *teamRuntimeDropClassify2 // union arm, read only after Type == CLASSIFY_DROP
}

type teamRuntimeObservedDrop struct {
	Timestamp      time.Time `json:"timestamp"`
	FilterID       uint64    `json:"filter_id"`
	LayerID        uint16    `json:"layer_id"`
	PackageSID     string    `json:"package_sid"`
	AppIDSHA256    string    `json:"app_id_sha256,omitempty"`
	HeaderFlags    uint32    `json:"header_flags"`
	IPVersion      uint32    `json:"ip_version"` // normalized 4 or 6
	Protocol       uint8     `json:"protocol"`
	Direction      string    `json:"direction"`
	MSFwpDirection uint32    `json:"ms_fwp_direction"`
	Loopback       bool      `json:"loopback"`
	LocalAddress   string    `json:"local_address"`
	RemoteAddress  string    `json:"remote_address"`
	LocalPort      uint16    `json:"local_port"`
	RemotePort     uint16    `json:"remote_port"`
	ScopeID        uint32    `json:"scope_id"`
}

func teamRuntimeDropABI() error {
	checks := [][2]uintptr{
		{unsafe.Sizeof(uintptr(0)), 8},
		{unsafe.Sizeof(teamRuntimeDropBlob{}), 16},
		{unsafe.Sizeof(teamRuntimeDropValue{}), 16},
		{unsafe.Offsetof(teamRuntimeDropValue{}.Data), 8},
		{unsafe.Sizeof(teamRuntimeDropCondition{}), 40},
		{unsafe.Offsetof(teamRuntimeDropCondition{}.Value), 24},
		{unsafe.Sizeof(teamRuntimeDropTemplate{}), 32},
		{unsafe.Offsetof(teamRuntimeDropTemplate{}.Conditions), 24},
		{unsafe.Sizeof(teamRuntimeDropHeader2{}), 104},
		{unsafe.Offsetof(teamRuntimeDropHeader2{}.Local), 20},
		{unsafe.Offsetof(teamRuntimeDropHeader2{}.Remote), 36},
		{unsafe.Offsetof(teamRuntimeDropHeader2{}.LocalPort), 52},
		{unsafe.Offsetof(teamRuntimeDropHeader2{}.AppID), 64},
		{unsafe.Offsetof(teamRuntimeDropHeader2{}.PackageSID), 96},
		{unsafe.Sizeof(teamRuntimeDropClassify2{}), 56},
		{unsafe.Offsetof(teamRuntimeDropClassify2{}.Direction), 24},
		{unsafe.Offsetof(teamRuntimeDropClassify2{}.IsLoopback), 28},
		{unsafe.Offsetof(teamRuntimeDropClassify2{}.VSwitchID), 32},
		{unsafe.Sizeof(teamRuntimeDropEvent2{}), 120},
		{unsafe.Offsetof(teamRuntimeDropEvent2{}.Type), 104},
		{unsafe.Offsetof(teamRuntimeDropEvent2{}.Drop), 112},
	}
	if runtime.GOARCH != "amd64" {
		return errors.New("team runtime drop observation requires the verified amd64 ABI")
	}
	for i, check := range checks {
		if check[0] != check[1] {
			return fmt.Errorf("team runtime drop ABI check %d: got %d want %d", i, check[0], check[1])
		}
	}
	return nil
}

func teamRuntimeDropStatus(name string, status uintptr) error {
	if uint32(status) == 0 {
		return nil
	}
	return fmt.Errorf("team runtime drop observation %s (0x%08x): %w", name, uint32(status), syscall.Errno(uint32(status)))
}

// Create the enum handle AFTER the probe: Enum2 only sees the log snapshot at
// handle creation. Call promptly; the OS log is circular. No polling, retries of
// the probe, SetOption, audit policy changes, or unrelated event logging occur.
// The caller must additionally match each returned tuple to its owned endpoint;
// merely finding one event does not prove both protocols or every filter fired.
func teamRuntimeObservedDrops(t *testing.T, since, until time.Time, sid *windows.SID, filterIDs [4]uint64) (drops []teamRuntimeObservedDrop, err error) {
	if sid == nil || !sid.IsValid() {
		return nil, errors.New("team runtime drop observation requires a valid package SID")
	}
	return teamRuntimeReadObservedDrops(t, since, until, filterIDs, func(event *teamRuntimeDropEvent2, ids map[uint64]bool) (teamRuntimeObservedDrop, bool, error) {
		return teamRuntimeSelectObservedDrop(event, since, until, sid, ids)
	})
}

// v2 uses ALE_APP_ID instead of a package SID. Do not manufacture a package
// identity or reuse a lowbox selector for the ordinary-token trusted broker.
func teamRuntimeObservedImageDrops(t *testing.T, since, until time.Time, app []byte, filterIDs [4]uint64) ([]teamRuntimeObservedDrop, error) {
	if len(app) == 0 || len(app) > 65536 {
		return nil, errors.New("exact image AppID required")
	}
	identity := append([]byte(nil), app...)
	return teamRuntimeReadObservedDrops(t, since, until, filterIDs, func(event *teamRuntimeDropEvent2, ids map[uint64]bool) (teamRuntimeObservedDrop, bool, error) {
		return teamRuntimeSelectImageDrop(event, since, until, identity, ids)
	})
}

func teamRuntimeReadObservedDrops(t *testing.T, since, until time.Time, filterIDs [4]uint64, selectEvent func(*teamRuntimeDropEvent2, map[uint64]bool) (teamRuntimeObservedDrop, bool, error)) (drops []teamRuntimeObservedDrop, err error) {
	t.Helper()
	if err = teamRuntimeDropABI(); err != nil {
		return nil, err
	}
	now := time.Now()
	if since.IsZero() || until.Before(since) || until.Sub(since) > 2*time.Minute || now.Sub(since) > 5*time.Minute || until.After(now) {
		return nil, errors.New("team runtime drop observation requires a completed recent window of at most two minutes")
	}
	ids := make(map[uint64]bool, 4)
	for _, id := range filterIDs {
		if id == 0 || ids[id] {
			return nil, errors.New("team runtime drop observation requires four distinct nonzero filter IDs")
		}
		ids[id] = true
	}
	dll := windows.NewLazySystemDLL("fwpuclnt.dll")
	open := dll.NewProc("FwpmEngineOpen0")
	closeEngine := dll.NewProc("FwpmEngineClose0")
	getOption := dll.NewProc("FwpmEngineGetOption0")
	create := dll.NewProc("FwpmNetEventCreateEnumHandle0")
	enumerate := dll.NewProc("FwpmNetEventEnum2")
	destroy := dll.NewProc("FwpmNetEventDestroyEnumHandle0")
	free := dll.NewProc("FwpmFreeMemory0")
	for _, proc := range []*windows.LazyProc{open, closeEngine, getOption, create, enumerate, destroy, free} {
		if findErr := proc.Find(); findErr != nil {
			return nil, fmt.Errorf("team runtime drop observation unavailable (%s): %w", proc.Name, findErr)
		}
	}
	var engine, enum windows.Handle
	status, _, _ := open.Call(0, 10, 0, 0, uintptr(unsafe.Pointer(&engine)))
	if err = teamRuntimeDropStatus(open.Name, status); err != nil {
		return nil, err
	}
	if engine == 0 {
		return nil, errors.New("team runtime drop observation returned a zero engine handle")
	}
	cleanup := func() error {
		var cleanupErr error
		if enum != 0 {
			status, _, _ := destroy.Call(uintptr(engine), uintptr(enum))
			cleanupErr = teamRuntimeDropStatus(destroy.Name, status)
			if cleanupErr == nil {
				enum = 0
			}
		}
		if engine != 0 {
			status, _, _ := closeEngine.Call(uintptr(engine))
			closeErr := teamRuntimeDropStatus(closeEngine.Name, status)
			cleanupErr = errors.Join(cleanupErr, closeErr)
			if closeErr == nil {
				engine, enum = 0, 0
			}
		}
		return cleanupErr
	}
	// Preserve the handles for a final test-cleanup attempt if native close fails.
	t.Cleanup(func() {
		if cleanupErr := cleanup(); cleanupErr != nil {
			t.Errorf("drop observation handle cleanup: %v", cleanupErr)
		}
	})
	defer func() { err = errors.Join(err, cleanup()) }()
	var option *teamRuntimeDropValue
	status, _, _ = getOption.Call(uintptr(engine), 0, uintptr(unsafe.Pointer(&option)))
	if err = teamRuntimeDropStatus(getOption.Name, status); err != nil {
		return nil, err
	}
	if option == nil {
		return nil, errors.New("team runtime drop observation returned no collection option")
	}
	enabled := option.Type == teamRuntimeDropUint32 && uint32(option.Data) == 1
	free.Call(uintptr(unsafe.Pointer(&option)))
	if !enabled {
		return nil, errors.New("team runtime drop event collection is unavailable; global options were not changed")
	}
	condition := teamRuntimeDropCondition{
		Field: windows.GUID{Data1: 0x206e9996, Data2: 0x490e, Data3: 0x40cf, Data4: [8]byte{0xb8, 0x31, 0xb3, 0x86, 0x41, 0xeb, 0x6f, 0xcb}},
		Value: teamRuntimeDropValue{Type: teamRuntimeDropUint32, Data: teamRuntimeDropClassify},
	}
	template := teamRuntimeDropTemplate{Since: windows.NsecToFiletime(since.UnixNano()), Until: windows.NsecToFiletime(until.UnixNano()), Count: 1, Conditions: &condition}
	status, _, _ = create.Call(uintptr(engine), uintptr(unsafe.Pointer(&template)), uintptr(unsafe.Pointer(&enum)))
	runtime.KeepAlive(template)
	if err = teamRuntimeDropStatus(create.Name, status); err != nil {
		return nil, err
	}
	if enum == 0 {
		return nil, errors.New("team runtime drop observation returned a zero enum handle")
	}
	const pageSize, maxPages = 64, 16
	for page := 0; page < maxPages; page++ {
		var entries **teamRuntimeDropEvent2
		var count uint32
		status, _, _ = enumerate.Call(uintptr(engine), uintptr(enum), pageSize, uintptr(unsafe.Pointer(&entries)), uintptr(unsafe.Pointer(&count)))
		err = teamRuntimeDropStatus(enumerate.Name, status)
		if err == nil && (count > pageSize || (count != 0 && entries == nil)) {
			err = errors.New("team runtime drop observation returned an invalid page")
		}
		if err == nil && count != 0 {
			for _, event := range unsafe.Slice(entries, int(count)) {
				var observed teamRuntimeObservedDrop
				var matched bool
				observed, matched, err = selectEvent(event, ids)
				if err != nil {
					break
				}
				if matched {
					drops = append(drops, observed)
				}
			}
		}
		if entries != nil {
			// Free the returned allocation once, not individual event pointers.
			free.Call(uintptr(unsafe.Pointer(&entries)))
		}
		if err != nil {
			return nil, err
		}
		if count < pageSize {
			if len(drops) == 0 {
				return nil, errors.New("team runtime drop evidence incomplete: no recorded CLASSIFY_DROP matched the exact owner identity and filter IDs")
			}
			return drops, nil
		}
	}
	return nil, errors.New("team runtime drop observation exceeded the bounded event page budget")
}

func teamRuntimeSelectObservedDrop(event *teamRuntimeDropEvent2, since, until time.Time, sid *windows.SID, ids map[uint64]bool) (teamRuntimeObservedDrop, bool, error) {
	var result teamRuntimeObservedDrop
	if event == nil || event.Type != teamRuntimeDropClassify || event.Drop == nil || !ids[event.Drop.FilterID] {
		return result, false, nil
	}
	h := &event.Header
	if h.Flags&0x400 == 0 || h.PackageSID == nil || !h.PackageSID.IsValid() || !h.PackageSID.Equals(sid) {
		return result, false, nil
	}
	return teamRuntimeSelectDropFields(event, since, until, teamRuntimeDropRequiredFlags, sid.String(), "")
}

func teamRuntimeSelectImageDrop(event *teamRuntimeDropEvent2, since, until time.Time, app []byte, ids map[uint64]bool) (teamRuntimeObservedDrop, bool, error) {
	var result teamRuntimeObservedDrop
	if event == nil || event.Type != teamRuntimeDropClassify || event.Drop == nil || !ids[event.Drop.FilterID] || len(app) == 0 || len(app) > 65536 {
		return result, false, nil
	}
	h := &event.Header
	// FWPM_NET_EVENT_FLAG_APP_ID_SET = 0x20, WinSDK fwpmtypes.h.
	if h.Flags&0x20 == 0 || h.AppID.Data == nil || h.AppID.Size != uint32(len(app)) || !bytes.Equal(unsafe.Slice(h.AppID.Data, h.AppID.Size), app) {
		return result, false, nil
	}
	digest := sha256.Sum256(app)
	return teamRuntimeSelectDropFields(event, since, until, 0x13f, "", hex.EncodeToString(digest[:]))
}

func teamRuntimeSelectDropFields(event *teamRuntimeDropEvent2, since, until time.Time, requiredFlags uint32, packageSID, appSHA string) (teamRuntimeObservedDrop, bool, error) {
	var result teamRuntimeObservedDrop
	h := &event.Header
	stamp := time.Unix(0, h.Timestamp.Nanoseconds()).UTC()
	if stamp.Before(since) || stamp.After(until) {
		return result, false, nil
	}
	if h.Flags&requiredFlags != requiredFlags || h.IPVersion > 1 {
		return result, false, errors.New("matched team runtime drop lacks a complete IP endpoint")
	}
	direction := ""
	switch event.Drop.Direction {
	case 0x3900:
		direction = "inbound"
	case 0x3901:
		direction = "outbound"
	case 0x3902:
		direction = "forward"
	default:
		return result, false, errors.New("matched team runtime drop has an unknown native direction")
	}
	address := func(raw [4]uint32) string {
		if h.IPVersion == 0 {
			v := raw[0] // WFP IPv4 UINT32 is in host byte order.
			return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}).String()
		}
		var bytes [16]byte
		for i, v := range raw {
			binary.LittleEndian.PutUint32(bytes[i*4:], v)
		}
		return netip.AddrFrom16(bytes).String()
	}
	version := uint32(4)
	if h.IPVersion == 1 {
		version = 6
	}
	result = teamRuntimeObservedDrop{Timestamp: stamp, FilterID: event.Drop.FilterID, LayerID: event.Drop.LayerID,
		PackageSID: packageSID, AppIDSHA256: appSHA, HeaderFlags: h.Flags, IPVersion: version, Protocol: h.Protocol,
		Direction: direction, MSFwpDirection: event.Drop.Direction, Loopback: event.Drop.IsLoopback != 0,
		LocalAddress: address(h.Local), RemoteAddress: address(h.Remote), LocalPort: h.LocalPort, RemotePort: h.RemotePort, ScopeID: h.ScopeID}
	return result, true, nil
}

func TestTeamRuntimeNetworkEventABI(t *testing.T) {
	if err := teamRuntimeDropABI(); err != nil {
		t.Fatal(err)
	}
}

func TestTeamRuntimeImageEventSelection(t *testing.T) {
	app := []byte{0x61, 0, 0x62, 0, 0, 0}
	other := []byte{0x61, 0, 0x63, 0, 0, 0}
	stamp := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		name               string
		change             func(*teamRuntimeDropEvent2)
		matched, wantError bool
	}{
		{"exact_image_without_package_sid", func(*teamRuntimeDropEvent2) {}, true, false},
		{"different_image", func(e *teamRuntimeDropEvent2) { e.Header.AppID.Data = &other[0] }, false, false},
		{"missing_image_flag", func(e *teamRuntimeDropEvent2) { e.Header.Flags &^= 0x20 }, false, false},
		{"bad_image_length", func(e *teamRuntimeDropEvent2) { e.Header.AppID.Size++ }, false, false},
		{"nil_image", func(e *teamRuntimeDropEvent2) { e.Header.AppID.Data = nil }, false, false},
		{"different_filter", func(e *teamRuntimeDropEvent2) { e.Drop.FilterID = 9 }, false, false},
		{"wrong_event", func(e *teamRuntimeDropEvent2) { e.Type = 6 }, false, false},
		{"old_event", func(e *teamRuntimeDropEvent2) {
			e.Header.Timestamp = windows.NsecToFiletime(stamp.Add(-time.Hour).UnixNano())
		}, false, false},
		{"missing_endpoint", func(e *teamRuntimeDropEvent2) { e.Header.Flags &^= 0x10 }, false, true},
		{"invalid_direction", func(e *teamRuntimeDropEvent2) { e.Drop.Direction = 0 }, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := teamRuntimeDropEvent2{Type: teamRuntimeDropClassify, Header: teamRuntimeDropHeader2{
				Timestamp: windows.NsecToFiletime(stamp.UnixNano()), Flags: 0x13f, Protocol: 17,
				AppID: teamRuntimeDropBlob{Size: uint32(len(app)), Data: &app[0]}, Local: [4]uint32{0x7f000001}, Remote: [4]uint32{0x7f000001}, LocalPort: 1234, RemotePort: 5678},
				Drop: &teamRuntimeDropClassify2{FilterID: 1, LayerID: 48, Direction: 0x3901, IsLoopback: 1}}
			tc.change(&event)
			result, matched, err := teamRuntimeSelectImageDrop(&event, stamp.Add(-time.Second), stamp.Add(time.Second), app, map[uint64]bool{1: true})
			if matched != tc.matched || (err != nil) != tc.wantError {
				t.Fatalf("matched=%t err=%v", matched, err)
			}
			if matched && (result.PackageSID != "" || len(result.AppIDSHA256) != 64 || result.RemotePort != 5678 || result.Direction != "outbound") {
				t.Fatalf("wrong image identity/endpoint: %+v", result)
			}
		})
	}
}

func TestTeamRuntimeNetworkEventSelection(t *testing.T) {
	sid, err := windows.StringToSid("S-1-15-2-1-2-3-4-5-6-7")
	if err != nil {
		t.Fatal(err)
	}
	otherSID, err := windows.StringToSid("S-1-15-2-8-2-3-4-5-6-7")
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		name               string
		change             func(*teamRuntimeDropEvent2)
		matched, wantError bool
	}{
		{"exact", func(*teamRuntimeDropEvent2) {}, true, false},
		{"other_filter", func(e *teamRuntimeDropEvent2) { e.Drop.FilterID = 9 }, false, false},
		{"other_sid", func(e *teamRuntimeDropEvent2) { e.Header.PackageSID = otherSID }, false, false},
		{"missing_sid_flag", func(e *teamRuntimeDropEvent2) { e.Header.Flags &^= 0x400 }, false, false},
		{"wrong_event", func(e *teamRuntimeDropEvent2) { e.Type = 6 }, false, false},
		{"old_event", func(e *teamRuntimeDropEvent2) {
			e.Header.Timestamp = windows.NsecToFiletime(stamp.Add(-time.Hour).UnixNano())
		}, false, false},
		{"missing_endpoint", func(e *teamRuntimeDropEvent2) { e.Header.Flags &^= 0x10 }, false, true},
		{"wrong_direction_enum", func(e *teamRuntimeDropEvent2) { e.Drop.Direction = 0 }, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := teamRuntimeDropEvent2{Type: teamRuntimeDropClassify,
				Header: teamRuntimeDropHeader2{Timestamp: windows.NsecToFiletime(stamp.UnixNano()), Flags: teamRuntimeDropRequiredFlags,
					PackageSID: sid, Protocol: 17, Local: [4]uint32{0x7f000001}, Remote: [4]uint32{0x7f000001}, LocalPort: 1234, RemotePort: 5678},
				Drop: &teamRuntimeDropClassify2{FilterID: 1, LayerID: 48, Direction: 0x3901, IsLoopback: 1}}
			tc.change(&event)
			result, matched, err := teamRuntimeSelectObservedDrop(&event, stamp.Add(-time.Second), stamp.Add(time.Second), sid, map[uint64]bool{1: true})
			if matched != tc.matched || (err != nil) != tc.wantError {
				t.Fatalf("matched=%t err=%v", matched, err)
			}
			if matched && (result.LocalAddress != "127.0.0.1" || result.RemoteAddress != "127.0.0.1" || result.RemotePort != 5678 || result.Direction != "outbound") {
				t.Fatalf("endpoint decoding: %+v", result)
			}
		})
	}
}
