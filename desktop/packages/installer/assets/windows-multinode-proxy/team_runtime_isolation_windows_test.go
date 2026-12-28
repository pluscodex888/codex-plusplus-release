//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

type teamRuntimeIsolationObservation struct {
	TokenVerified bool   `json:"token_verified"`
	ReadAllowed   bool   `json:"read_allowed"`
	WriteAllowed  bool   `json:"write_allowed"`
	ReadDenied    bool   `json:"read_denied"`
	WriteDenied   bool   `json:"write_denied"`
	TCPDenied     bool   `json:"tcp_denied"`
	UDPDenied     bool   `json:"udp_denied"`
	ReadError     string `json:"read_error"`
	WriteError    string `json:"write_error"`
	TCPError      string `json:"tcp_error"`
	UDPError      string `json:"udp_error"`
}

func TestTeamRuntimeIsolationChild(t *testing.T) {
	var args []string
	for i, arg := range os.Args {
		if arg == "--team-runtime-isolation-test" {
			args = os.Args[i+1:]
			break
		}
	}
	if args == nil {
		return
	}
	if len(args) != 8 {
		os.Exit(40)
	}
	read, readErr := strconv.ParseUint(args[0], 10, 32)
	write, writeErr := strconv.ParseUint(args[1], 10, 32)
	sid, sidErr := windows.StringToSid(args[2])
	if readErr != nil || writeErr != nil || sidErr != nil {
		os.Exit(41)
	}
	codec, err := newTeamRuntimePipeCodec(os.NewFile(uintptr(read), "isolated-read"), os.NewFile(uintptr(write), "isolated-write"), teamRuntimeTestLimits(), func() {})
	if err != nil {
		os.Exit(42)
	}
	if codec.WriteMessage([]byte(`{"ready":true}`)) != nil {
		os.Exit(44)
	}
	run, err := codec.ReadMessage()
	if err != nil || string(run) != `{"run":true}` {
		os.Exit(45)
	}
	observed := teamRuntimeIsolationObservation{TokenVerified: (&teamRuntimeAppContainer{sid: sid}).verifyToken(windows.GetCurrentProcessToken()) == nil}
	data, err := os.ReadFile(args[3])
	observed.ReadAllowed = err == nil && string(data) == "permitted fixture"
	err = os.WriteFile(filepath.Join(args[4], "created.txt"), []byte("private scratch"), 0600)
	observed.WriteAllowed = err == nil
	_, err = os.ReadFile(args[5])
	observed.ReadDenied = errors.Is(err, windows.ERROR_ACCESS_DENIED)
	if err != nil {
		observed.ReadError = err.Error()
	}
	err = os.WriteFile(args[3], []byte("must not overwrite"), 0600)
	observed.WriteDenied = errors.Is(err, windows.ERROR_ACCESS_DENIED)
	if err != nil {
		observed.WriteError = err.Error()
	}
	for i, address := range args[6:] {
		network := "tcp4"
		if i == 1 {
			network = "udp4"
		}
		if strings.HasPrefix(address, "[") {
			network = strings.TrimSuffix(network, "4") + "6"
		}
		conn, dialErr := net.DialTimeout(network, address, time.Second)
		if dialErr == nil {
			conn.SetWriteDeadline(time.Now().Add(time.Second))
			_, dialErr = conn.Write([]byte("denial-probe"))
			conn.Close()
		}
		denied := errors.Is(dialErr, syscall.Errno(10013)) // WSAEACCES, not timeout/refusal.
		text := ""
		if dialErr != nil {
			text = dialErr.Error()
		}
		if i == 0 {
			observed.TCPDenied, observed.TCPError = denied, text
		} else {
			observed.UDPDenied, observed.UDPError = denied, text
		}
	}
	raw, _ := json.Marshal(observed)
	if codec.WriteMessage(raw) != nil {
		os.Exit(43)
	}
	os.Exit(0)
}

// Only newly created t.TempDir descendants receive these ACLs. Neither the
// checkout, browser installation, user profile nor installer policy is changed.
func teamRuntimeIsolationTestACL(t *testing.T, path string, a *teamRuntimeAppContainer, writable bool) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	rights := "0x1200a9" // FILE_GENERIC_READ | FILE_GENERIC_EXECUTE.
	if writable {
		rights = "FA"
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;" + rights + ";;;" + a.sid.String() + ")S:(ML;OICI;NW;;;LW)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	sacl, _, err := sd.SACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION|windows.LABEL_SECURITY_INFORMATION, nil, nil, dacl, sacl); err != nil {
		t.Fatal(err)
	}
}

func TestTeamRuntimeIsolationGuards(t *testing.T) {
	a, err := newTeamRuntimeAppContainer()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newTeamRuntimeAppContainer()
	if err != nil || a.sid.Equals(b.sid) {
		t.Fatal("operation identities must be independent", err)
	}
	if err = a.verifyToken(windows.GetCurrentProcessToken()); err == nil {
		t.Fatal("ambient host token accepted as isolated")
	}
	spec, ctx, _ := teamRuntimeTestLaunch(t, "echo", 0)
	spec.Isolation = &teamRuntimeAppContainer{}
	if p, err := startTeamRuntimePipeProcess(ctx, spec); err == nil {
		p.Close()
		t.Fatal("empty isolation identity accepted")
	}
}

func TestTeamRuntimeIsolationActualProcess(t *testing.T) {
	for _, family := range []string{"ipv4", "ipv6"} {
		t.Run(family, func(t *testing.T) { teamRuntimeIsolationActualProcess(t, family == "ipv6", false) })
	}
}

func TestTeamRuntimeIsolationCancelRemovesNetworkPolicy(t *testing.T) {
	teamRuntimeIsolationActualProcess(t, false, true)
}

func teamRuntimeIsolationActualProcess(t *testing.T, ipv6, cancelOnly bool) {
	a, err := newTeamRuntimeAppContainer()
	if err != nil {
		t.Fatal(err)
	}
	owned := t.TempDir()
	readOnly := filepath.Join(owned, "readonly")
	scratch := filepath.Join(owned, "scratch")
	for _, dir := range []string{readOnly, scratch} {
		if err = os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	teamRuntimeIsolationTestACL(t, readOnly, a, false)
	teamRuntimeIsolationTestACL(t, scratch, a, true)
	allowed := filepath.Join(readOnly, "fixture.txt")
	forbidden := filepath.Join(owned, "ungranted.txt")
	for path, value := range map[string]string{allowed: "permitted fixture", forbidden: "outside boundary"} {
		if err = os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(current)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	executable := filepath.Join(readOnly, "isolation-helper.exe")
	destination, err := os.OpenFile(executable, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(destination, source)
	closeErr := destination.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	tcp, udp, address := "tcp4", "udp4", "127.0.0.1:0"
	if ipv6 {
		tcp, udp, address = "tcp6", "udp6", "[::1]:0"
	}
	listener, err := net.Listen(tcp, address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	packet, err := net.ListenPacket(udp, address)
	if err != nil {
		t.Fatal(err)
	}
	defer packet.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	probeStarted := time.Now()
	p, err := startTeamRuntimePipeProcess(ctx, teamRuntimePipeLaunch{Executable: executable, Directory: scratch, Isolation: a,
		Environment: []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + scratch, "TMP=" + scratch}, Limits: teamRuntimeTestLimits(),
		Arguments: func(read, write uint32) ([]string, error) {
			return []string{"-test.run=^TestTeamRuntimeIsolationChild$", "--", "--team-runtime-isolation-test", strconv.FormatUint(uint64(read), 10), strconv.FormatUint(uint64(write), 10), a.sid.String(), allowed, scratch, forbidden, listener.Addr().String(), packet.LocalAddr().String()}, nil
		}})
	if err != nil {
		t.Fatal("actual AppContainer launch:", err)
	}
	defer p.Close()
	teamRuntimeReadReady(t, p)
	if p.networkFence == nil {
		t.Fatal("isolated launch has no owned network policy")
	}
	if err = p.networkFence.verifyActive(); err != nil {
		t.Fatal("actual network policy differs:", err)
	}
	if cancelOnly {
		cancel()
		exit, exitErr := p.Wait()
		if exitErr != nil || !exit.Terminated || exit.ExitCode != 125 || exit.ActiveProcesses != 0 {
			t.Fatalf("cancel did not reclaim owned process: %+v %v", exit, exitErr)
		}
		if err = p.networkFence.verifyRemoved(); err != nil {
			t.Fatal("cancel left owned network rules:", err)
		}
		t.Logf("cancel reclaimed isolated PID=%d exit=%d and filters=%v", exit.PID, exit.ExitCode, p.networkFence.FilterIDs())
		return
	}
	// While the isolated child and its WFP rules are alive, prove that the
	// same endpoints work for the parent. No global firewall profile change.
	positive, err := net.DialTimeout(tcp, listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal("ambient TCP control:", err)
	}
	listener.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second))
	accepted, acceptErr := listener.Accept()
	positive.Close()
	if acceptErr != nil {
		t.Fatal("ambient TCP accept:", acceptErr)
	}
	accepted.Close()
	positive, err = net.DialTimeout(udp, packet.LocalAddr().String(), time.Second)
	if err != nil {
		t.Fatal("ambient UDP control:", err)
	}
	_, sendErr := positive.Write([]byte("ambient-control"))
	positive.Close()
	packet.SetReadDeadline(time.Now().Add(time.Second))
	control := make([]byte, 128)
	nControl, _, receiveErr := packet.ReadFrom(control)
	if sendErr != nil || receiveErr != nil || string(control[:nControl]) != "ambient-control" {
		t.Fatal("ambient UDP delivery:", sendErr, receiveErr)
	}
	if err = p.WriteMessage([]byte(`{"run":true}`)); err != nil {
		t.Fatal(err)
	}
	raw, readErr := p.ReadMessage()
	exit, exitErr := p.Wait()
	t.Logf("actual child PID=%d exit=%d active=%d observation=%s read_error=%v exit_error=%v", exit.PID, exit.ExitCode, exit.ActiveProcesses, raw, readErr, exitErr)
	if readErr != nil || exitErr != nil || exit.ExitCode != 0 || exit.ActiveProcesses != 0 || exit.Terminated {
		t.Fatal("isolated helper did not complete normally")
	}
	if err = p.networkFence.verifyRemoved(); err != nil {
		t.Fatal("normal exit left owned network rules:", err)
	}
	var observed teamRuntimeIsolationObservation
	if err = json.Unmarshal(raw, &observed); err != nil {
		t.Fatal(err)
	}
	// A successful UDP Write does not prove delivery (WSASend contract). Socket
	// status and receiver silence are observations, not the denial oracle.
	packet.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	packetBytes := make([]byte, 128)
	n, remote, packetErr := packet.ReadFrom(packetBytes)
	listener.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	connection, acceptErr := listener.Accept()
	if connection != nil {
		connection.Close()
	}
	t.Logf("owned endpoints: udp_bytes=%d remote=%v receive_error=%v tcp_accepted=%t accept_error=%v", n, remote, packetErr, connection != nil, acceptErr)
	if n != 0 || remote != nil || connection != nil {
		t.Fatal("isolated packet escaped to owned receiver")
	}
	if !observed.TokenVerified || !observed.ReadAllowed || !observed.WriteAllowed || !observed.ReadDenied || !observed.WriteDenied {
		t.Fatalf("actual OS denial missing: %+v", observed)
	}
	// Require actual kernel drops for our exact package, filters and endpoint.
	// Never promote a timeout, installed rule or simulated event to this proof.
	drops, err := teamRuntimeObservedDrops(t, probeStarted, time.Now(), a.sid, p.networkFence.FilterIDs())
	if err != nil {
		t.Fatal("kernel drop evidence unavailable:", err)
	}
	tcpAddress := listener.Addr().(*net.TCPAddr)
	udpAddress := packet.LocalAddr().(*net.UDPAddr)
	tcpDropped, udpDropped := false, false
	version, filter := uint32(4), p.networkFence.FilterIDs()[0]
	if ipv6 {
		version, filter = 6, p.networkFence.FilterIDs()[1]
	}
	for _, drop := range drops {
		if drop.IPVersion != version || drop.FilterID != filter || drop.Direction != "outbound" || !drop.Loopback {
			continue
		}
		if drop.Protocol == 6 && drop.RemotePort == uint16(tcpAddress.Port) && drop.RemoteAddress == tcpAddress.IP.String() {
			tcpDropped = true
		}
		if drop.Protocol == 17 && drop.RemotePort == uint16(udpAddress.Port) && drop.RemoteAddress == udpAddress.IP.String() {
			udpDropped = true
		}
	}
	if !tcpDropped || !udpDropped {
		t.Fatalf("expected exact endpoint drops missing: tcp=%t udp=%t observed=%+v", tcpDropped, udpDropped, drops)
	}
	rawDrops, _ := json.Marshal(drops)
	t.Logf("actual kernel drops=%s", rawDrops)
	unchanged, err := os.ReadFile(allowed)
	created, createdErr := os.ReadFile(filepath.Join(scratch, "created.txt"))
	if err != nil || string(unchanged) != "permitted fixture" || createdErr != nil || string(created) != "private scratch" {
		t.Fatal("parent readback differs")
	}
	if !strings.HasPrefix(owned, os.TempDir()) {
		t.Fatal("test directory escaped configured temp root")
	}
}
