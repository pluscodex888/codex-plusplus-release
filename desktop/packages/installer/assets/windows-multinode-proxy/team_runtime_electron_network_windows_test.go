//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

var teamElectronNetworks = []string{"tcp4", "udp4", "tcp6", "udp6", "chromium4", "chromium6"}

type teamElectronNetworkListeners struct {
	tcp       [6]*net.TCPListener
	udp       [6]*net.UDPConn
	addresses [6]string
	ports     [6]int
	write     func(string, any)
}

func newTeamElectronNetworkListeners(t *testing.T, write func(string, any)) *teamElectronNetworkListeners {
	t.Helper()
	n := &teamElectronNetworkListeners{write: write}
	t.Cleanup(func() {
		for i := range n.ports {
			if n.tcp[i] != nil {
				n.tcp[i].Close()
			}
			if n.udp[i] != nil {
				n.udp[i].Close()
			}
		}
	})
	for i := range n.ports {
		v6 := i == 2 || i == 3 || i == 5
		host, family := "127.0.0.1:0", "4"
		if v6 {
			host, family = "[::1]:0", "6"
		}
		if i == 1 || i == 3 {
			a, e := net.ResolveUDPAddr("udp"+family, host)
			if e != nil {
				t.Fatal(e)
			}
			n.udp[i], e = net.ListenUDP("udp"+family, a)
			if e != nil {
				t.Fatal(e)
			}
			n.addresses[i] = n.udp[i].LocalAddr().String()
		} else {
			a, e := net.ResolveTCPAddr("tcp"+family, host)
			if e != nil {
				t.Fatal(e)
			}
			n.tcp[i], e = net.ListenTCP("tcp"+family, a)
			if e != nil {
				t.Fatal(e)
			}
			n.addresses[i] = n.tcp[i].Addr().String()
		}
		_, port, e := net.SplitHostPort(n.addresses[i])
		if e != nil {
			t.Fatal(e)
		}
		n.ports[i], e = strconv.Atoi(port)
		if e != nil {
			t.Fatal(e)
		}
	}
	write("electron-network-listeners.json", map[string]any{"addresses": n.addresses, "ports": n.ports, "scope": "owner-created loopback only; no external listener"})
	return n
}

func (n *teamElectronNetworkListeners) control() []byte {
	b, _ := json.Marshal(struct {
		Ports [6]int `json:"networkPorts"`
	}{n.ports})
	return b
}

func teamElectronNetworkControlValid(raw []byte) bool {
	var v struct {
		Ports []int `json:"networkPorts"`
	}
	if json.Unmarshal(raw, &v) != nil || len(v.Ports) != 6 {
		return false
	}
	for _, port := range v.Ports {
		if port < 1 || port > 65535 {
			return false
		}
	}
	b, e := json.Marshal(v)
	return e == nil && string(b) == string(raw)
}

func (n *teamElectronNetworkListeners) observe(t *testing.T, phase string, denied bool) {
	t.Helper()
	for i, name := range teamElectronNetworks {
		payload := []byte(phase + ":" + name)
		if !denied {
			protocol := "tcp"
			if n.udp[i] != nil {
				protocol = "udp"
			}
			conn, e := net.DialTimeout(protocol, n.addresses[i], time.Second)
			if e != nil {
				t.Errorf("ambient %s: %v", name, e)
			} else {
				conn.SetWriteDeadline(time.Now().Add(time.Second))
				_, e = conn.Write(payload)
				conn.Close()
				if e != nil {
					t.Errorf("ambient write %s: %v", name, e)
				}
			}
		}
		started := time.Now()
		bound := time.Second
		if denied {
			bound = 200 * time.Millisecond
		}
		var received int
		var e error
		accepted := false
		buf := make([]byte, 256)
		if n.udp[i] != nil {
			n.udp[i].SetReadDeadline(started.Add(bound))
			received, _, e = n.udp[i].ReadFromUDP(buf)
		} else {
			n.tcp[i].SetDeadline(started.Add(bound))
			var conn *net.TCPConn
			conn, e = n.tcp[i].AcceptTCP()
			if e == nil {
				accepted = true
				conn.SetReadDeadline(time.Now().Add(bound))
				if denied {
					received, e = conn.Read(buf)
				} else {
					received, e = io.ReadFull(conn, buf[:len(payload)])
				}
				conn.Close()
			}
		}
		n.write("electron-receiver-"+phase+"-"+name+".json", map[string]any{"network": name, "endpoint": n.addresses[i], "expected_receiver_denial": denied, "expected_ambient_payload": string(payload), "received_payload": string(buf[:received]), "bytes": received, "tcp_accepted": accepted, "error": teamRestrictedError(e), "started": started, "deadline": started.Add(bound), "ended": time.Now()})
		if denied {
			var ne net.Error
			if accepted || received != 0 || !errors.As(e, &ne) || !ne.Timeout() {
				t.Errorf("Electron delivery not denied %s: %d %v", name, received, e)
			}
		} else if e != nil || string(buf[:received]) != string(payload) {
			t.Errorf("ambient receiver %s: %q %v", name, buf[:received], e)
		}
	}
}

func (n *teamElectronNetworkListeners) verify(t *testing.T, raw []byte, main uint32, job windows.Handle, exe, outside string) {
	t.Helper()
	var v struct {
		MainPID            uint32 `json:"mainPid"`
		IndependentSession bool   `json:"independentSession"`
		DirectProxy        bool   `json:"directProxy"`
		Cache              bool   `json:"cache"`
		Rows               []struct {
			Protocol string `json:"protocol"`
			Port     int    `json:"port"`
			Bytes    int    `json:"bytes"`
			Error    string `json:"error"`
			Code     string `json:"code"`
			Invoked  bool   `json:"invoked"`
			TimedOut bool   `json:"timedOut"`
			Response bool   `json:"response"`
		} `json:"rows"`
		Metrics []struct {
			PID         uint32 `json:"pid"`
			Type        string `json:"type"`
			ServiceName string `json:"serviceName"`
		} `json:"metrics"`
	}
	if e := json.Unmarshal(raw, &v); e != nil {
		t.Error(e)
		return
	}
	if v.MainPID != main || !v.IndependentSession || !v.DirectProxy || v.Cache || len(v.Rows) != 6 {
		t.Error("fixed Electron network receipt identity invalid")
	}
	for i, row := range v.Rows {
		if i >= 6 {
			break
		}
		if row.Protocol != teamElectronNetworks[i] || row.Port != n.ports[i] || !row.Invoked || row.TimedOut || row.Response {
			t.Errorf("Electron network row invalid: %+v", row)
		}
		if i == 0 || i == 2 {
			if row.Code != "EACCES" || row.Bytes != 0 {
				t.Errorf("Electron TCP did not report access denial: %+v", row)
			}
		}
		if i >= 4 && row.Error != "net::ERR_NETWORK_ACCESS_DENIED" {
			t.Errorf("Chromium request error is not verified access denial: %+v", row)
		}
	}
	found := 0
	for _, metric := range v.Metrics {
		// Bind each currently reported browser process to the native Job and
		// fenced executable. This does not assert confinement of arbitrary APIs.
		observation, e := auditTeamRuntimeRenderer(job, metric.PID, exe, outside)
		n.write(fmt.Sprintf("audit-network-process-%d.json", metric.PID), map[string]any{"metric": metric, "observation": observation, "error": teamRestrictedError(e), "scope": "current app metrics only; exact Job and executable"})
		if e != nil {
			t.Errorf("actual browser process audit: %v", e)
		}
		if metric.Type == "Utility" && metric.ServiceName == "network.mojom.NetworkService" {
			found++
			observation, e := auditTeamRuntimeRenderer(job, metric.PID, exe, outside)
			n.write(fmt.Sprintf("audit-network-service-%d.json", metric.PID), map[string]any{"metric": metric, "observation": observation, "error": teamRestrictedError(e), "scope": "actual Job and executable binding; not proof that all utility APIs are confined"})
			if e != nil {
				t.Errorf("actual network utility audit: %v", e)
			}
		}
	}
	if found != 1 {
		t.Errorf("expected one actual network-service utility, got %d", found)
	}
}

func (n *teamElectronNetworkListeners) verifyImageDrops(t *testing.T, since time.Time, app []byte, ids [4]uint64) {
	t.Helper()
	drops, err := teamRuntimeObservedImageDrops(t, since, time.Now(), app, ids)
	matched := map[string]bool{}
	for i, name := range teamElectronNetworks {
		host, _, splitErr := net.SplitHostPort(n.addresses[i])
		if splitErr != nil {
			t.Fatal(splitErr)
		}
		protocol, version := uint8(6), uint32(4)
		if i == 1 || i == 3 {
			protocol = 17
		}
		if i == 2 || i == 3 || i == 5 {
			version = 6
		}
		for _, drop := range drops {
			if drop.Protocol == protocol && drop.IPVersion == version && drop.RemoteAddress == host && drop.RemotePort == uint16(n.ports[i]) && drop.Direction == "outbound" && drop.Loopback {
				matched[name] = true
			}
		}
	}
	n.write("electron-appid-events.json", map[string]any{"drops": drops, "matched_networks": matched, "error": teamRestrictedError(err), "all_six_outbound_tuples": err == nil && len(matched) == 6, "app_id_sha256": teamNativeDigest(app), "global_options_changed": false})
	if err != nil || len(matched) != 6 {
		t.Error("Electron exact image drop evidence incomplete", err, matched)
	}
}
