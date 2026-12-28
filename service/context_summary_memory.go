package service

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const contextSummaryMemoryMaxAge = 3 * time.Second

var errContextSummaryMemoryUnknown = errors.New("context_summary_memory_unknown")

type contextSummaryMemorySample struct {
	available uint64
	known     bool
	at        time.Time
}

// ContextSummaryMemoryMonitor has one cancellable sampler and no request-side
// I/O. It supports only the verified standard Linux cgroup-v2 mount topology.
// Unknown mounts, unreadable counters and stale samples disable the cache.
type ContextSummaryMemoryMonitor struct {
	latest           atomic.Pointer[contextSummaryMemorySample]
	mu               sync.Mutex
	started, stopped bool
	cancel           context.CancelFunc
	done             chan struct{}
	goos             string
	now              func() time.Time
	read             func(string, int) ([]byte, error)
}

func NewContextSummaryMemoryMonitor() *ContextSummaryMemoryMonitor {
	return &ContextSummaryMemoryMonitor{goos: runtime.GOOS, now: time.Now, read: readContextSummaryMemoryFile, done: make(chan struct{})}
}

func (m *ContextSummaryMemoryMonitor) Start(ctx context.Context) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started || m.stopped {
		return
	}
	m.started = true
	if ctx == nil || m.goos != "linux" || ctx.Err() != nil {
		close(m.done)
		return
	}
	ctx, m.cancel = context.WithCancel(ctx)
	go func() {
		defer close(m.done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			if ctx.Err() != nil {
				m.latest.Store(nil)
				return
			}
			sample := m.collect()
			if ctx.Err() != nil {
				m.latest.Store(nil)
				return
			}
			m.latest.Store(&sample)
			select {
			case <-ctx.Done():
				m.latest.Store(nil)
				return
			case <-ticker.C:
			}
		}
	}()
}

func (m *ContextSummaryMemoryMonitor) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return
	}
	m.stopped = true
	if m.cancel != nil {
		m.cancel()
	}
	if !m.started {
		close(m.done)
	}
	m.latest.Store(nil)
}

// AvailableBytes returns the smaller of host MemAvailable and every visible
// finite cgroup max/high headroom. Swap and reclaim estimates are not added.
func (m *ContextSummaryMemoryMonitor) AvailableBytes() (uint64, bool) {
	if m == nil {
		return 0, false
	}
	sample := m.latest.Load()
	if sample == nil || !sample.known {
		return 0, false
	}
	age := m.now().Sub(sample.at)
	if age < 0 || age > contextSummaryMemoryMaxAge {
		return 0, false
	}
	return sample.available, true
}

func readContextSummaryMemoryFile(name string, limit int) ([]byte, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, errContextSummaryMemoryUnknown
	}
	return data, nil
}

func (m *ContextSummaryMemoryMonitor) collect() contextSummaryMemorySample {
	sample := contextSummaryMemorySample{at: m.now()}
	if m.goos != "linux" {
		return sample
	}
	meminfo, err := m.read("/proc/meminfo", 64<<10)
	if err != nil {
		return sample
	}
	available, err := contextSummaryHostAvailable(meminfo)
	if err != nil {
		return sample
	}
	cgroups, err := m.read("/proc/self/cgroup", 64<<10)
	if err != nil {
		return sample
	}
	mounts, err := m.read("/proc/self/mountinfo", 64<<10)
	if err != nil {
		return sample
	}
	directory, err := contextSummaryCgroupDirectory(cgroups, mounts)
	if err != nil {
		return sample
	}
	for depth := 0; ; depth++ {
		if depth > 64 {
			return sample
		}
		currentBytes, err := m.read(directory+"/memory.current", 128)
		if err != nil {
			return sample
		}
		current, _, err := contextSummaryMemoryNumber(currentBytes, false)
		if err != nil {
			return sample
		}
		for _, name := range []string{"memory.max", "memory.high"} {
			raw, err := m.read(directory+"/"+name, 128)
			if err != nil {
				return sample
			}
			limit, unlimited, err := contextSummaryMemoryNumber(raw, true)
			if err != nil {
				return sample
			}
			if unlimited {
				continue
			}
			headroom := uint64(0)
			if current < limit {
				headroom = limit - current
			}
			if headroom < available {
				available = headroom
			}
		}
		if directory == "/sys/fs/cgroup" {
			break
		}
		directory = path.Dir(directory)
	}
	// A process moved between cgroups during sampling must not reuse the old
	// larger budget. The next serial sample will resolve its new hierarchy.
	after, err := m.read("/proc/self/cgroup", 64<<10)
	if err != nil || string(after) != string(cgroups) {
		return sample
	}
	sample.available, sample.known = available, true
	return sample
}

func contextSummaryMemoryNumber(raw []byte, allowUnlimited bool) (uint64, bool, error) {
	value := strings.TrimSpace(string(raw))
	if allowUnlimited && value == "max" {
		return 0, true, nil
	}
	if value == "" {
		return 0, false, errContextSummaryMemoryUnknown
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return 0, false, errContextSummaryMemoryUnknown
		}
	}
	number, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, false, errContextSummaryMemoryUnknown
	}
	return number, false, nil
}

func contextSummaryHostAvailable(raw []byte) (uint64, error) {
	values := map[string]uint64{}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || (fields[0] != "MemAvailable:" && fields[0] != "MemTotal:") {
			continue
		}
		if len(fields) != 3 || fields[2] != "kB" {
			return 0, errContextSummaryMemoryUnknown
		}
		if _, exists := values[fields[0]]; exists {
			return 0, errContextSummaryMemoryUnknown
		}
		value, _, err := contextSummaryMemoryNumber([]byte(fields[1]), false)
		if err != nil || value > math.MaxUint64/1024 {
			return 0, errContextSummaryMemoryUnknown
		}
		values[fields[0]] = value * 1024
	}
	available, ok := values["MemAvailable:"]
	total := values["MemTotal:"]
	if !ok || total == 0 || available > total {
		return 0, errContextSummaryMemoryUnknown
	}
	return available, nil
}

func contextSummaryCgroupDirectory(cgroups, mounts []byte) (string, error) {
	member := ""
	for _, line := range strings.Split(strings.TrimSpace(string(cgroups)), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 || parts[0] != "0" || parts[1] != "" || member != "" {
			return "", errContextSummaryMemoryUnknown
		}
		member = parts[2]
	}
	if member == "" || len(member) > 4096 || member[0] != '/' || path.Clean(member) != member || strings.ContainsAny(member, "\\\x00") {
		return "", errContextSummaryMemoryUnknown
	}
	found := false
	for _, line := range strings.Split(string(mounts), "\n") {
		parts := strings.SplitN(line, " - ", 2)
		if len(parts) != 2 {
			continue
		}
		left, right := strings.Fields(parts[0]), strings.Fields(parts[1])
		if len(right) == 0 || right[0] != "cgroup2" {
			continue
		}
		if found || len(left) < 6 || left[3] != "/" || left[4] != "/sys/fs/cgroup" {
			return "", errContextSummaryMemoryUnknown
		}
		found = true
	}
	if !found {
		return "", errContextSummaryMemoryUnknown
	}
	if member == "/" {
		return "/sys/fs/cgroup", nil
	}
	return "/sys/fs/cgroup" + member, nil
}
