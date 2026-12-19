package cendoj

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SystemResources holds a point-in-time snapshot of available host RAM and disk.
type SystemResources struct {
	RAMAvailableMB int64     `json:"ramAvailableMb"`
	RAMTotalMB     int64     `json:"ramTotalMb"`
	DiskFreeMB     int64     `json:"diskFreeMb"`
	DiskTotalMB    int64     `json:"diskTotalMb"`
	ProbedAt       time.Time `json:"probedAt"`
}

// ProbeResources reads Linux /proc/meminfo and Statfs for diskPath.
// Missing metrics are reported as -1 so CheckFit can fail safely only when measured.
func ProbeResources(diskPath string) SystemResources {
	res := SystemResources{
		RAMAvailableMB: -1,
		RAMTotalMB:     -1,
		DiskFreeMB:     -1,
		DiskTotalMB:    -1,
		ProbedAt:       time.Now().UTC(),
	}

	if f, err := os.Open("/proc/meminfo"); err == nil {
		defer f.Close()
		var memAvailKB, memFreeKB, buffersKB, cachedKB, memTotalKB int64
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 2 {
				continue
			}
			val, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil {
				continue
			}
			switch fields[0] {
			case "MemTotal:":
				memTotalKB = val
			case "MemAvailable:":
				memAvailKB = val
			case "MemFree:":
				memFreeKB = val
			case "Buffers:":
				buffersKB = val
			case "Cached:":
				cachedKB = val
			}
		}
		if memTotalKB > 0 {
			res.RAMTotalMB = memTotalKB / 1024
		}
		if memAvailKB > 0 {
			res.RAMAvailableMB = memAvailKB / 1024
		} else if memFreeKB > 0 {
			res.RAMAvailableMB = (memFreeKB + buffersKB + cachedKB) / 1024
		}
	}

	if diskPath == "" {
		diskPath = "."
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(diskPath, &st); err == nil {
		res.DiskFreeMB = int64(st.Bavail) * int64(st.Bsize) / (1024 * 1024)
		res.DiskTotalMB = int64(st.Blocks) * int64(st.Bsize) / (1024 * 1024)
	}
	return res
}

// CheckFit reports whether host RAM and disk satisfy the crawler safety floors.
func CheckFit(diskPath string, minRAMMB, minDiskMB int) (bool, string, SystemResources) {
	res := ProbeResources(diskPath)
	if minRAMMB > 0 && res.RAMAvailableMB >= 0 && res.RAMAvailableMB < int64(minRAMMB) {
		return false, fmt.Sprintf("RAM disponible insuficiente (%d MB < %d MB requeridos)", res.RAMAvailableMB, minRAMMB), res
	}
	if minDiskMB > 0 && res.DiskFreeMB >= 0 && res.DiskFreeMB < int64(minDiskMB) {
		return false, fmt.Sprintf("Espacio en disco insuficiente (%d MB < %d MB requeridos)", res.DiskFreeMB, minDiskMB), res
	}
	return true, "Recursos suficientes", res
}
