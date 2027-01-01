//go:build !windows

package enterprise

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

// RunSupervisedWorker starts a Hub inside a supervisor-spawned child process, inheriting open TCP listener FD(s),
// signaling READY once accepting traffic, and supporting zero-downtime reload + SIGUSR1 graceful SSE drain.
func RunSupervisedWorker(ctx context.Context, opts HubOptions) error {
	pubFD, err := strconv.Atoi(strings.TrimSpace(os.Getenv(envPubFD)))
	if err != nil || pubFD < 3 {
		return fmt.Errorf("invalid inherited public FD %q", os.Getenv(envPubFD))
	}
	pubFile := os.NewFile(uintptr(pubFD), "enterprise-pub-ln")
	pubLn, err := net.FileListener(pubFile)
	_ = pubFile.Close()
	if err != nil {
		return fmt.Errorf("inherit public listener: %w", err)
	}

	var admLn net.Listener
	if rawAdm := strings.TrimSpace(os.Getenv(envAdmFD)); rawAdm != "" {
		if admFD, aErr := strconv.Atoi(rawAdm); aErr == nil && admFD >= 3 {
			admFile := os.NewFile(uintptr(admFD), "enterprise-adm-ln")
			admLn, err = net.FileListener(admFile)
			_ = admFile.Close()
			if err != nil {
				_ = pubLn.Close()
				return fmt.Errorf("inherit admin listener: %w", err)
			}
		}
	}

	readyFD, _ := strconv.Atoi(strings.TrimSpace(os.Getenv(envReadyFD)))
	ctlFD, _ := strconv.Atoi(strings.TrimSpace(os.Getenv(envCtlFD)))
	ackFD, _ := strconv.Atoi(strings.TrimSpace(os.Getenv(envCtlAckFD)))
	var readyW, ctlW, ackR *os.File
	if readyFD >= 3 {
		readyW = os.NewFile(uintptr(readyFD), "enterprise-ready-w")
	}
	if ctlFD >= 3 {
		ctlW = os.NewFile(uintptr(ctlFD), "enterprise-ctl-w")
	}
	if ackFD >= 3 {
		ackR = os.NewFile(uintptr(ackFD), "enterprise-ack-r")
	}
	defer func() {
		if ctlW != nil {
			_ = ctlW.Close()
		}
		if ackR != nil {
			_ = ackR.Close()
		}
	}()

	hub, err := NewHub(ctx, opts)
	if err != nil {
		if readyW != nil {
			_ = readyW.Close()
		}
		_ = pubLn.Close()
		if admLn != nil {
			_ = admLn.Close()
		}
		return err
	}

	defaultDrainSec := int(defaultDrainTimeout.Seconds())
	if v, vErr := strconv.Atoi(strings.TrimSpace(os.Getenv(envDrainTimeout))); vErr == nil && v >= 1 && v <= 900 {
		defaultDrainSec = v
	}
	var requestedDrainSec atomic.Int64
	requestedDrainSec.Store(int64(defaultDrainSec))

	if ctlW != nil && ackR != nil {
		var ipcMu sync.Mutex
		ackScanner := bufio.NewScanner(ackR)
		hub.SetReloadHandler(func(drainTimeout time.Duration, backupPath string) (ReloadResult, error) {
			ipcMu.Lock()
			defer ipcMu.Unlock()
			dSec := int(drainTimeout.Seconds())
			if dSec <= 0 {
				dSec = defaultDrainSec
			}
			requestedDrainSec.Store(int64(dSec))
			cmdLine := fmt.Sprintf("RELOAD %d", dSec)
			if strings.TrimSpace(backupPath) != "" {
				cmdLine += " " + strings.TrimSpace(backupPath)
			}
			if _, wErr := io.WriteString(ctlW, cmdLine+"\n"); wErr != nil {
				return ReloadResult{}, fmt.Errorf("send reload signal to supervisor: %w", wErr)
			}
			if !ackScanner.Scan() {
				return ReloadResult{}, errors.New("supervisor closed control channel during reload")
			}
			reply := strings.TrimSpace(ackScanner.Text())
			if strings.HasPrefix(reply, "OK") {
				fields := strings.Fields(reply)
				res := ReloadResult{Method: "zero_downtime_fd_handoff"}
				if len(fields) >= 2 {
					res.NewPID, _ = strconv.Atoi(fields[1])
				}
				if len(fields) >= 3 {
					res.NewVersion = fields[2]
				}
				return res, nil
			}
			return ReloadResult{}, errors.New(strings.TrimSpace(strings.TrimPrefix(reply, "ERR")))
		}, true)
	}

	if err := hub.StartWithListeners(ctx, pubLn, admLn); err != nil {
		if readyW != nil {
			_ = readyW.Close()
		}
		_ = hub.Shutdown(context.Background())
		return err
	}
	hub.markUpdateBootComplete()

	if readyW != nil {
		_, _ = fmt.Fprintf(readyW, "READY %d %s\n", os.Getpid(), version.Current())
		_ = readyW.Close()
	}

	drainSigCh := make(chan os.Signal, 2)
	signal.Notify(drainSigCh, syscall.SIGUSR1)
	defer signal.Stop(drainSigCh)

	waitCh := make(chan error, 1)
	go func() { waitCh <- hub.Wait() }()

	select {
	case <-drainSigCh:
		dSec := requestedDrainSec.Load()
		if dSec <= 0 {
			dSec = int64(defaultDrainSec)
		}
		drainCtx, cancel := context.WithTimeout(context.Background(), time.Duration(dSec)*time.Second)
		defer cancel()
		return hub.DrainAndClose(drainCtx)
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
