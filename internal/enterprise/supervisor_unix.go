//go:build !windows

package enterprise

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
)

const (
	envSupervised   = "AGY_ENT_SUPERVISED"
	envPubFD        = "AGY_ENT_PUB_FD"
	envAdmFD        = "AGY_ENT_ADM_FD"
	envReadyFD      = "AGY_ENT_READY_FD"
	envCtlFD        = "AGY_ENT_CTL_FD"
	envCtlAckFD     = "AGY_ENT_CTL_ACK_FD"
	envDrainTimeout = "AGY_ENT_DRAIN_TIMEOUT_SEC"

	defaultReadyTimeout = 15 * time.Second
	defaultDrainTimeout = 120 * time.Second
)

// SupervisorOptions configures the zero-downtime Master/Worker Enterprise Hub supervisor.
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

// IsSupervisedWorker reports whether the current process was spawned as a socket-inheriting Enterprise worker.
func IsSupervisedWorker() bool {
	return os.Getenv(envSupervised) == "1"
}

type supervisedChild struct {
	cmd      *exec.Cmd
	pid      int
	version  string
	ctlR     *os.File
	ackW     *os.File
	exitedCh chan struct{}
	exitErr  error
	draining atomic.Bool
}

// dupListenerFile duplicates a TCPListener's kernel FD via SyscallConn without calling (*TCPListener).File(),
// which clears O_NONBLOCK on the shared open file description and would disrupt active workers' epoll loops.
func dupListenerFile(ln *net.TCPListener, name string) (*os.File, error) {
	rc, err := ln.SyscallConn()
	if err != nil {
		return nil, err
	}
	var dupFD int
	var dupErr error
	if ctrlErr := rc.Control(func(fd uintptr) {
		dupFD, dupErr = syscall.Dup(int(fd))
		if dupErr == nil {
			syscall.CloseOnExec(dupFD)
		}
	}); ctrlErr != nil {
		return nil, ctrlErr
	}
	if dupErr != nil {
		return nil, dupErr
	}
	return os.NewFile(uintptr(dupFD), name), nil
}

// RunSupervisor holds the Enterprise Hub TCP listening socket(s) open across zero-downtime worker reloads
// and binary upgrades while remaining on a single constant PID for systemd Type=simple compatibility.
func RunSupervisor(ctx context.Context, opts SupervisorOptions) error {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	readyTimeout := opts.ReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = defaultReadyTimeout
	}
	drainTimeout := opts.DrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = defaultDrainTimeout
	}

	exePath := strings.TrimSpace(opts.WorkerExe)
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return fmt.Errorf("supervisor resolve executable: %w", err)
		}
		exePath = updater.CleanExecutablePath(exePath)
	}

	pubTCP := opts.PubListener
	admTCP := opts.AdmListener
	ownedPub := false
	ownedAdm := false
	if pubTCP == nil {
		roHub, err := NewHub(ctx, HubOptions{DataDir: opts.DataDir, ReadOnlyCLI: true})
		if err != nil {
			return err
		}
		cfg := roHub.GetConfig()
		_ = roHub.Shutdown(context.Background())
		if err := ValidateBindSafety(cfg); err != nil {
			return err
		}
		addr := net.JoinHostPort(cfg.BindIP, strconv.Itoa(cfg.Port))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("supervisor listen %s: %w", addr, err)
		}
		pubTCP = ln.(*net.TCPListener)
		ownedPub = true

		if strings.TrimSpace(cfg.AdminBindIP) != "" && cfg.AdminPort > 0 {
			admAddr := net.JoinHostPort(cfg.AdminBindIP, strconv.Itoa(cfg.AdminPort))
			aln, aErr := net.Listen("tcp", admAddr)
			if aErr != nil {
				_ = pubTCP.Close()
				return fmt.Errorf("supervisor admin listen %s: %w", admAddr, aErr)
			}
			admTCP = aln.(*net.TCPListener)
			ownedAdm = true
		}
	}
	defer func() {
		if ownedPub && pubTCP != nil {
			_ = pubTCP.Close()
		}
		if ownedAdm && admTCP != nil {
			_ = admTCP.Close()
		}
	}()

	workerArgs := opts.WorkerArgs
	if len(workerArgs) == 0 {
		workerArgs = []string{"enterprise", "serve", "--worker"}
		if strings.TrimSpace(opts.DataDir) != "" {
			workerArgs = append(workerArgs, "--data-dir", opts.DataDir)
		}
	}

	spawnWorker := func(drainSec int) (*supervisedChild, error) {
		pubFile, err := dupListenerFile(pubTCP, "enterprise-pub-ln")
		if err != nil {
			return nil, fmt.Errorf("dup public listener fd: %w", err)
		}
		var admFile *os.File
		if admTCP != nil {
			admFile, err = dupListenerFile(admTCP, "enterprise-adm-ln")
			if err != nil {
				_ = pubFile.Close()
				return nil, fmt.Errorf("dup admin listener fd: %w", err)
			}
		}
		readyR, readyW, err := os.Pipe()
		if err != nil {
			_ = pubFile.Close()
			if admFile != nil {
				_ = admFile.Close()
			}
			return nil, fmt.Errorf("create ready pipe: %w", err)
		}
		ctlR, ctlW, err := os.Pipe()
		if err != nil {
			_ = pubFile.Close()
			if admFile != nil {
				_ = admFile.Close()
			}
			_ = readyR.Close()
			_ = readyW.Close()
			return nil, fmt.Errorf("create ctl pipe: %w", err)
		}
		ackR, ackW, err := os.Pipe()
		if err != nil {
			_ = pubFile.Close()
			if admFile != nil {
				_ = admFile.Close()
			}
			_ = readyR.Close()
			_ = readyW.Close()
			_ = ctlR.Close()
			_ = ctlW.Close()
			return nil, fmt.Errorf("create ack pipe: %w", err)
		}

		extra := []*os.File{pubFile}
		env := append([]string{}, os.Environ()...)
		if len(opts.WorkerEnv) > 0 {
			env = append(env, opts.WorkerEnv...)
		}
		env = append(env,
			envSupervised+"=1",
			envPubFD+"=3",
			envDrainTimeout+"="+strconv.Itoa(drainSec),
		)
		if admFile != nil {
			env = append(env, fmt.Sprintf("%s=%d", envAdmFD, 3+len(extra)))
			extra = append(extra, admFile)
		}
		env = append(env, fmt.Sprintf("%s=%d", envReadyFD, 3+len(extra)))
		extra = append(extra, readyW)
		env = append(env, fmt.Sprintf("%s=%d", envCtlFD, 3+len(extra)))
		extra = append(extra, ctlW)
		env = append(env, fmt.Sprintf("%s=%d", envCtlAckFD, 3+len(extra)))
		extra = append(extra, ackR)

		cmd := exec.Command(exePath, workerArgs...)
		cmd.Env = env
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.ExtraFiles = extra

		startErr := cmd.Start()
		// Close child-owned ends in parent immediately so EOF detects child crashes cleanly.
		_ = pubFile.Close()
		if admFile != nil {
			_ = admFile.Close()
		}
		_ = readyW.Close()
		_ = ctlW.Close()
		_ = ackR.Close()

		if startErr != nil {
			_ = readyR.Close()
			_ = ctlR.Close()
			_ = ackW.Close()
			return nil, fmt.Errorf("start worker %s: %w", exePath, startErr)
		}

		child := &supervisedChild{
			cmd:      cmd,
			pid:      cmd.Process.Pid,
			ctlR:     ctlR,
			ackW:     ackW,
			exitedCh: make(chan struct{}),
		}
		go func() {
			child.exitErr = cmd.Wait()
			close(child.exitedCh)
		}()

		readyCh := make(chan string, 1)
		go func() {
			defer readyR.Close()
			sc := bufio.NewScanner(readyR)
			if sc.Scan() {
				readyCh <- strings.TrimSpace(sc.Text())
				return
			}
			readyCh <- ""
		}()

		timer := time.NewTimer(readyTimeout)
		defer timer.Stop()
		select {
		case line := <-readyCh:
			if !strings.HasPrefix(line, "READY") {
				_ = cmd.Process.Signal(syscall.SIGTERM)
				select {
				case <-child.exitedCh:
				case <-time.After(3 * time.Second):
					_ = cmd.Process.Kill()
					<-child.exitedCh
				}
				_ = ctlR.Close()
				_ = ackW.Close()
				return nil, fmt.Errorf("worker exited before READY")
			}
			fields := strings.Fields(line)
			if len(fields) >= 3 {
				child.version = fields[2]
			}
			return child, nil
		case <-child.exitedCh:
			_ = ctlR.Close()
			_ = ackW.Close()
			return nil, fmt.Errorf("worker crashed during startup: %w", child.exitErr)
		case <-timer.C:
			_ = cmd.Process.Kill()
			<-child.exitedCh
			_ = ctlR.Close()
			_ = ackW.Close()
			return nil, fmt.Errorf("worker startup timed out after %v", readyTimeout)
		}
	}

	var (
		mu       sync.Mutex
		reloadMu sync.Mutex
		active   *supervisedChild
		draining = map[int]*supervisedChild{}
		stopping atomic.Bool
	)

	type ctlReq struct {
		child      *supervisedChild
		drainSec   int
		backupPath string
	}
	ctlReqCh := make(chan ctlReq, 4)
	activeExitCh := make(chan *supervisedChild, 4)

	watchChild := func(ch *supervisedChild) {
		go func() {
			defer ch.ctlR.Close()
			sc := bufio.NewScanner(ch.ctlR)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if !strings.HasPrefix(line, "RELOAD") {
					continue
				}
				fields := strings.Fields(line)
				dSec := int(drainTimeout.Seconds())
				if len(fields) >= 2 {
					if v, err := strconv.Atoi(fields[1]); err == nil && v >= 1 && v <= 900 {
						dSec = v
					}
				}
				backupPath := ""
				if len(fields) >= 3 {
					cand := strings.TrimSpace(fields[2])
					if filepath.Dir(cand) == filepath.Dir(exePath) {
						backupPath = cand
					}
				}
				ctlReqCh <- ctlReq{child: ch, drainSec: dSec, backupPath: backupPath}
			}
		}()
		go func() {
			<-ch.exitedCh
			_ = ch.ackW.Close()
			mu.Lock()
			delete(draining, ch.pid)
			isActive := active == ch
			mu.Unlock()
			if isActive {
				activeExitCh <- ch
			}
		}()
	}

	performZeroDowntimeReload := func(requester *supervisedChild, drainSec int, backupPath string) {
		reloadMu.Lock()
		defer reloadMu.Unlock()
		if stopping.Load() {
			if requester != nil {
				_, _ = io.WriteString(requester.ackW, "ERR supervisor shutting down\n")
			}
			return
		}
		if drainSec <= 0 {
			drainSec = int(drainTimeout.Seconds())
		}
		newChild, err := spawnWorker(drainSec)
		if err != nil {
			logger.Error("zero-downtime reload failed; keeping existing worker active", "error", err)
			if backupPath != "" {
				if rbErr := updater.RollbackExecutable(backupPath, exePath); rbErr != nil {
					logger.Error("rollback of failed binary failed", "error", rbErr)
				} else {
					logger.Warn("automatically rolled back failed binary", "exe", exePath)
				}
			}
			if requester != nil {
				_, _ = fmt.Fprintf(requester.ackW, "ERR %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
			}
			return
		}
		if backupPath != "" {
			_ = os.Remove(backupPath)
		}

		mu.Lock()
		old := active
		active = newChild
		if old != nil && old != newChild {
			old.draining.Store(true)
			draining[old.pid] = old
		}
		mu.Unlock()

		watchChild(newChild)
		logger.Info("zero-downtime worker promoted", "new_pid", newChild.pid, "version", newChild.version)

		if requester != nil {
			_, _ = fmt.Fprintf(requester.ackW, "OK %d %s\n", newChild.pid, newChild.version)
		}
		if old != nil && old != newChild && old.cmd != nil && old.cmd.Process != nil {
			_ = old.cmd.Process.Signal(syscall.SIGUSR1)
		}
	}

	first, err := spawnWorker(int(drainTimeout.Seconds()))
	if err != nil {
		return err
	}
	mu.Lock()
	active = first
	mu.Unlock()
	watchChild(first)
	logger.Info("enterprise supervisor started", "supervisor_pid", os.Getpid(), "worker_pid", first.pid, "addr", pubTCP.Addr().String())

	sighupCh := make(chan os.Signal, 2)
	signal.Notify(sighupCh, syscall.SIGHUP)
	defer signal.Stop(sighupCh)

	for {
		select {
		case <-ctx.Done():
			stopping.Store(true)
			mu.Lock()
			var all []*supervisedChild
			if active != nil {
				all = append(all, active)
			}
			for _, d := range draining {
				all = append(all, d)
			}
			mu.Unlock()
			for _, ch := range all {
				if ch.cmd != nil && ch.cmd.Process != nil {
					_ = ch.cmd.Process.Signal(syscall.SIGTERM)
				}
			}
			deadline := time.After(15 * time.Second)
			for _, ch := range all {
				select {
				case <-ch.exitedCh:
				case <-deadline:
					if ch.cmd != nil && ch.cmd.Process != nil {
						_ = ch.cmd.Process.Kill()
						<-ch.exitedCh
					}
				}
			}
			return nil
		case <-sighupCh:
			logger.Info("received SIGHUP; triggering zero-downtime reload")
			go performZeroDowntimeReload(nil, int(drainTimeout.Seconds()), "")
		case req := <-ctlReqCh:
			go performZeroDowntimeReload(req.child, req.drainSec, req.backupPath)
		case dead := <-activeExitCh:
			if stopping.Load() || dead.draining.Load() {
				continue
			}
			logger.Warn("active worker exited unexpectedly; respawning on live socket", "dead_pid", dead.pid)
			select {
			case <-ctx.Done():
				continue
			case <-time.After(1 * time.Second):
			}
			respawned, rErr := spawnWorker(int(drainTimeout.Seconds()))
			if rErr != nil {
				return fmt.Errorf("supervisor failed to respawn worker: %w", rErr)
			}
			mu.Lock()
			active = respawned
			mu.Unlock()
			watchChild(respawned)
		}
	}
}
