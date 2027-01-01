//go:build !windows

package enterprise

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestSupervisorHelperProcess acts as a real child OS worker process during TestZeroDowntimeSupervisorReloadAndSSEDrain.
func TestSupervisorHelperProcess(t *testing.T) {
	if os.Getenv("AGY_ZD_HELPER_WORKER") != "1" {
		return
	}
	if failFlag := strings.TrimSpace(os.Getenv("AGY_ZD_FAIL_MARKER")); failFlag != "" {
		if _, err := os.Stat(failFlag); err == nil {
			// Simulate a broken new binary crashing before READY so Supervisor triggers rollback.
			os.Exit(42)
		}
	}

	pubFD, err := strconv.Atoi(strings.TrimSpace(os.Getenv(envPubFD)))
	if err != nil || pubFD < 3 {
		os.Exit(2)
	}
	pubFile := os.NewFile(uintptr(pubFD), "helper-pub-ln")
	ln, err := net.FileListener(pubFile)
	_ = pubFile.Close()
	if err != nil {
		os.Exit(3)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"pid":%d}`, os.Getpid())
	})
	mux.HandleFunc("/slow-sse", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		for i := 1; i <= 6; i++ {
			select {
			case <-r.Context().Done():
				return
			default:
			}
			_, _ = fmt.Fprintf(w, "data: chunk-%d-pid-%d\n\n", i, os.Getpid())
			if fl != nil {
				fl.Flush()
			}
			time.Sleep(120 * time.Millisecond)
		}
	})

	reqCtx, reqCancel := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler:     mux,
		BaseContext: func(net.Listener) context.Context { return reqCtx },
	}
	go func() { _ = srv.Serve(ln) }()

	if readyFD, rErr := strconv.Atoi(strings.TrimSpace(os.Getenv(envReadyFD))); rErr == nil && readyFD >= 3 {
		rw := os.NewFile(uintptr(readyFD), "helper-ready")
		_, _ = fmt.Fprintf(rw, "READY %d 4.1.99-test\n", os.Getpid())
		_ = rw.Close()
	}

	drainCh := make(chan os.Signal, 2)
	termCh := make(chan os.Signal, 2)
	signal.Notify(drainCh, syscall.SIGUSR1)
	signal.Notify(termCh, syscall.SIGTERM, syscall.SIGINT)

	select {
	case <-drainCh:
		// Listener-first close avoids Go net/http Shutdown() StateNew EOF race before waiting for SSE drain.
		_ = ln.Close()
		srv.SetKeepAlivesEnabled(false)
		time.Sleep(150 * time.Millisecond)
		dCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = srv.Shutdown(dCtx)
		cancel()
		reqCancel()
	case <-termCh:
		reqCancel()
		sCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(sCtx)
		cancel()
	}
	os.Exit(0)
}

func TestZeroDowntimeSupervisorReloadAndSSEDrain(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpLn := rawLn.(*net.TCPListener)
	defer tcpLn.Close()
	addr := tcpLn.Addr().String()

	failMarker := filepath.Join(t.TempDir(), "crash_next_worker")

	supCtx, supCancel := context.WithCancel(context.Background())
	supDone := make(chan error, 1)
	go func() {
		supDone <- RunSupervisor(supCtx, SupervisorOptions{
			WorkerExe:    exe,
			WorkerArgs:   []string{"-test.run=^TestSupervisorHelperProcess$"},
			WorkerEnv:    []string{"AGY_ZD_HELPER_WORKER=1", "AGY_ZD_FAIL_MARKER=" + failMarker},
			PubListener:  tcpLn,
			ReadyTimeout: 5 * time.Second,
			DrainTimeout: 5 * time.Second,
		})
	}()
	defer func() {
		supCancel()
		select {
		case <-supDone:
		case <-time.After(6 * time.Second):
			t.Error("supervisor did not exit cleanly after context cancel")
		}
	}()

	cli := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}

	getPID := func() (int, error) {
		resp, err := cli.Get("http://" + addr + "/ping")
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		var out struct {
			PID int `json:"pid"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return 0, err
		}
		return out.PID, nil
	}

	// Wait until Worker 1 is serving.
	var pid1 int
	for i := 0; i < 60; i++ {
		if p, err := getPID(); err == nil && p > 0 {
			pid1 = p
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid1 == 0 {
		t.Fatal("Worker 1 failed to start serving")
	}

	// 1. Open a slow 6-chunk SSE stream (~720ms) on Worker 1 BEFORE triggering SIGHUP reload.
	sseDone := make(chan []string, 1)
	sseErrCh := make(chan error, 1)
	sseStarted := make(chan struct{})
	go func() {
		sCli := &http.Client{Timeout: 8 * time.Second}
		resp, err := sCli.Get("http://" + addr + "/slow-sse")
		if err != nil {
			sseErrCh <- err
			return
		}
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		var chunks []string
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "data:") {
				chunks = append(chunks, line)
				if len(chunks) == 1 {
					close(sseStarted)
				}
			}
		}
		if err := sc.Err(); err != nil {
			sseErrCh <- err
			return
		}
		sseDone <- chunks
	}()

	select {
	case <-sseStarted:
	case err := <-sseErrCh:
		t.Fatalf("SSE stream failed to start: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for first SSE chunk")
	}

	// 2. Continuously hammer /ping with concurrent requests across the SIGHUP zero-downtime reload!
	var failedReqs atomic.Int64
	var okReqs atomic.Int64
	var sawNewPID atomic.Int64
	var firstFailMu sync.Mutex
	var firstFailErr error
	stopHammer := make(chan struct{})
	var hammerWG sync.WaitGroup
	for g := 0; g < 4; g++ {
		hammerWG.Add(1)
		go func() {
			defer hammerWG.Done()
			for {
				select {
				case <-stopHammer:
					return
				default:
					p, err := getPID()
					if err != nil {
						failedReqs.Add(1)
						firstFailMu.Lock()
						if firstFailErr == nil {
							firstFailErr = err
						}
						firstFailMu.Unlock()
					} else {
						okReqs.Add(1)
						if p != pid1 {
							sawNewPID.Store(int64(p))
						}
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		}()
	}

	// Trigger zero-downtime reload via SIGHUP!
	_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)

	// Wait until new worker PID is serving traffic.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && sawNewPID.Load() == 0 {
		time.Sleep(30 * time.Millisecond)
	}
	close(stopHammer)
	hammerWG.Wait()

	pid2 := int(sawNewPID.Load())
	if pid2 == 0 || pid2 == pid1 {
		t.Fatalf("expected traffic to switch to a new worker PID (pid1=%d, pid2=%d)", pid1, pid2)
	}
	if failed := failedReqs.Load(); failed != 0 {
		t.Fatalf("ZERO-DOWNTIME VIOLATION: %d HTTP requests failed during reload (ok=%d, firstErr=%v)", failed, okReqs.Load(), firstFailErr)
	}
	if okReqs.Load() < 10 {
		t.Fatalf("expected >=10 live HTTP requests during reload, got %d", okReqs.Load())
	}

	// 3. Verify the in-flight SSE stream started on Worker 1 completed ALL 6 chunks cleanly without interruption!
	select {
	case err := <-sseErrCh:
		t.Fatalf("in-flight SSE stream interrupted during reload: %v", err)
	case chunks := <-sseDone:
		if len(chunks) != 6 {
			t.Fatalf("expected all 6 SSE chunks to finish during graceful drain, got %d (%v)", len(chunks), chunks)
		}
		if !strings.Contains(chunks[0], fmt.Sprintf("pid-%d", pid1)) || !strings.Contains(chunks[5], fmt.Sprintf("pid-%d", pid1)) {
			t.Fatalf("expected SSE stream to drain cleanly on Worker 1 (pid=%d), got %v", pid1, chunks)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Worker 1 SSE stream to drain")
	}

	// 4. Verify fail-closed resilience: if next worker crashes before READY, Worker 2 stays live with 0 errors!
	if err := os.WriteFile(failMarker, []byte("crash"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
	time.Sleep(400 * time.Millisecond)
	stillPID, err := getPID()
	if err != nil || stillPID != pid2 {
		t.Fatalf("expected Worker 2 (pid=%d) to stay active after failed reload candidate, got pid=%d err=%v", pid2, stillPID, err)
	}
}
