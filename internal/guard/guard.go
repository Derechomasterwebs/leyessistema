package guard

import (
	"bufio"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	LevelNormal   = "normal"
	LevelPressure = "pressure"
	LevelCritical = "critical"

	defaultPressureMemPct = 78.0
	defaultCriticalMemPct = 88.0
	defaultPressureDiskMB = int64(1024)
	defaultCriticalDiskMB = int64(400)
)

// Snapshot describes the current resource health and load-shedding level.
type Snapshot struct {
	Level         string  `json:"level"` // normal | pressure | critical
	Reason        string  `json:"reason,omitempty"`
	HostMemPct    float64 `json:"hostMemPct"`
	HostMemAvailMB int64  `json:"hostMemAvailMb"`
	HostMemTotalMB int64  `json:"hostMemTotalMb"`
	GoAllocMB     float64 `json:"goAllocMb"`
	GoSysMB       float64 `json:"goSysMb"`
	DiskFreeMB    int64   `json:"diskFreeMb"`
	Goroutines    int     `json:"goroutines"`
	UpdatedAt     string  `json:"updatedAt"`
}

// Guard monitors host RAM, Go heap, goroutines, and disk free space with minimal overhead
// and flips between normal / pressure / critical to protect the server from OOM or disk-full crashes.
type Guard struct {
	diskPath string
	onLevel  func(level string, snap Snapshot)

	mu            sync.RWMutex
	snap          Snapshot
	lastFreeOSMem time.Time
}

func New(diskPath string) *Guard {
	if strings.TrimSpace(diskPath) == "" {
		diskPath = "."
	}
	g := &Guard{
		diskPath: diskPath,
	}
	g.Sample()
	return g
}

func (g *Guard) SetOnLevelChange(fn func(level string, snap Snapshot)) {
	g.mu.Lock()
	g.onLevel = fn
	g.mu.Unlock()
}

// Start runs lightweight periodic sampling until stopCh is closed.
func (g *Guard) Start(stopCh <-chan struct{}, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				g.Sample()
			}
		}
	}()
}

// Sample refreshes resource metrics and updates the protection level.
func (g *Guard) Sample() Snapshot {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	totalMB, availMB, memPct := readHostMemInfo()
	diskFreeMB := readDiskFreeMB(g.diskPath)
	goroutines := runtime.NumGoroutine()

	level, reason := Classify(memPct, availMB, diskFreeMB)

	snap := Snapshot{
		Level:          level,
		Reason:         reason,
		HostMemPct:     memPct,
		HostMemAvailMB: availMB,
		HostMemTotalMB: totalMB,
		GoAllocMB:      float64(ms.Alloc) / (1 << 20),
		GoSysMB:        float64(ms.Sys) / (1 << 20),
		DiskFreeMB:     diskFreeMB,
		Goroutines:     goroutines,
		UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
	}

	g.mu.Lock()
	prevLevel := g.snap.Level
	g.snap = snap
	cb := g.onLevel
	shouldFree := (level == LevelPressure || level == LevelCritical) && time.Since(g.lastFreeOSMem) > 60*time.Second
	if shouldFree {
		g.lastFreeOSMem = time.Now()
	}
	g.mu.Unlock()

	if shouldFree {
		go func() {
			runtime.GC()
			debug.FreeOSMemory()
		}()
	}
	if cb != nil && prevLevel != "" && prevLevel != level {
		go cb(level, snap)
	}
	return snap
}

func (g *Guard) Snapshot() Snapshot {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.snap
}

func (g *Guard) AllowHeavyTask() (bool, string) {
	s := g.Snapshot()
	if s.Level == LevelCritical {
		return false, "El servidor está protegiendo recursos temporalmente (" + s.Reason + "). La lectura sigue disponible; inténtalo en unos minutos."
	}
	return true, ""
}

func (g *Guard) AllowBackgroundSync() bool {
	return g.Snapshot().Level == LevelNormal
}

// Classify computes normal/pressure/critical from host memory % and free disk MB.
func Classify(hostMemPct float64, hostMemAvailMB, diskFreeMB int64) (level, reason string) {
	var reasons []string
	crit := false
	press := false

	if hostMemPct >= defaultCriticalMemPct || (hostMemAvailMB > 0 && hostMemAvailMB < 180) {
		crit = true
		reasons = append(reasons, "memoria RAM crítica")
	} else if hostMemPct >= defaultPressureMemPct {
		press = true
		reasons = append(reasons, "memoria RAM elevada")
	}

	if diskFreeMB > 0 && diskFreeMB < defaultCriticalDiskMB {
		crit = true
		reasons = append(reasons, "espacio en disco crítico")
	} else if diskFreeMB > 0 && diskFreeMB < defaultPressureDiskMB {
		press = true
		reasons = append(reasons, "espacio en disco bajo")
	}

	if crit {
		return LevelCritical, strings.Join(reasons, ", ")
	}
	if press {
		return LevelPressure, strings.Join(reasons, ", ")
	}
	return LevelNormal, ""
}

func readHostMemInfo() (totalMB, availMB int64, usedPct float64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, 0
	}
	defer f.Close()

	var totalKB, availKB, freeKB int64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = v
		case "MemAvailable:":
			availKB = v
		case "MemFree:":
			freeKB = v
		}
	}
	if availKB == 0 {
		availKB = freeKB
	}
	if totalKB <= 0 {
		return 0, 0, 0
	}
	usedPct = float64(totalKB-availKB) / float64(totalKB) * 100.0
	return totalKB / 1024, availKB / 1024, usedPct
}

func readDiskFreeMB(path string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0
	}
	free := st.Bavail * uint64(st.Bsize)
	return int64(free / (1 << 20))
}
