//go:build windows

package enterprise

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"time"
)

// SupervisorOptions mirrors the Unix supervisor configuration on Windows.
type SupervisorOptions struct {
	DataDir      string
	WorkerExe    string
	WorkerArgs   []string
	WorkerEnv    []string
	PubListener  *net.TCPListener
	AdmListener  *net.TCPListener
	ReadyTimeout time.Duration
	DrainTimeout time.Duration
	Logger       *slog.Logger
}

// IsSupervisedWorker always returns false on Windows (socket FD inheritance is Unix-only).
func IsSupervisedWorker() bool { return false }

// RunSupervisor runs Enterprise Hub directly on Windows with graceful-drain restart support.
func RunSupervisor(ctx context.Context, opts SupervisorOptions) error {
	hub, err := NewHub(ctx, HubOptions{DataDir: opts.DataDir, Logger: opts.Logger})
	if err != nil {
		return err
	}
	hub.SetReloadHandler(func(drainTimeout time.Duration, _ string) (ReloadResult, error) {
		exe, eErr := os.Executable()
		if eErr != nil {
			return ReloadResult{}, eErr
		}
		if drainTimeout <= 0 {
			drainTimeout = 30 * time.Second
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			dCtx, cancel := context.WithTimeout(context.Background(), drainTimeout)
			_ = hub.DrainAndClose(dCtx)
			cancel()
			cmd := exec.Command(exe, os.Args[1:]...)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			_ = cmd.Start()
			os.Exit(0)
		}()
		return ReloadResult{Method: "windows_graceful_drain_restart"}, nil
	}, false)

	if err := hub.Start(ctx); err != nil {
		_ = hub.Shutdown(context.Background())
		return err
	}
	hub.markUpdateBootComplete()

	waitCh := make(chan error, 1)
	go func() { waitCh <- hub.Wait() }()
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return hub.Shutdown(shutCtx)
	case srvErr := <-waitCh:
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = hub.Shutdown(shutCtx)
		return srvErr
	}
}

// RunSupervisedWorker is unused on Windows.
func RunSupervisedWorker(ctx context.Context, opts HubOptions) error {
	return fmt.Errorf("supervised worker mode is not supported on Windows")
}
