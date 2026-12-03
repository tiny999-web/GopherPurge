package memory

import "testing"

func TestNormalizeMode(t *testing.T) {
	if got := NormalizeMode("light"); got != ModeLight {
		t.Fatalf("expected ModeLight, got %q", got)
	}
	if got := NormalizeMode("deep"); got != ModeDeep {
		t.Fatalf("expected ModeDeep, got %q", got)
	}
	if got := NormalizeMode(""); got != ModeDeep {
		t.Fatalf("expected default ModeDeep for empty input, got %q", got)
	}
	if got := NormalizeMode("unknown"); got != ModeDeep {
		t.Fatalf("expected default ModeDeep for unknown input, got %q", got)
	}
}

func TestCollectExcludedPIDs(t *testing.T) {
	parentByPID := map[uint32]uint32{
		100: 1,   // self
		200: 100, // direct child (e.g., webview2 host)
		300: 200, // grandchild (e.g., webview2 renderer)
		400: 50,  // unrelated process
		500: 500, // self-parent edge case
	}

	excluded := collectExcludedPIDs(100, parentByPID)

	for _, mustExclude := range []uint32{0, 4, 100, 200, 300} {
		if _, ok := excluded[mustExclude]; !ok {
			t.Fatalf("expected PID %d to be excluded", mustExclude)
		}
	}

	for _, mustInclude := range []uint32{400, 500} {
		if _, ok := excluded[mustInclude]; ok {
			t.Fatalf("did not expect PID %d to be excluded", mustInclude)
		}
	}
}

func TestGetMemoryInfo(t *testing.T) {
	info, err := GetMemoryInfo()
	if err != nil {
		t.Fatalf("GetMemoryInfo failed: %v", err)
	}

	if info.TotalBytes == 0 {
		t.Fatalf("expected TotalBytes > 0")
	}
	if info.UsedBytes+info.AvailableBytes != info.TotalBytes {
		t.Fatalf("expected UsedBytes(%d) + AvailableBytes(%d) == TotalBytes(%d)",
			info.UsedBytes, info.AvailableBytes, info.TotalBytes)
	}
	if info.UsedPercent < 0 || info.UsedPercent > 100 {
		t.Fatalf("expected UsedPercent in [0, 100], got %v", info.UsedPercent)
	}
	if info.CacheSource != "standby" && info.CacheSource != "system_cache" {
		t.Fatalf("unexpected CacheSource %q", info.CacheSource)
	}
	t.Logf("Memory snapshot: Total=%.2f GB, Used=%.2f GB (%.1f%%), Avail=%.2f GB, Cached=%.2f GB (%s), Admin=%v",
		float64(info.TotalBytes)/(1<<30),
		float64(info.UsedBytes)/(1<<30),
		info.UsedPercent,
		float64(info.AvailableBytes)/(1<<30),
		float64(info.CachedBytes)/(1<<30),
		info.CacheSource,
		info.IsAdmin,
	)
}
