//go:build windows

package memory

import (
	"fmt"
	"math"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	systemMemoryListInformation = 80

	memoryPurgeStandbyList uint32 = 4

	seDebugPrivilege                = "SeDebugPrivilege"
	seProfileSingleProcessPrivilege = "SeProfileSingleProcessPrivilege"
	seIncreaseQuotaPrivilege        = "SeIncreaseQuotaPrivilege"
)

var (
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modNtdll    = windows.NewLazySystemDLL("ntdll.dll")

	procGlobalMemoryStatusEx   = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetPerformanceInfo     = modKernel32.NewProc("K32GetPerformanceInfo")
	procGetProcessMemoryInfo   = modKernel32.NewProc("K32GetProcessMemoryInfo")
	procEmptyWorkingSet        = modKernel32.NewProc("K32EmptyWorkingSet")
	procSetSystemFileCacheSize = modKernel32.NewProc("SetSystemFileCacheSize")

	procNtQuerySystemInformation = modNtdll.NewProc("NtQuerySystemInformation")
	procNtSetSystemInformation   = modNtdll.NewProc("NtSetSystemInformation")

	privOnce sync.Once
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type performanceInformation struct {
	Cb                uint32
	CommitTotal       uintptr
	CommitLimit       uintptr
	CommitPeak        uintptr
	PhysicalTotal     uintptr
	PhysicalAvailable uintptr
	SystemCache       uintptr
	KernelTotal       uintptr
	KernelPaged       uintptr
	KernelNonpaged    uintptr
	PageSize          uintptr
	HandleCount       uint32
	ProcessCount      uint32
	ThreadCount       uint32
}

type systemMemoryListInformationStruct struct {
	ZeroPageCount             uintptr
	FreePageCount             uintptr
	ModifiedPageCount         uintptr
	ModifiedNoWritePageCount  uintptr
	BadPageCount              uintptr
	PageCountByPriority       [8]uintptr
	RepurposedPagesByPriority [8]uintptr
	ModifiedPageCountPageFile uintptr
}

type processMemoryCounters struct {
	Cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// InitPrivileges enables the Windows token privileges needed for inspecting
// Standby lists, trimming elevated process working sets, and flushing caches.
// Missing privileges are ignored gracefully so un-elevated runs still function.
func InitPrivileges() {
	privOnce.Do(func() {
		_ = enablePrivilege(seDebugPrivilege)
		_ = enablePrivilege(seProfileSingleProcessPrivilege)
		_ = enablePrivilege(seIncreaseQuotaPrivilege)
	})
}

// IsAdmin reports whether the current process token is elevated.
func IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// GetMemoryInfo queries Windows for live physical memory and Standby/Cache metrics.
func GetMemoryInfo() (Info, error) {
	InitPrivileges()

	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	r1, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r1 == 0 {
		return Info{}, fmt.Errorf("GlobalMemoryStatusEx failed: %w", err)
	}

	used := safeSub(ms.TotalPhys, ms.AvailPhys)
	usedPercent := 0.0
	if ms.TotalPhys > 0 {
		usedPercent = math.Round((float64(used)*100.0/float64(ms.TotalPhys))*10) / 10
	}

	cachedBytes, cacheSource := queryCachedBytes()

	return Info{
		TotalBytes:     ms.TotalPhys,
		UsedBytes:      used,
		AvailableBytes: ms.AvailPhys,
		CachedBytes:    cachedBytes,
		CacheSource:    cacheSource,
		UsedPercent:    usedPercent,
		IsAdmin:        IsAdmin(),
		Timestamp:      nowMillis(),
	}, nil
}

// Release performs either Light (working sets only) or Deep (working sets +
// Standby list + system file cache, without forced modified-page flush) cleanup.
func Release(mode CleanMode) (ReleaseResult, error) {
	InitPrivileges()

	started := time.Now()
	before, err := GetMemoryInfo()
	if err != nil {
		return ReleaseResult{}, err
	}

	res := ReleaseResult{
		Mode:   mode,
		Before: before,
	}

	trimmed, processed, skipped, enumErr := trimAllProcessWorkingSets()
	res.WorkingSetTrimmedBytes = trimmed
	res.ProcessedProcesses = processed
	res.SkippedProcesses = skipped
	if enumErr != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("进程枚举部分异常: %v", enumErr))
	}

	if mode == ModeDeep {
		if err := purgeStandbyList(); err != nil {
			res.Warnings = append(res.Warnings, "清理 Standby 缓存需要管理员权限")
		} else {
			res.StandbyPurged = true
		}

		if err := flushSystemFileCache(); err != nil {
			res.Warnings = append(res.Warnings, "修剪系统文件缓存未获得权限")
		} else {
			res.FileCacheFlushed = true
		}
	}

	// Give the Windows memory manager a brief window to settle counters.
	time.Sleep(120 * time.Millisecond)

	after, err := GetMemoryInfo()
	if err != nil {
		return res, err
	}

	res.After = after
	res.PhysicalFreedBytes = safeSub(after.AvailableBytes, before.AvailableBytes)
	res.CacheFreedBytes = safeSub(before.CachedBytes, after.CachedBytes)
	res.DurationMs = time.Since(started).Milliseconds()
	res.CompletedAt = nowMillis()

	return res, nil
}

func queryCachedBytes() (uint64, string) {
	pageSize := uint64(4096)
	var fallbackCache uint64

	var pi performanceInformation
	pi.Cb = uint32(unsafe.Sizeof(pi))
	if r1, _, _ := procGetPerformanceInfo.Call(uintptr(unsafe.Pointer(&pi)), uintptr(pi.Cb)); r1 != 0 {
		if pi.PageSize > 0 {
			pageSize = uint64(pi.PageSize)
		}
		fallbackCache = uint64(pi.SystemCache) * pageSize
	}

	var memList systemMemoryListInformationStruct
	var retLen uint32
	status, _, _ := procNtQuerySystemInformation.Call(
		uintptr(systemMemoryListInformation),
		uintptr(unsafe.Pointer(&memList)),
		unsafe.Sizeof(memList),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if int32(status) >= 0 {
		var standbyPages uint64
		for _, count := range memList.PageCountByPriority {
			standbyPages += uint64(count)
		}
		return standbyPages * pageSize, "standby"
	}

	return fallbackCache, "system_cache"
}

func trimAllProcessWorkingSets() (trimmedBytes uint64, processed int, skipped int, err error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, 0, 0, err
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))

	if err := windows.Process32First(snapshot, &entry); err != nil {
		return 0, 0, 0, err
	}

	parentByPID := make(map[uint32]uint32, 256)
	pids := make([]uint32, 0, 256)
	for {
		parentByPID[entry.ProcessID] = entry.ParentProcessID
		pids = append(pids, entry.ProcessID)
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}

	excluded := collectExcludedPIDs(uint32(os.Getpid()), parentByPID)

	const desiredAccess = windows.PROCESS_QUERY_INFORMATION | windows.PROCESS_SET_QUOTA
	const fallbackAccess = windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.PROCESS_SET_QUOTA

	for _, pid := range pids {
		if _, skip := excluded[pid]; skip {
			continue
		}

		handle, openErr := windows.OpenProcess(desiredAccess, false, pid)
		if openErr != nil {
			handle, openErr = windows.OpenProcess(fallbackAccess, false, pid)
			if openErr != nil {
				skipped++
				continue
			}
		}

		beforeWS, hasBefore := readWorkingSet(handle)
		r1, _, _ := procEmptyWorkingSet.Call(uintptr(handle))
		if r1 == 0 {
			skipped++
			_ = windows.CloseHandle(handle)
			continue
		}

		processed++
		if hasBefore {
			if afterWS, hasAfter := readWorkingSet(handle); hasAfter {
				trimmedBytes += safeSub(beforeWS, afterWS)
			}
		}

		_ = windows.CloseHandle(handle)
	}

	return trimmedBytes, processed, skipped, nil
}

func readWorkingSet(handle windows.Handle) (uint64, bool) {
	var pmc processMemoryCounters
	pmc.Cb = uint32(unsafe.Sizeof(pmc))
	r1, _, _ := procGetProcessMemoryInfo.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&pmc)),
		uintptr(pmc.Cb),
	)
	if r1 == 0 {
		return 0, false
	}
	return uint64(pmc.WorkingSetSize), true
}

func purgeStandbyList() error {
	_ = enablePrivilege(seProfileSingleProcessPrivilege)
	cmd := memoryPurgeStandbyList
	status, _, _ := procNtSetSystemInformation.Call(
		uintptr(systemMemoryListInformation),
		uintptr(unsafe.Pointer(&cmd)),
		unsafe.Sizeof(cmd),
	)
	if int32(status) < 0 {
		return fmt.Errorf("NtSetSystemInformation(MemoryPurgeStandbyList) status=0x%X", uint32(status))
	}
	return nil
}

func flushSystemFileCache() error {
	_ = enablePrivilege(seIncreaseQuotaPrivilege)
	allOnes := ^uintptr(0)
	r1, _, err := procSetSystemFileCacheSize.Call(allOnes, allOnes, 0)
	if r1 == 0 {
		return fmt.Errorf("SetSystemFileCacheSize failed: %w", err)
	}
	return nil
}

func enablePrivilege(name string) error {
	var token windows.Token
	err := windows.OpenProcessToken(
		windows.CurrentProcess(),
		windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY,
		&token,
	)
	if err != nil {
		return err
	}
	defer token.Close()

	var luid windows.LUID
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	if err := windows.LookupPrivilegeValue(nil, namePtr, &luid); err != nil {
		return err
	}

	tp := windows.Tokenprivileges{
		PrivilegeCount: 1,
		Privileges: [1]windows.LUIDAndAttributes{
			{
				Luid:       luid,
				Attributes: windows.SE_PRIVILEGE_ENABLED,
			},
		},
	}

	if err := windows.AdjustTokenPrivileges(token, false, &tp, 0, nil, nil); err != nil {
		return err
	}
	// AdjustTokenPrivileges returns ERROR_NOT_ALL_ASSIGNED if the caller lacks the privilege.
	if err := windows.GetLastError(); err != nil {
		return err
	}
	return nil
}
