//go:build windows

package main

// Fixed native capture owner only; AppID WFP is image-path scoped, not a
// general process-tree sandbox. Registration remains unavailable until the
// dedicated host, actual descendant images and page boundaries are proven.
import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var teamRuntimeImageAppID = windows.GUID{Data1: 0xd78e1e87, Data2: 0x8644, Data3: 0x4ea5, Data4: [8]byte{0x94, 0x37, 0xd8, 0x09, 0xec, 0xef, 0xc9, 0x71}}

type teamRuntimeImageFence struct {
	native *teamRuntimeNetworkNative
	engine windows.Handle
	sub    windows.GUID
	keys   [4]windows.GUID
	ids    [4]uint64
	app    []byte
}

func newTeamRuntimeImageFence(exe string) (owned *teamRuntimeImageFence, err error) {
	if !teamDirectoryAbsolute(exe) {
		return nil, errors.New("canonical private exe required")
	}
	n, err := newTeamRuntimeNetworkNative()
	if err != nil {
		return nil, err
	}
	getID := windows.NewLazySystemDLL("fwpuclnt.dll").NewProc("FwpmGetAppIdFromFileName0")
	name, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return nil, err
	}
	var allocated *teamRuntimeWFPBlob
	if err = teamRuntimeWFPCall(getID, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&allocated))); err != nil {
		return nil, err
	}
	defer n.free.Call(uintptr(unsafe.Pointer(&allocated)))
	runtime.KeepAlive(name)
	if allocated == nil || allocated.Data == nil || allocated.Size == 0 || allocated.Size > 65536 {
		return nil, errors.New("WFP image identity invalid")
	}
	f := &teamRuntimeImageFence{native: n, app: append([]byte(nil), unsafe.Slice(allocated.Data, allocated.Size)...)}
	if f.engine, err = n.open(teamRuntimeNetworkSession()); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			if closeErr := f.Close(); closeErr != nil {
				owned = f
				err = errors.Join(err, closeErr)
			}
		}
	}()
	if f.sub, err = windows.GenerateGUID(); err != nil {
		return nil, err
	}
	if err = n.begin(f.engine); err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			err = errors.Join(err, n.abort(f.engine))
		}
	}()
	label, _ := windows.UTF16PtrFromString("Team fixed capture executable deny")
	sub := teamRuntimeWFPSubLayer{Key: f.sub, Display: teamRuntimeWFPDisplay{Name: label}, Weight: 0xffff}
	if err = n.addSubLayer(f.engine, &sub); err != nil {
		return nil, err
	}
	blob := teamRuntimeWFPBlob{Size: uint32(len(f.app)), Data: &f.app[0]}
	condition := teamRuntimeWFPCondition{Field: teamRuntimeImageAppID, Value: teamRuntimeWFPValue{Type: 12, Data: unsafe.Pointer(&blob)}}
	for i, layer := range teamRuntimeWFPLayers {
		if f.keys[i], err = windows.GenerateGUID(); err != nil {
			return nil, err
		}
		filter := teamRuntimeWFPFilter{Key: f.keys[i], Display: sub.Display, Layer: layer, SubLayer: f.sub, NumConditions: 1, Conditions: &condition, Action: teamRuntimeWFPAction{Type: teamRuntimeWFPBlock}}
		if f.ids[i], err = n.addFilter(f.engine, &filter); err != nil {
			return nil, err
		}
	}
	if err = n.commit(f.engine); err != nil {
		return nil, err
	}
	committed = true
	runtime.KeepAlive(blob)
	if err = f.verifyActive(); err != nil {
		return nil, err
	}
	return f, nil
}
func (f *teamRuntimeImageFence) FilterIDs() [4]uint64 { return f.ids }
func (f *teamRuntimeImageFence) Close() error {
	if f == nil || f.engine == 0 {
		return nil
	}
	err := f.native.close(f.engine)
	if err == nil {
		f.engine = 0
	}
	return err
}
func (f *teamRuntimeImageFence) verifyActive() error {
	if f == nil || f.engine == 0 {
		return errors.New("capture image fence not active")
	}
	for i, id := range f.ids {
		var p *teamRuntimeWFPFilter
		if err := teamRuntimeWFPCall(f.native.filterGet, uintptr(f.engine), uintptr(id), uintptr(unsafe.Pointer(&p))); err != nil {
			return err
		}
		if p == nil {
			return errors.New("nil readback")
		}
		valid := p.ID == id && id != 0 && p.Key == f.keys[i] && p.Layer == teamRuntimeWFPLayers[i] && p.SubLayer == f.sub && (p.Flags == 0 || p.Flags == teamRuntimeWFPIndexed) && p.Action.Type == teamRuntimeWFPBlock && p.NumConditions == 1 && p.Conditions != nil
		if valid {
			c := p.Conditions
			valid = c.Field == teamRuntimeImageAppID && c.Match == 0 && c.Value.Type == 12 && c.Value.Data != nil
			if valid {
				b := (*teamRuntimeWFPBlob)(c.Value.Data)
				valid = b.Data != nil && b.Size == uint32(len(f.app)) && bytes.Equal(unsafe.Slice(b.Data, b.Size), f.app)
			}
		}
		f.native.free.Call(uintptr(unsafe.Pointer(&p)))
		if !valid {
			return errors.New("actual image fence readback mismatch")
		}
	}
	return nil
}
func (f *teamRuntimeImageFence) verifyRemoved() (err error) {
	if f.engine != 0 {
		return errors.New("fence still held")
	}
	q, e := f.native.open(teamRuntimeNetworkSession())
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.native.close(q)) }()
	for _, id := range f.ids {
		_, e = f.native.rule(q, id)
		if !errors.Is(e, syscall.Errno(windows.FWP_E_FILTER_NOT_FOUND)) {
			return fmt.Errorf("filter not removed: %d %v", id, e)
		}
	}
	return nil
}
