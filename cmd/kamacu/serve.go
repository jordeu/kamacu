package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/subcommands"

	"kamacu/internal/api"
	"kamacu/internal/artifact"
	"kamacu/internal/audio"
	"kamacu/internal/codex"
	"kamacu/internal/diagnostics"
	"kamacu/internal/github"
	"kamacu/internal/inbox"
	"kamacu/internal/inboxagent"
	"kamacu/internal/integration"
	kamacumcp "kamacu/internal/mcp"
	"kamacu/internal/monitor"
	"kamacu/internal/notifications"
	"kamacu/internal/opencode"
	"kamacu/internal/presence"
	"kamacu/internal/projectcontext"
	"kamacu/internal/quota"
	"kamacu/internal/reaper"
	"kamacu/internal/session"
	"kamacu/internal/settings"
	"kamacu/internal/store"
	"kamacu/internal/telegram"
	"kamacu/internal/tmux"
	"kamacu/internal/update"
	"kamacu/internal/worktree"
	"kamacu/internal/ws"
	"kamacu/web"
)

// serveCmd hosts today's main() body — the entire HTTP server bootstrap
// moved verbatim from the pre-Phase-06 cmd/kamacu/main.go. main.go is now
// a thin dispatcher; this Command is the explicit `kamacu serve` subcommand
// (D-01..D-05).
type serveCmd struct {
	supervisor          *os.File
	debug               bool
	addr                string
	db                  string
	claudeBin           string
	devOrigins          []string
	allowedHosts        []string
	tvDiscovery         string
	insecureAllowRemote bool
	noIntegrationSync   bool
}

func (serveCmd) Name() string { return "serve" }

func (serveCmd) Synopsis() string {
	return "run the Kamacu HTTP server (today's default behavior)"
}

func (serveCmd) Usage() string {
	return `kamacu serve [--debug] [--addr A] [--db D] [--claude-bin B] [--dev-origin H] [--allowed-host H] [--tv-discovery[=https://host:port]] [--insecure-allow-remote] [--no-integration-sync]
`
}

func (c *serveCmd) SetFlags(f *flag.FlagSet) {
	f.BoolVar(&c.debug, "debug", false, "enable debug logs and save full LLM prompts/responses under ~/.kamacu/llm")
	f.BoolVar(&c.noIntegrationSync, "no-integration-sync", false, "skip startup updates to user-level agent integrations (for disposable servers)")
	f.StringVar(&c.addr, "addr", "127.0.0.1:7333", "listen address (localhost-only by design)")
	f.StringVar(&c.db, "db", "~/.kamacu/kamacu.db", "path to SQLite database file")
	f.StringVar(&c.claudeBin, "claude-bin", "", "path to the claude binary (default: resolve \"claude\" on PATH at spawn time)")
	f.Func("dev-origin", "additional allowed Origin host:port for the Vite dev server (repeatable, e.g. localhost:5173)", func(v string) error {
		c.devOrigins = append(c.devOrigins, v)
		return nil
	})
	f.Func("allowed-host", "trusted proxy hostname, without scheme or port (repeatable; NO authentication — only use behind a proxy that restricts access, e.g. tailnet-only Tailscale Serve or Cloudflare Access; never a public URL)", func(v string) error {
		host, err := validateAllowedHost(v)
		if err != nil {
			return err
		}
		c.allowedHosts = append(c.allowedHosts, host)
		return nil
	})
	f.BoolFunc("tv-discovery", "announce the private HTTPS address on the LAN for Kamacu TV (defaults to the single --allowed-host on port 443, or use --tv-discovery=https://host:port)", func(value string) error {
		if value == "" {
			return fmt.Errorf("specify --tv-discovery or --tv-discovery=https://host:port")
		}
		c.tvDiscovery = value
		return nil
	})
	f.BoolVar(&c.insecureAllowRemote, "insecure-allow-remote", false, "opt-in: allow binding --addr to a non-loopback address (NO AUTH — anyone who can reach the address gets a shell)")
}

func (c *serveCmd) Execute(ctx context.Context, _ *flag.FlagSet, _ ...any) subcommands.ExitStatus {
	discovery, err := c.discoveryTarget()
	if err != nil {
		slog.Error("invalid --tv-discovery", "error", err)
		return subcommands.ExitUsageError
	}
	// Validate before the supervisor binds. Invalid addresses go through the
	// normal startup diagnostics below, without opening a socket.
	var bindErr error
	if !c.insecureAllowRemote {
		bindErr = ensureLoopback(c.addr)
	}
	if bindErr == nil && c.supervisor == nil && update.Enabled(version) && flag.Arg(0) == c.Name() {
		return supervise(ctx, c.addr, flag.Args()[1:])
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	logDir, err := settings.ExpandHome("~/.kamacu")
	if err != nil {
		slog.Error("resolving log directory", "error", err)
		return subcommands.ExitFailure
	}
	closeLogs, err := diagnostics.Configure(logDir, c.debug)
	if err != nil {
		slog.Error("initializing logs", "error", err)
		return subcommands.ExitFailure
	}
	defer closeLogs()
	slog.Info("server starting", "version", version, "debug", c.debug, "log_dir", logDir)

	if bindErr != nil {
		slog.Error("refusing to start", "error", bindErr)
		return subcommands.ExitFailure
	}
	if c.insecureAllowRemote {
		// SAFE BY DEFAULT is the headline invariant; this is the one loud,
		// unmistakable line announcing the user opted out of it.
		slog.Warn("SECURITY: kamacu is listening with NO authentication via --insecure-allow-remote — anyone who can reach this address gets a shell on this host", "addr", c.addr)
	}

	var listener net.Listener
	if c.supervisor != nil {
		listener, err = inheritedListener()
		if err != nil {
			slog.Error("inheriting server listener", "error", err)
			return subcommands.ExitFailure
		}
		defer listener.Close()
		if !c.insecureAllowRemote {
			if err := ensureLoopback(listener.Addr().String()); err != nil {
				slog.Error("refusing inherited listener", "error", err)
				return subcommands.ExitFailure
			}
		}
		// Local hooks and WebSocket origins need the OS-assigned port.
		if host, port, _ := net.SplitHostPort(c.addr); port == "0" {
			_, actualPort, _ := net.SplitHostPort(listener.Addr().String())
			c.addr = net.JoinHostPort(host, actualPort)
		}
	}

	if warning := checkGitVersion(ctx); warning != "" {
		slog.Warn(warning)
	}

	dbPath, err := settings.ExpandHome(c.db)
	if err != nil {
		slog.Error("resolving db path", "path", c.db, "error", err)
		return subcommands.ExitFailure
	}

	var transcripts *diagnostics.Recorder
	if c.debug {
		transcripts, err = diagnostics.NewRecorder(logDir)
		if err != nil {
			slog.Error("initializing LLM transcripts", "error", err)
			return subcommands.ExitFailure
		}
		defer transcripts.Close()
	}
	slog.Debug("startup configuration", "addr", c.addr, "db", dbPath, "integration_sync", !c.noIntegrationSync)

	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		slog.Error("creating db directory", "dir", filepath.Dir(dbPath), "error", err)
		return subcommands.ExitFailure
	}

	db, err := store.Open(dbPath)
	if err != nil {
		slog.Error("opening database", "path", dbPath, "error", err)
		return subcommands.ExitFailure
	}
	defer db.Close()
	mgr := session.NewManager()
	if err := mgr.EnablePersistence(dbPath); err != nil {
		slog.Error("initializing session workers", "error", err)
		return subcommands.ExitFailure
	}
	defer mgr.DetachWorkers()
	poolCtx, cancelPool := context.WithCancel(ctx)
	defer cancelPool()
	go store.ObservePool(poolCtx, db)

	if err := store.Migrate(db); err != nil {
		slog.Error("running migrations", "error", err)
		return subcommands.ExitFailure
	}

	// One-shot idempotent icon backfill (D-08): migration 00009 adds icon_letters
	// + icon_color (NOT NULL DEFAULT ''); this fills every pre-existing blank row
	// with derived letters + a palette color, reusing the SAME helpers the create
	// paths use. Ordering is load-bearing — it MUST run after Migrate (the columns
	// must exist). Cheap no-op on later boots once all rows are filled.
	if err := api.BackfillProjectIcons(db); err != nil {
		slog.Error("backfilling project icons", "error", err)
		return subcommands.ExitFailure
	}

	// One-shot idempotent workspace guard (WSDATA-02 / D-07): guarantee a default
	// Personal workspace row always exists, mirroring BackfillProjectIcons. Ordering
	// is load-bearing — it MUST run after store.Migrate (the workspaces table must
	// exist) and sits after the icon backfill to keep the startup one-shots together.
	// Cheap no-op on healthy boots; re-creates Personal only if the default is gone.
	if err := api.BackfillWorkspaces(db); err != nil {
		slog.Error("backfilling workspaces", "error", err)
		return subcommands.ExitFailure
	}

	// One-shot idempotent agent guard (M001 AGENTDATA): guarantee a default
	// Claude Code agent row always exists, mirroring BackfillWorkspaces. Ordering
	// is load-bearing -- it MUST run after store.Migrate (the agents table must
	// exist) and sits after the workspace backfill to keep the startup one-shots
	// together. Cheap no-op on healthy boots; re-creates the claude seed only if
	// the default is gone.
	if err := api.BackfillAgents(db); err != nil {
		slog.Error("backfilling agents", "error", err)
		return subcommands.ExitFailure
	}
	// M002 (opencode built-in agent engine): guarantee a second non-deletable
	// system agent row for opencode exists (engine='opencode', is_system=1,
	// is_default=0). Mirrors BackfillAgents; migration 00015 normally creates it,
	// so this is a cheap no-op on healthy boots and a safety net on recovery.
	if err := api.BackfillOpenCodeAgent(db); err != nil {
		slog.Error("backfilling opencode agent", "error", err)
		return subcommands.ExitFailure
	}
	// Codex built-in agent engine: guarantee the third non-deletable system
	// agent row for codex exists (engine='codex', is_system=1, is_default=0).
	// Mirrors BackfillOpenCodeAgent; migration 00019 normally creates it, so
	// this is a cheap no-op on healthy boots and a safety net on recovery.
	if err := api.BackfillCodexAgent(db); err != nil {
		slog.Error("backfilling codex agent", "error", err)
		return subcommands.ExitFailure
	}
	if err := api.BackfillPiAgent(db); err != nil {
		slog.Error("backfilling Pi agent", "error", err)
		return subcommands.ExitFailure
	}

	// v1.13 (GDATA-01): one-shot idempotent global_task guard. Migration 00017
	// seeds the singleton, but a migration runs exactly once -- a hand-deleted
	// row would stay missing forever while every later v1.13 phase reads it
	// unconditionally. BackfillGlobalTask re-arms id=1 on every boot, seeded
	// from the is_default agent. Ordering is load-bearing: it MUST run after
	// BackfillAgents/BackfillOpenCodeAgent -- the seed reads the default agent,
	// so wiring it before BackfillAgents would garble boot on an agents-wiped
	// install (13-RESEARCH Pitfall 6).
	if err := api.BackfillGlobalTask(db); err != nil {
		slog.Error("backfilling global task", "error", err)
		return subcommands.ExitFailure
	}

	// Kamacu-managed tmux config (D-79 status off, D-80 mouse on), regenerated
	// at every start in the data dir next to the DB — a stable path that survives
	// reboots, so a tmux server started by a previous Kamacu run still references
	// an existing file (research Open Q2).
	tmuxConf := filepath.Join(filepath.Dir(dbPath), "kamacu-tmux.conf")
	if err := tmux.WriteConfig(tmuxConf); err != nil {
		slog.Error("writing tmux config", "path", tmuxConf, "error", err)
		return subcommands.ExitFailure
	}

	// Per-instance token for optional artifact/MCP APIs. The legacy environment
	// variable names remain compatible; status hooks are not registered.
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		slog.Error("generating hook token", "error", err)
		return subcommands.ExitFailure
	}
	hookToken := hex.EncodeToString(tokenBytes)

	originPatterns := c.originPatterns()

	// D-23: worktrees live centrally outside every repo tree. Since Phase 6
	// placement is settings-driven per creation (worktree_base, WT-01) —
	// provisionWorktree reads the setting at use, so this root is only the
	// legacy Service field; the creation path no longer consults it.
	wtRoot, err := settings.ExpandHome("~/.kamacu/worktrees")
	if err != nil {
		slog.Error("resolving worktree root", "error", err)
		return subcommands.ExitFailure
	}
	wtSvc := worktree.NewService(wtRoot)

	folders, err := projectcontext.New(logDir, dbPath)
	if err == nil {
		err = folders.Recover(ctx, db)
	}
	if err == nil {
		err = folders.PrepareExisting(ctx, db)
	}
	if err == nil {
		err = folders.Backfill(ctx, db)
	}
	if err != nil {
		slog.Error("initialize project context folders", "error", err)
		return subcommands.ExitFailure
	}
	integrationManager, integrationErr := integration.Default()
	audioService := audio.New(mgr, originPatterns)
	defer audioService.Close()
	mgr.SetAgentConfig(session.AgentConfig{
		ALSAConfig:      audioService.ALSAConfig(),
		CodexMCPEnvArgs: codex.FeedbackEnvironmentArgs,
		PiMCPEnabled: func() (bool, error) {
			if integrationManager == nil {
				return false, nil
			}
			return integrationManager.Enabled("pi")
		},
		ProjectContext: func(id int64, engine string) (string, error) {
			if integrationManager == nil || engine == "custom" {
				return "", nil
			}
			enabled, err := integrationManager.Enabled(engine)
			if err != nil || !enabled {
				return "", err
			}
			if id == 0 {
				return folders.PrepareAssistant(ctx, db)
			}
			return folders.PrepareTask(ctx, db, id)
		},
		// Optional MCP tools run on the server host. hookBaseURL
		// normalizes a wildcard --addr host (0.0.0.0 / :: / empty) to
		// 127.0.0.1:<port> so local tools never target a wildcard/remote
		// address; a specific IP (loopback or, under --insecure-allow-remote,
		// a non-loopback IP) is left as-is.
		BaseURL:   hookBaseURL(c.addr),
		Token:     hookToken,
		ClaudeBin: c.claudeBin,
	})
	tmuxClient := tmux.Client{Socket: tmux.DefaultSocket, ConfPath: tmuxConf}
	mgr.SetTmuxClient(tmuxClient)
	if err := api.RecoverSessions(db, mgr); err != nil {
		slog.Error("recovering terminals", "error", err)
		return subcommands.ExitFailure
	}

	mux := http.NewServeMux()
	// User-presence tracker (get_user_activity / MCP): UI beacons feed it,
	// the WS input seam reports browser-typed stdin, the token-gated
	// snapshot serves the MCP bridge. Ephemeral + in-memory by design.
	presenceTracker := presence.NewTracker()
	artifactService, err := artifact.New(db, dbPath+".artifacts")
	if err != nil {
		slog.Error("initializing artifacts", "error", err)
		return subcommands.ExitFailure
	}
	collectArtifacts := func() {
		if err := artifactService.Sweep(context.Background()); err != nil {
			slog.Warn("collecting artifacts", "error", err)
		}
	}
	collectArtifacts()
	artifactCtx, cancelArtifacts := context.WithCancel(ctx)
	defer cancelArtifacts()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-artifactCtx.Done():
				return
			case <-ticker.C:
				collectArtifacts()
			}
		}
	}()
	api.ArtifactRoutes(mux, artifactService, hookToken)
	api.RoutesWithProjectContext(mux, db, wtSvc, mgr, tmuxClient, folders, collectArtifacts)
	api.SessionRoutes(mux, mgr, db, tmuxClient, ctx)
	api.AssistantVoiceRoutes(mux, mgr, db, audioService.VoiceRoute)
	api.WorktreeRoutes(mux, db, wtSvc, mgr, tmuxClient)
	api.DiffRoutes(mux, db, wtSvc, mgr)
	api.AgentRoutes(mux, mgr, db)
	inboxService := inbox.New(db, inboxSessionLookup(mgr))
	api.ConfigureInboxTaskMoves(inboxService, db, wtSvc, folders)
	inboxService.UseTerminalMonitoring()
	if err := inboxService.RecoverDeliveries(ctx); err != nil {
		slog.Error("recovering inbox delivery", "error", err)
		return subcommands.ExitFailure
	}
	if err := inboxService.RecoverPublications(ctx); err != nil {
		slog.Error("recovering inbox publications", "error", err)
		return subcommands.ExitFailure
	}
	defer inboxService.Close()
	api.PresenceRoutes(mux, presenceTracker, hookToken, func(id string) {
		if err := inboxService.HideObserved(ctx, id, true); err != nil {
			slog.Warn("hide viewed inbox messages", "error", err)
		}
	})
	api.FrontendRoutes(mux, db, mgr, hookToken, originPatterns)
	monitorMetrics := &monitor.Metrics{}
	classifier := monitor.Backend{Metrics: monitorMetrics, Transcripts: transcripts}
	api.MonitorRoutes(mux, db, classifier, monitorMetrics)
	notificationMCP, err := kamacumcp.NewNotificationClient(ctx, hookBaseURL(c.addr), hookToken)
	if err != nil {
		slog.Error("initializing notification MCP", "error", err)
		return subcommands.ExitFailure
	}
	defer notificationMCP.Close()
	notificationMetrics := &monitor.Metrics{}
	notificationBackend := monitor.Backend{Metrics: notificationMetrics, Transcripts: transcripts}
	notificationService := notifications.New(db, inboxService, notificationBackend, notificationMCP)
	notificationService.Metrics = notificationMetrics
	api.ConfigureNotificationActions(notificationService, db, mgr, wtSvc, folders)
	notificationService.TaskSession = func(taskID int64) string {
		for _, info := range mgr.ListByTask(taskID) {
			if info.Kind == session.KindAgent && info.Status == session.StatusRunning && !info.StopRequested {
				return info.ID
			}
		}
		return ""
	}
	notificationService.TaskHasSession = func(taskID int64) bool {
		for _, info := range mgr.ListByTask(taskID) {
			if info.Kind == session.KindAgent && info.Status == session.StatusRunning && !info.StopRequested {
				return true
			}
		}
		return false
	}
	notificationService.SessionTask = func(id string) (int64, bool) {
		sess, ok := mgr.Get(id)
		if !ok {
			return 0, false
		}
		info := sess.Info()
		return info.TaskID, info.Kind == session.KindAgent && info.Status == session.StatusRunning && !info.StopRequested
	}
	if err := notificationService.Recover(ctx); err != nil {
		slog.Error("recovering notifications", "error", err)
		return subcommands.ExitFailure
	}
	api.NotificationRoutes(mux, notificationService)

	mgr.SetAgentReady(func(taskID int64) error { _, err := monitor.Resolve(ctx, db, taskID); return err })
	terminalMonitor := monitor.New(db, mgr, inboxService, presenceTracker, classifier)
	inboxResponder := api.InboxTerminalRoutes(mux, inboxService, hookToken, mgr, func(id string) {
		if sess, ok := mgr.Get(id); ok {
			go sess.Stop()
		}
	})
	inboxMetrics := &monitor.Metrics{}
	inboxAgent := &inboxagent.Service{DB: db, Inbox: inboxService, Model: monitor.Backend{Metrics: inboxMetrics, Transcripts: transcripts}, Metrics: inboxMetrics, Respond: inboxResponder, Evidence: notificationService.InboxEvidence}
	inboxService.SetBeforePublish(inboxAgent.Process)
	inboxService.SetSnoozeReviewer(inboxAgent.ReviewSnooze)
	if err := inboxService.Reconcile(ctx); err != nil {
		slog.Error("recovering inbox", "error", err)
		return subcommands.ExitFailure
	}
	telegramService := telegram.New(ctx, db, inboxService, inboxResponder, dbPath+".telegram-token")
	api.TelegramRoutes(mux, telegramService)
	go inboxService.Run(ctx)
	go terminalMonitor.Run(ctx)
	api.InboxAgentRoutes(mux, inboxAgent)
	if integrationErr != nil {
		slog.Warn("agent integration unavailable", "error", integrationErr)
	} else {
		if !c.noIntegrationSync {
			for _, retire := range []func() error{codex.RetireHookConfig, opencode.RetirePlugin} {
				if err := retire(); err != nil {
					slog.Warn("retire status hook", "error", err)
				}
			}
			if err := integrationManager.Sync(ctx); err != nil {
				slog.Warn("agent integration needs attention", "error", err)
			}
		}
		api.IntegrationRoutes(mux, integrationManager)
	}

	quotaSvc := quota.New(quota.Config{ClaudeBin: c.claudeBin, DB: db})
	quotaCtx, cancelQuota := context.WithCancel(ctx)
	quotaDone := make(chan struct{})
	go func() { defer close(quotaDone); quotaSvc.Run(quotaCtx) }()
	defer func() { cancelQuota(); <-quotaDone }()
	api.UsageRoutes(mux, quotaSvc)
	ghSvc := github.New(github.Config{})
	api.PullRequestRoutes(mux, db, ghSvc, wtSvc, folders)
	api.ActivityRoutes(mux, db, ghSvc)
	// Worktree-cleanup panel (WTREE-01..04): the 3rd caller of CleanupWorktreeGated.
	// ghSvc is the SAME *github.Service the reaper + PR routes use (PRStateGetter) —
	// no new construction; it drives PR merged/closed eligibility + display and
	// degrades cleanly when gh is absent.
	api.WorktreeCleanupRoutes(mux, db, wtSvc, mgr, tmuxClient, ghSvc)
	// v1.13 (GCONF-01..04): the global Scratchpad config surface —
	// GET/PUT /api/global (folder/managed-clone root, default agent, and
	// the live-session 409 gate on root change/clear). No wt dependency:
	// no worktrees exist for the global scope.
	api.GlobalRoutes(mux, db, mgr, tmuxClient)
	mux.Handle("GET /api/sessions/{id}/ws", ws.NewHandler(mgr, originPatterns, c.insecureAllowRemote, presenceTracker))
	audioService.Register(mux)
	restart := make(chan struct{})
	updates := update.New(version, func(replacement update.Replacement) error {
		if err := json.NewEncoder(c.supervisor).Encode(replacement); err != nil {
			return err
		}
		close(restart)
		return nil
	})
	api.UpdateRoutes(ctx, mux, updates)
	mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "version": version})
	})

	// SPA fallback: serve the embedded Vite build; deep links get index.html,
	// unknown /api/* paths 404 and never serve HTML.
	dist, _ := fs.Sub(web.DistFS, "dist")
	fileServer := http.FileServerFS(dist)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p != "" {
			if f, err := dist.Open(p); err == nil {
				f.Close()
				fileServer.ServeHTTP(w, r) // hashed asset → cacheable
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFileFS(w, r, dist, "index.html") // deep links → SPA
	})

	// Startup orphan sweep (D-93): reconcile task-deletes / worktree-removes
	// that happened while Kamacu was down. Synchronous and ONCE — block until
	// done so the server starts in a clean state (NOT periodic: tmux sessions
	// only become orphaned through paths Kamacu already controls, D-99).
	sweepOrphanTmux(context.Background(), db, tmuxClient)

	// Each sweep expires Done sessions, reclaims idle Done worktrees
	// independently of the session timeout, then checks merged/closed PRs.
	// Only PR reconciliation can delete a task row.
	go api.RunTaskSnoozer(ctx, db)
	go reaper.NewWithPR(db, mgr, wtSvc, tmuxClient, ghSvc, folders).Run(ctx)
	slog.Info("reaper started for Done sessions, worktrees and PR reviews")

	// hostCheck (DNS-rebinding defense) wraps the mux by default; the opt-in
	// --insecure-allow-remote path serves the mux directly so non-loopback
	// Host headers are accepted.
	// A surviving agent's MCP bridge still holds its launch credential.
	// Keep the regular per-server token checks for all other requests.
	agentTools := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mgr.AcceptWorkerToken(r.Header.Get("X-Kamacu-Token")) {
			r.Header.Set("X-Kamacu-Token", hookToken)
		}
		mux.ServeHTTP(w, r)
	})
	guarded := api.BrowserOriginGuard(agentTools, originPatterns, c.allowedHosts)
	var handler http.Handler = hostCheck(guarded, c.allowedHosts)
	if c.insecureAllowRemote {
		handler = guarded
	}
	handler = debugRequests(handler)
	if listener == nil {
		listener, err = net.Listen("tcp", c.addr)
		if err != nil {
			slog.Error("server stopped", "error", err)
			return subcommands.ExitFailure
		}
		defer listener.Close()
	}
	telegramService.Start()
	defer telegramService.Close()
	// Recovered actions use local HTTP tools. Bind the listener before their
	// worker starts so startup cannot turn a safe queued action into a failure.
	actionCtx, cancelActions := context.WithCancel(ctx)
	actionDone := make(chan struct{})
	go func() { defer close(actionDone); notificationService.Run(actionCtx) }()
	defer func() { cancelActions(); <-actionDone }()
	slog.Info("kamacu listening", "url", "http://"+listener.Addr().String())
	if c.supervisor != nil {
		if err := json.NewEncoder(c.supervisor).Encode(version); err != nil {
			slog.Error("notifying supervisor", "error", err)
			return subcommands.ExitFailure
		}
	}
	server := &http.Server{Handler: handler, BaseContext: func(net.Listener) context.Context { return ctx }}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	if discovery != nil {
		advertiser, err := discovery.announce()
		if err != nil {
			slog.Warn("Kamacu TV discovery unavailable", "error", err)
		} else {
			defer advertiser.Shutdown()
			slog.Info("Kamacu TV discovery enabled", "host", discovery.host, "port", discovery.port)
		}
	}
	select {
	case err := <-stopped:
		slog.Error("server stopped", "error", err)
		return subcommands.ExitFailure
	case <-restart:
		slog.Info("restarting Kamacu for update")
		cancel() // stop background work and long-lived event streams
		drain, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := server.Shutdown(drain); err != nil {
			slog.Warn("draining requests for update", "error", err)
			_ = server.Close()
		}
		return subcommands.ExitSuccess
	}
}

func inboxSessionLookup(mgr *session.Manager) inbox.Lookup {
	return func(id string) inbox.Session {
		sess, ok := mgr.Get(id)
		if !ok {
			return inbox.Session{}
		}
		info := sess.Info()
		obs := sess.Observation()
		return inbox.Session{Revision: obs.Revision, Input: obs.Input, TaskID: info.TaskID, Global: info.Global, Assistant: info.Assistant, Live: info.Kind == session.KindAgent && info.Status == session.StatusRunning && !info.StopRequested, Done: sess.Done()}
	}
}

// sweepOrphanTmux kills any live kamacu-* tmux session on the dedicated socket
// whose name has no matching tmux_sessions row OR whose task no longer exists
// (D-93). It reconciles deletes/removes that happened while Kamacu was down —
// the kill-before-remove paths in worktrees.go/tasks.go cover the online case,
// and this covers the offline case. Best-effort throughout: a missing/broken
// tmux binary is a no-op (nothing to sweep), and a kill failure is warn-only.
// The branch is never touched (D-34) and worktrees are never removed here
// (D-87) — this kills orphaned shells only.
func sweepOrphanTmux(parent context.Context, db *sql.DB, tmuxClient tmux.Client) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()

	names, err := tmuxClient.ListSessions(ctx)
	if err != nil {
		// tmux missing/broken — nothing to sweep (degrade, don't break).
		slog.Warn("orphan sweep: listing tmux sessions", "error", err)
		return
	}
	if len(names) == 0 {
		return // no server running -> no sessions
	}

	// Known = a tmux_sessions row whose task STILL exists, OR any global-scoped
	// row (task-less by design — GDATA-03). The task subquery drops rows whose
	// task was deleted while down, so those sessions get swept too; globals are
	// known WITHOUT a task JOIN and must never be swept.
	known := make(map[string]bool)
	rows, err := db.QueryContext(ctx,
		`SELECT name FROM tmux_sessions WHERE scope = 'global' OR task_id IN (SELECT id FROM tasks)`)
	if err != nil {
		slog.Warn("orphan sweep: loading known tmux sessions", "error", err)
		return // can't tell orphan from live -> never kill blindly (Pitfall 6)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			slog.Warn("orphan sweep: scanning known name", "error", err)
			continue
		}
		known[name] = true
	}
	if err := rows.Err(); err != nil {
		slog.Warn("orphan sweep: iterating known names", "error", err)
		return
	}
	rows.Close()

	for _, name := range names {
		// Never touch a session Kamacu did not create (belt-and-braces — the
		// dedicated socket should only ever hold kamacu-* sessions).
		if !strings.HasPrefix(name, "kamacu-") {
			continue
		}
		if known[name] {
			continue
		}
		if err := tmuxClient.KillSession(ctx, name); err != nil {
			slog.Warn("orphan sweep: killing orphan tmux session", "name", name, "error", err)
			continue
		}
		slog.Info("swept orphan tmux session", "name", name)
	}
}

// ensureLoopback rejects any listen address that is not loopback (D-21).
// Empty host (":7333" = all interfaces) is refused, and non-"localhost"
// hostnames are refused outright — never resolved — so /etc/hosts games
// cannot widen the bind.
func ensureLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid --addr %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("--addr %q is not a loopback address; kamacu serves a shell and must stay local", addr)
	}
	return nil
}

// hookBaseURL builds the agent-status hook base URL from the listen addr.
// Claude Code hooks curl this URL and ALWAYS run on the server host, so a
// wildcard bind must resolve to loopback: when the host portion is a wildcard
// — empty (":7333"), "0.0.0.0", or "::"/"[::]" — it substitutes "127.0.0.1"
// while preserving the port (the server also listens on loopback when bound to
// a wildcard). A SPECIFIC host (a loopback IP, a hostname, or — under
// --insecure-allow-remote — a reachable non-loopback IP) is left unchanged. On
// a SplitHostPort parse error it falls back to "http://" + addr (the prior
// behavior).
func hookBaseURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		return "http://127.0.0.1:" + port
	default:
		return "http://" + addr
	}
}

// validateAllowedHost accepts only literal DNS hostnames or IPv4 addresses.
// In particular, no URL components or websocket pattern syntax may enter the
// allowlist. Validation happens while parsing flags, before startup side effects.
func validateAllowedHost(value string) (string, error) {
	host := strings.ToLower(value)
	invalid := func() (string, error) {
		return "", fmt.Errorf("invalid --allowed-host %q: expected a bare hostname (no scheme, port, path, userinfo or wildcards; catch-all addresses are forbidden)", value)
	}
	if host == "" || len(host) > 253 || host == "0.0.0.0" {
		return invalid()
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return invalid()
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return invalid()
			}
		}
	}
	return host, nil
}

func (c *serveCmd) originPatterns() []string {
	_, port, _ := net.SplitHostPort(c.addr)
	patterns := append([]string{"127.0.0.1:" + port, "localhost:" + port}, c.devOrigins...)
	for _, host := range c.allowedHosts {
		// coder/websocket needs both patterns to cover origins with a port.
		// Hostnames are validated to exclude user-supplied pattern syntax.
		patterns = append(patterns, host, host+":*")
	}
	return patterns
}

// hostCheck is middleware wrapping the entire mux, rejecting Host headers
// outside loopback and the explicit allowlist (DNS-rebinding defense).
// Hostname-only and PORT-AGNOSTIC by design: rebinding attacks present an
// attacker hostname, never a loopback name. Port-agnosticism keeps the
// Vite dev proxy (which forwards Host: 127.0.0.1:5173) working.
func hostCheck(next http.Handler, allowedHosts []string) http.Handler {
	allowed := make(map[string]bool, len(allowedHosts)+4)
	for _, host := range append([]string{"localhost", "127.0.0.1", "::1", "[::1]"}, allowedHosts...) {
		allowed[strings.ToLower(host)] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h // strips the port, including the [::1]:7333 bracket form
		}
		if allowed[strings.ToLower(host)] {
			next.ServeHTTP(w, r)
		} else {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"forbidden host"}`))
		}
	})
}

// Keep the original ResponseWriter so streaming and websocket interfaces survive.
func debugRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !slog.Default().Enabled(r.Context(), slog.LevelDebug) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		slog.Debug("HTTP request started", "method", r.Method, "path", r.URL.Path)
		defer func() {
			slog.Debug("HTTP request finished", "method", r.Method, "path", r.URL.Path, "duration_ms", time.Since(start).Milliseconds())
		}()
		next.ServeHTTP(w, r)
	})
}
