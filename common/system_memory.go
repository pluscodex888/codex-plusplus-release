package common

import (
	"errors"
	"io"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
)

var errSystemMemoryUnknown = errors.New("cgroup memory pressure unavailable")

var sampleSystemMemoryUsage = effectiveSystemMemoryUsage

func effectiveSystemMemoryUsage(hostPercent float64) float64 {
	return systemMemoryUsage(hostPercent, runtime.GOOS, readSystemMemoryFile)
}

// Keep the existing host fallback on unsupported platforms/topologies. On
// Linux, the busiest finite cgroup budget can be tighter than host memory.
// Like the summary cache monitor, reads and ancestor traversal are bounded;
// no request body or user-provided filesystem path enters this sampler.
func systemMemoryUsage(hostPercent float64, goos string, read func(string, int) ([]byte, error)) float64 {
	if goos != "linux" {
		return hostPercent
	}
	cgroups, err := read("/proc/self/cgroup", 64<<10)
	if err != nil {
		return hostPercent
	}
	mounts, err := read("/proc/self/mountinfo", 64<<10)
	if err != nil {
		return hostPercent
	}
	directory, err := systemMemoryCgroupDirectory(cgroups, mounts)
	if err != nil {
		return hostPercent
	}
	pressure := hostPercent
	for depth := 0; ; depth++ {
		raw, err := read(directory+"/memory.current", 128)
		if err == nil {
			current, _, parseErr := systemMemoryNumber(raw, false)
			if parseErr == nil {
				// memory.current includes reclaimable page cache. Use the
				// working set, retaining dirty/writeback pages until they can
				// be reclaimed. Unknown statistics keep the conservative total.
				if stat, err := read(directory+"/memory.stat", 64<<10); err == nil {
					current = systemMemoryWorkingSet(current, stat)
				}
				for _, name := range []string{"memory.max", "memory.high"} {
					raw, err := read(directory+"/"+name, 128)
					if err != nil {
						continue
					}
					limit, unlimited, err := systemMemoryNumber(raw, true)
					if err != nil || unlimited {
						continue
					}
					percent := 100.0
					if current < limit {
						percent = float64(current) / float64(limit) * 100
					}
					if percent > pressure {
						pressure = percent
					}
				}
			}
		}
		// Ancestors (notably the host root) can omit memory controller
		// files. Never erase pressure already proved by a readable child.
		if directory == "/sys/fs/cgroup" || depth >= 64 {
			break
		}
		directory = path.Dir(directory)
	}
	// A move during this sample invalidates the old cgroup observation.
	after, err := read("/proc/self/cgroup", 64<<10)
	if err != nil || string(after) != string(cgroups) {
		return hostPercent
	}
	return pressure
}

// Only clean inactive file pages are discounted. Anonymous memory, active
// files, shared memory and kernel allocations still count toward the limit.
func systemMemoryWorkingSet(current uint64, stat []byte) uint64 {
	values := make(map[string]uint64, 3)
	for _, line := range strings.Split(string(stat), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		key := fields[0]
		if key != "inactive_file" && key != "file_dirty" && key != "file_writeback" {
			continue
		}
		if len(fields) != 2 {
			return current
		}
		if _, duplicate := values[key]; duplicate {
			return current
		}
		value, _, err := systemMemoryNumber([]byte(fields[1]), false)
		if err != nil {
			return current
		}
		values[key] = value
	}
	if len(values) != 3 || values["inactive_file"] > current {
		return current
	}
	reclaimable := values["inactive_file"]
	for _, key := range []string{"file_dirty", "file_writeback"} {
		if values[key] >= reclaimable {
			return current
		}
		reclaimable -= values[key]
	}
	return current - reclaimable
}

func readSystemMemoryFile(name string, limit int) ([]byte, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(raw) > limit {
		return nil, errSystemMemoryUnknown
	}
	return raw, nil
}

func systemMemoryNumber(raw []byte, allowUnlimited bool) (uint64, bool, error) {
	value := strings.TrimSpace(string(raw))
	if allowUnlimited && value == "max" {
		return 0, true, nil
	}
	if value == "" {
		return 0, false, errSystemMemoryUnknown
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return 0, false, errSystemMemoryUnknown
		}
	}
	number, err := strconv.ParseUint(value, 10, 64)
	return number, false, err
}

func systemMemoryCgroupDirectory(cgroups, mounts []byte) (string, error) {
	member := ""
	for _, line := range strings.Split(strings.TrimSpace(string(cgroups)), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 || parts[0] != "0" || parts[1] != "" || member != "" {
			return "", errSystemMemoryUnknown
		}
		member = parts[2]
	}
	if member == "" || len(member) > 4096 || member[0] != '/' || path.Clean(member) != member || strings.ContainsAny(member, "\\\x00") {
		return "", errSystemMemoryUnknown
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
			return "", errSystemMemoryUnknown
		}
		found = true
	}
	if !found {
		return "", errSystemMemoryUnknown
	}
	if member == "/" {
		return "/sys/fs/cgroup", nil
	}
	return "/sys/fs/cgroup" + member, nil
}
