package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"gopherpurge/internal/memory"
)

// App exposes backend capabilities to the Wails WebView frontend.
type App struct {
	ctx context.Context

	releaseMu   sync.Mutex
	pinMu       sync.Mutex
	alwaysOnTop bool

	stopOnce sync.Once
	stopCh   chan struct{}
}

// NewApp creates a new App instance.
func NewApp() *App {
	return &App{
		stopCh: make(chan struct{}),
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	memory.InitPrivileges()
	go a.startMemoryTicker()
}

func (a *App) shutdown(_ context.Context) {
	a.stopOnce.Do(func() {
		close(a.stopCh)
	})
}

func (a *App) startMemoryTicker() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-a.stopCh:
			return
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			info, err := memory.GetMemoryInfo()
			if err != nil {
				continue
			}
			runtime.EventsEmit(a.ctx, "memory:update", info)
		}
	}
}

// GetMemoryInfo returns the current physical & cached memory metrics.
func (a *App) GetMemoryInfo() (memory.Info, error) {
	return memory.GetMemoryInfo()
}

// ReleaseMemory triggers a manual memory cleanup in either "deep" or "light" mode.
func (a *App) ReleaseMemory(mode string) (memory.ReleaseResult, error) {
	if !a.releaseMu.TryLock() {
		return memory.ReleaseResult{}, errors.New("正在清理中，请稍候")
	}
	defer a.releaseMu.Unlock()

	cleanMode := memory.NormalizeMode(mode)
	res, err := memory.Release(cleanMode)
	if err != nil {
		return res, err
	}

	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "memory:update", res.After)
	}
	return res, nil
}

// ToggleAlwaysOnTop switches the window always-on-top pin state and returns the new state.
func (a *App) ToggleAlwaysOnTop() bool {
	a.pinMu.Lock()
	defer a.pinMu.Unlock()

	a.alwaysOnTop = !a.alwaysOnTop
	if a.ctx != nil {
		runtime.WindowSetAlwaysOnTop(a.ctx, a.alwaysOnTop)
	}
	return a.alwaysOnTop
}

// MinimizeWindow minimizes the frameless window.
func (a *App) MinimizeWindow() {
	if a.ctx != nil {
		runtime.WindowMinimise(a.ctx)
	}
}

// CloseApp exits the application cleanly.
func (a *App) CloseApp() {
	if a.ctx != nil {
		runtime.Quit(a.ctx)
	}
}
