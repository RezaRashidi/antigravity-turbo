package enterprise

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// ReloadResult reports the outcome of a supervisor-managed zero-downtime worker reload.
type ReloadResult struct {
	NewPID     int    `json:"new_pid,omitempty"`
	NewVersion string `json:"new_version,omitempty"`
	Method     string `json:"method"`
}

// ReloadTriggerFn asks the supervisor to spawn a replacement worker on the inherited listening socket(s),
// verify readiness (rolling back backupPath on failure), and gracefully drain this worker.
type ReloadTriggerFn func(drainTimeout time.Duration, backupPath string) (ReloadResult, error)

// Start binds new Enterprise Hub HTTP(S) listener(s) with fail-closed TLS validation, ALPN h2, and bounded TCP slots.
func (h *Hub) Start(ctx context.Context) error {
	return h.StartWithListeners(ctx, nil, nil)
}

// StartWithListeners starts Enterprise Hub using pre-bound listeners when provided (used for zero-downtime FD handoff)
// or binds fresh listeners from config when pubLn/admLn are nil.
func (h *Hub) StartWithListeners(ctx context.Context, pubLn, admLn net.Listener) error {
	cfg := h.GetConfig()
	if err := ValidateBindSafety(cfg); err != nil {
		return err
	}
	var tlsCfg *tls.Config
	if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			return fmt.Errorf("enterprise.hub load TLS keypair: %w", err)
		}
		tlsCfg = &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
			NextProtos:   []string{"h2", "http/1.1"},
			CurvePreferences: []tls.CurveID{
				tls.X25519, tls.CurveP256,
			},
		}
	}

	h.srvMu.Lock()
	defer h.srvMu.Unlock()

	addr := net.JoinHostPort(cfg.BindIP, fmt.Sprintf("%d", cfg.Port))
	rawLn := pubLn
	if rawLn == nil {
		var err error
		rawLn, err = net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("enterprise.hub listen %s: %w", addr, err)
		}
	}
	ln := newLimitedListener(rawLn, maxPublicTCPConnections)

	// Separate request BaseContext from periodic maintenance context so graceful handoff drain
	// stops background DB maintenance immediately while allowing active SSE streams to finish cleanly.
	reqCtx, reqCancel := context.WithCancel(context.Background())
	bgCtx, bgCancel := context.WithCancel(ctx)
	srv := &http.Server{
		Addr:              addr,
		Handler:           h.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
		TLSConfig:         tlsCfg,
		BaseContext:       func(net.Listener) context.Context { return reqCtx },
	}
	h.publicSrv = srv
	h.publicLn = ln
	h.bgTasksCancel = bgCancel
	h.reqBaseCancel = reqCancel
	g, gCtx := errgroup.WithContext(bgCtx)
	h.bgGroup = g

	g.Go(func() error {
		var sErr error
		if tlsCfg != nil {
			sErr = srv.ServeTLS(ln, "", "")
		} else {
			sErr = srv.Serve(ln)
		}
		if errors.Is(sErr, http.ErrServerClosed) || (h.draining.Load() && errors.Is(sErr, net.ErrClosed)) {
			return nil
		}
		return sErr
	})

	if strings.TrimSpace(cfg.AdminBindIP) != "" && cfg.AdminPort > 0 {
		admAddr := net.JoinHostPort(cfg.AdminBindIP, fmt.Sprintf("%d", cfg.AdminPort))
		rawAdmLn := admLn
		if rawAdmLn == nil {
			var aErr error
			rawAdmLn, aErr = net.Listen("tcp", admAddr)
			if aErr != nil {
				_ = srv.Close()
				bgCancel()
				reqCancel()
				return fmt.Errorf("enterprise.hub admin listen %s: %w", admAddr, aErr)
			}
		}
		limAdmLn := newLimitedListener(rawAdmLn, 128)
		var admTLS *tls.Config
		if tlsCfg != nil {
			admTLS = tlsCfg.Clone()
		}
		admSrv := &http.Server{
			Addr:              admAddr,
			Handler:           h.AdminHandler(),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    32 << 10,
			TLSConfig:         admTLS,
			BaseContext:       func(net.Listener) context.Context { return reqCtx },
		}
		h.adminSrv = admSrv
		h.adminLn = limAdmLn
		g.Go(func() error {
			var sErr error
			if admTLS != nil {
				sErr = admSrv.ServeTLS(limAdmLn, "", "")
			} else {
				sErr = admSrv.Serve(limAdmLn)
			}
			if errors.Is(sErr, http.ErrServerClosed) || (h.draining.Load() && errors.Is(sErr, net.ErrClosed)) {
				return nil
			}
			return sErr
		})
	}

	g.Go(func() error {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-gCtx.Done():
				return nil
			case <-ticker.C:
				now := time.Now().UTC()
				h.rateLimit.PruneExpired()
				h.userRL.PruneExpired()
				h.bearerRL.PruneExpired()
				h.inviteRL.PruneExpired()
				if h.quota != nil {
					h.quota.PruneIdle(now)
				}
				if h.activity != nil {
					h.activity.Prune(now)
				}
				h.prunePending2FA(now)
				c := h.GetConfig()
				_ = h.store.PruneRetention(gCtx, c.LedgerRetentionDays)
				_ = h.store.CheckpointWAL(gCtx)
				if h.isoPool != nil && waitBackgroundRefreshJitter(gCtx, 45000) {
					h.isoPool.RefreshActiveAccountsBackground(gCtx)
				}
			}
		}
	})
	return nil
}

// Wait blocks until all server listeners and background goroutines exit, returning any fatal server error.
func (h *Hub) Wait() error {
	h.srvMu.Lock()
	g := h.bgGroup
	h.srvMu.Unlock()
	if g == nil {
		return nil
	}
	return g.Wait()
}

// Shutdown immediately cancels active SSE streams, drains HTTP listeners, flushes LedgerBatcher, and closes SQLite.
func (h *Hub) Shutdown(ctx context.Context) error {
	return h.drainAndClose(ctx, true, false)
}

// DrainAndClose performs a zero-downtime handoff drain: stops accepting new connections and halts background
// maintenance while allowing in-flight SSE streams to finish naturally until drainCtx expires, then closes SQLite
// without a blocking TRUNCATE checkpoint so the newly promoted worker continues uninterrupted.
func (h *Hub) DrainAndClose(drainCtx context.Context) error {
	return h.drainAndClose(drainCtx, false, true)
}

func (h *Hub) drainAndClose(ctx context.Context, cancelStreamsImmediately, isHandoff bool) error {
	h.draining.Store(true)
	h.srvMu.Lock()
	pub := h.publicSrv
	adm := h.adminSrv
	pubLn := h.publicLn
	admLn := h.adminLn
	bgCancel := h.bgTasksCancel
	reqCancel := h.reqBaseCancel
	g := h.bgGroup
	h.publicSrv = nil
	h.adminSrv = nil
	h.publicLn = nil
	h.adminLn = nil
	h.bgTasksCancel = nil
	h.reqBaseCancel = nil
	h.bgGroup = nil
	h.srvMu.Unlock()

	if bgCancel != nil {
		bgCancel()
	}
	if h.liveHub != nil {
		h.liveHub.CloseAll()
	}
	if cancelStreamsImmediately {
		if h.quota != nil {
			h.quota.CancelAllStreams()
		}
		if reqCancel != nil {
			reqCancel()
		}
	} else if isHandoff {
		// Close this worker's listener FD(s) BEFORE setting http.Server.inShutdown=true so Go's
		// net/http conn.serve() does not drop freshly accepted requests with raw EOF before ServeHTTP.
		if pubLn != nil {
			_ = pubLn.Close()
		}
		if admLn != nil {
			_ = admLn.Close()
		}
		if pub != nil {
			pub.SetKeepAlivesEnabled(false)
		}
		if adm != nil {
			adm.SetKeepAlivesEnabled(false)
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
		}
	}

	var pubErr, admErr error
	if pub != nil {
		pubErr = pub.Shutdown(ctx)
	}
	if adm != nil {
		admErr = adm.Shutdown(ctx)
	}
	// If any long-running stream outlived drainCtx, cancel remaining streams cleanly before closing pools.
	if !cancelStreamsImmediately {
		if pubErr != nil || admErr != nil {
			if h.quota != nil {
				h.quota.CancelAllStreams()
			}
		}
		if reqCancel != nil {
			reqCancel()
		}
	}
	if g != nil {
		_ = g.Wait()
	}
	h.stopConfigPersistence()
	if h.isoPool != nil {
		h.isoPool.Close()
	}
	if h.audit != nil {
		h.audit.Close()
	}
	if h.batcher != nil {
		h.batcher.Close()
	}
	var err error
	if h.store != nil {
		err = h.store.CloseWithOptions(!isHandoff)
		if h.store.keys != nil {
			h.store.keys.Close()
		}
	}
	if h.hubLog != nil {
		_ = h.hubLog.Close()
	}
	return err
}
