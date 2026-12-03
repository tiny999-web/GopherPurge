package memory

import "time"

// CleanMode represents the memory release depth.
type CleanMode string

const (
	ModeLight CleanMode = "light"
	ModeDeep  CleanMode = "deep"
)

// Info captures a point-in-time snapshot of Windows physical and cache memory.
type Info struct {
	TotalBytes     uint64  `json:"totalBytes"`
	UsedBytes      uint64  `json:"usedBytes"`
	AvailableBytes uint64  `json:"availableBytes"`
	CachedBytes    uint64  `json:"cachedBytes"`
	CacheSource    string  `json:"cacheSource"` // "standby" when NtQuerySystemInformation succeeds, else "system_cache"
	UsedPercent    float64 `json:"usedPercent"`
	IsAdmin        bool    `json:"isAdmin"`
	Timestamp      int64   `json:"timestamp"`
}

// ReleaseResult summarizes the before/after impact of a manual memory cleanup run.
type ReleaseResult struct {
	Mode                   CleanMode `json:"mode"`
	PhysicalFreedBytes     uint64    `json:"physicalFreedBytes"`
	CacheFreedBytes        uint64    `json:"cacheFreedBytes"`
	WorkingSetTrimmedBytes uint64    `json:"workingSetTrimmedBytes"`
	ProcessedProcesses     int       `json:"processedProcesses"`
	SkippedProcesses       int       `json:"skippedProcesses"`
	StandbyPurged          bool      `json:"standbyPurged"`
	FileCacheFlushed       bool      `json:"fileCacheFlushed"`
	DurationMs             int64     `json:"durationMs"`
	Before                 Info      `json:"before"`
	After                  Info      `json:"after"`
	CompletedAt            int64     `json:"completedAt"`
	Warnings               []string  `json:"warnings,omitempty"`
}

// NormalizeMode validates user-supplied mode strings and defaults to deep mode.
func NormalizeMode(raw string) CleanMode {
	switch CleanMode(raw) {
	case ModeLight:
		return ModeLight
	default:
		return ModeDeep
	}
}

// collectExcludedPIDs returns the set of PIDs that must never be trimmed:
// system kernel pseudo-processes (0, 4), selfPID, and all descendants of selfPID
// (such as Wails' own msedgewebview2 child processes).
func collectExcludedPIDs(selfPID uint32, parentByPID map[uint32]uint32) map[uint32]struct{} {
	excluded := map[uint32]struct{}{
		0:       {},
		4:       {},
		selfPID: {},
	}

	children := make(map[uint32][]uint32)
	for pid, ppid := range parentByPID {
		if pid == 0 || pid == ppid {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}

	queue := []uint32{selfPID}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, child := range children[curr] {
			if _, seen := excluded[child]; seen {
				continue
			}
			excluded[child] = struct{}{}
			queue = append(queue, child)
		}
	}

	return excluded
}

func safeSub(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return 0
}

func nowMillis() int64 {
	return time.Now().UnixMilli()
}
