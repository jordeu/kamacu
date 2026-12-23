package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"kamacu/internal/antigravity"
	"kamacu/internal/codex"
	"kamacu/internal/diagnostics"
	"kamacu/internal/inbox"
	"kamacu/internal/observation"
	"kamacu/internal/presence"
	"kamacu/internal/session"
	"kamacu/internal/store"
	"kamacu/internal/terminalchoice"
)

type Service struct {
	DB         *sql.DB
	Sessions   *session.Manager
	Inbox      *inbox.Service
	Presence   *presence.Tracker
	Classifier Classifier
	Metrics    *Metrics
	jobs       sync.WaitGroup
	mu         sync.Mutex
	states     map[string]*watch
	workers    chan struct{}
}
type watch struct {
	codex                *codexWatch
	taskContext          TaskContext
	inflightTask         TaskContext
	revision, input      uint64
	profile              string
	lastAttempt          time.Time
	retryAfter           time.Time
	staleRetryAfter      time.Time
	staleRoutineResults  int
	reusable             bool
	lastChange           time.Time
	lastInputAt          time.Time
	inputPending         bool
	freshDialog          bool
	typingDeferred       bool
	cancelReason         string
	observedRevision     uint64
	observedContent      string
	observedSignals      attentionEvidence
	observedInput        uint64
	observedProfile      string
	observedTask         TaskContext
	observationStarted   time.Time
	generating           bool
	generationMissingAt  time.Time
	generationStopped    bool // confirmed stop that still needs a check
	urgent               bool
	deferred             bool
	inflightSignals      attentionEvidence
	inflightGenerating   bool
	busy                 bool
	cancel               context.CancelFunc
	inflightInput        uint64
	inflightProfile      string
	decision             Decision
	evidence             observation.Snapshot
	episode, fingerprint string
	seen                 bool
	active               bool
	episodeInput         uint64
}

func New(db *sql.DB, m *session.Manager, i *inbox.Service, p *presence.Tracker, c Classifier) *Service {
	s := &Service{DB: db, Sessions: m, Inbox: i, Presence: p, Classifier: c, states: map[string]*watch{}, workers: make(chan struct{}, 4)}
	switch b := c.(type) {
	case Backend:
		s.Metrics = b.Metrics
	case *Backend:
		s.Metrics = b.Metrics
	}
	return s
}
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	defer func() {
		s.mu.Lock()
		for _, w := range s.states {
			if w.cancel != nil {
				w.cancel()
			}
		}
		s.mu.Unlock()
		s.jobs.Wait()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx)
		}
	}
}
func (s *Service) tick(ctx context.Context) {
	// The scheduler alone mutates state, except classify results under mu.

	infos := s.Sessions.List()
	processes := map[string]bool{}
	targets := map[string]codex.Target{}
	codexDirs := map[string]int{}
	for _, info := range infos {
		processes[info.ID] = info.Status == session.StatusRunning
		if processes[info.ID] && info.Engine == "codex" && info.IsolationID == "" {
			if sess, ok := s.Sessions.Get(info.ID); ok {
				targets[info.ID] = sess.CodexTarget()
				codexDirs[targets[info.ID].CWD]++
			}
		}
	}
	if err := store.ReconcileSessionStates(ctx, s.DB, processes, time.Now()); err != nil {
		slog.Warn("reconcile session work lifecycle", "error", err)
	}
	// Oldest attempt first prevents busy recent sessions starving other workspaces.
	s.mu.Lock()
	sort.SliceStable(infos, func(i, j int) bool {
		var a, b time.Time
		if w := s.states[infos[i].ID]; w != nil {
			a = w.lastAttempt
		}
		if w := s.states[infos[j].ID]; w != nil {
			b = w.lastAttempt
		}
		return a.Before(b)
	})
	live := map[string]bool{}
	for _, info := range infos {
		if info.Status == session.StatusRunning {
			live[info.ID] = true
		}
	}
	for id, w := range s.states {
		if !live[id] {
			if w.cancel != nil {
				w.cancel()
			}
			if !w.busy {
				delete(s.states, id)
			}
		}
	}
	s.mu.Unlock()
	for _, info := range infos {
		if info.Kind != session.KindAgent || info.Assistant || info.IsolationID != "" || info.Status != session.StatusRunning {
			continue
		}
		sess, ok := s.Sessions.Get(info.ID)
		if !ok {
			continue
		}
		obs := sess.Observation()
		s.mu.Lock()
		w := s.sessionWatch(ctx, info)
		s.mu.Unlock()
		if target, ok := targets[info.ID]; ok && !info.StopRequested {
			s.pollCodex(ctx, info, w, target, codexDirs[target.CWD] > 1, obs)
		}
		p, err := Resolve(ctx, s.DB, info.TaskID)
		task, taskErr := s.taskContext(ctx, info)
		if taskErr != nil {
			err = taskErr
		}
		if obs.UnsupportedSize {
			err = fmt.Errorf("terminal exceeds the supported monitoring size (300 columns, 100 rows)")
		}
		if err != nil {
			sess.SetMonitorStatus(session.MonitorStatus{State: "unknown", Health: "unavailable", Detail: err.Error()})
			s.mu.Lock()
			if w := s.states[info.ID]; w != nil && w.cancel != nil {
				w.cancel()
			}
			s.mu.Unlock()
			_ = s.Inbox.HideObserved(ctx, info.ID, true)
			continue
		}
		s.mu.Lock()
		now := time.Now()
		observeScheduling(w, obs, p.Key(), task, now)
		if w.busy && w.cancel != nil && w.cancelReason == "" {
			switch {
			case w.inflightInput != obs.Input:
				w.cancelReason = "input"
			case w.inflightProfile != p.Key() || w.inflightTask != task:
				w.cancelReason = "context"
			case newAttention(w.inflightSignals, w.observedSignals):
				w.cancelReason = "dialog"
			case w.inflightGenerating && !w.generating:
				w.cancelReason = "generation_stopped"
			}
			if w.cancelReason != "" {
				slog.Debug("terminal inference canceled", "session", info.ID, "reason", w.cancelReason, "revision", obs.Revision)
				w.cancel()
			}
		}
		viewed := s.Presence.ViewingSession(info.ID)
		// Hide immediately even if inference is busy. Never expose an obsolete
		// question while its evidence or input generation has changed.
		stale := obs.Input != w.input || obs.Revision != w.revision || w.profile != p.Key() || w.taskContext != task
		if err := s.visibility(ctx, info.ID, viewed || stale || w.seen || w.decision.State == "unknown"); err != nil {
			slog.Warn("monitor visibility", "error", err)
		}
		if !stale && w.active && w.decision.Kind != "none" && w.decision.State != "unknown" && !viewed && !w.seen {
			s.publish(ctx, info, w)
		}
		if !w.busy && !w.urgent && !w.generationStopped && !now.Before(w.retryAfter) &&
			(task.Engine == "pi" || now.Sub(w.lastAttempt) < generationFallback) && w.reuseRoutineDecision(obs, p.Key(), task) {
			stale = false
			s.Metrics.monitorEvent(p.ID, "cosmetic_reuse", 1)
			slog.Debug("terminal routine decision reused after cosmetic repaint", "session", info.ID, "revision", obs.Revision)
		}
		reason := inferenceSchedule(w, stale, obs, now)
		if reason == "typing" {
			if !w.typingDeferred {
				s.Metrics.monitorEvent(p.ID, "typing_deferred", 1)
				slog.Debug("terminal inference deferred while typing", "session", info.ID, "debounce_ms", typingDebounce.Milliseconds())
			}
			w.typingDeferred = true
		} else if reason == "generation" {
			if !w.deferred {
				s.Metrics.monitorEvent(p.ID, "generation_deferred", 1)
				slog.Debug("terminal inference deferred during generation", "session", info.ID, "fallback_seconds", generationFallback.Seconds())
			}
			w.deferred = true
		} else if reason != "" {
			select {
			case s.workers <- struct{}{}:
				w.busy = true
				w.startAttempt(now)
				w.inflightSignals = w.observedSignals
				w.inflightGenerating = w.generating && w.generationMissingAt.IsZero()
				if reason == "input_settled" {
					s.Metrics.monitorEvent(p.ID, "input_settled", 1)
				}
				if reason == "fallback" {
					s.Metrics.monitorEvent(p.ID, "fallback", 1)
				}
				slog.Debug("terminal inference scheduled", "session", info.ID, "reason", reason, "revision", obs.Revision)
				jobCtx, cancel := context.WithCancel(ctx)
				w.cancel = cancel
				w.inflightInput = obs.Input
				w.inflightProfile = p.Key()
				w.inflightTask = task
				s.jobs.Add(1)
				go func() { defer s.jobs.Done(); s.classify(jobCtx, sess, p, obs, task, ctx) }()
			default:
			}
		}
		s.mu.Unlock()
	}
}
func (s *Service) sessionWatch(ctx context.Context, info session.Info) *watch {
	id := info.ID
	if w := s.states[id]; w != nil {
		return w
	}
	w := &watch{}
	if info.Engine == "codex" {
		w.codex = &codexWatch{}
	}
	s.states[id] = w
	var raw string
	e := s.DB.QueryRowContext(ctx, `SELECT episode_id,fingerprint,decision,seen,active,input_generation FROM monitor_episodes WHERE session_id=?`, id).Scan(&w.episode, &w.fingerprint, &raw, &w.seen, &w.active, &w.episodeInput)
	if e == nil {
		_ = json.Unmarshal([]byte(raw), &w.decision)
	}
	return w
}

func (s *Service) classify(parent context.Context, sess *session.Session, p Profile, obs observation.Snapshot, task TaskContext, publications ...context.Context) {
	defer func() { <-s.workers }()
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	start := time.Now()
	ctx = diagnostics.WithGroup(ctx, diagnostics.Group{Kind: "session", ID: sess.Info().ID, SessionID: sess.Info().ID, StartedAt: sess.Info().CreatedAt, TaskID: task.ID, TaskTitle: task.Title, ProjectID: task.ProjectID, ProjectName: task.ProjectName})
	inferenceTask := task
	if task.ID == 0 {
		work, e := store.WorkForSession(ctx, s.DB, sess.Info().ID)
		if e == nil && work != nil {
			// Continuation needs the latest work state, not another copy of
			// terminal evidence and uncertainty from every saved observation.
			type priorWork struct {
				Summary    string
				State      string
				Stale      bool
				ObservedAt time.Time
			}
			raw, _ := json.Marshal(priorWork{work.Summary, work.State, work.Stale, work.ObservedAt})
			inferenceTask.PreviousWork = string(raw)
		}
	}
	if task.ID > 0 {
		links, e := store.PRLinks(ctx, s.DB, task.ID, "", 0)
		work, we := store.WorkForTask(ctx, s.DB, task.ID)
		if e == nil && we == nil {
			// Prior context is a compact continuation aid, not another terminal
			// transcript. Full evidence remains available through MCP.
			type priorLink struct {
				Repository string
				Number     int64
				Role       string
				Corrected  bool
			}
			type priorWork struct {
				SessionID  string
				Summary    string
				State      string
				Stale      bool
				ObservedAt time.Time
			}
			priorLinks := []priorLink{}
			for _, l := range links {
				priorLinks = append(priorLinks, priorLink{l.Repository, l.Number, l.Role, l.Corrected})
			}
			priorSessions := []priorWork{}
			for _, w := range work[:min(3, len(work))] {
				priorSessions = append(priorSessions, priorWork{w.SessionID, w.Summary, w.State, w.Stale, w.ObservedAt})
			}
			raw, _ := json.Marshal(map[string]any{"links": priorLinks, "sessions": priorSessions})
			inferenceTask.PreviousWork = string(raw)
		}
	}
	slog.Debug("classifying terminal", "session", sess.Info().ID, "profile", p.ID, "revision", obs.Revision)
	d, err := s.Classifier.Classify(ctx, p, obs, inferenceTask)
	info := sess.Info()
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.states[info.ID]
	w.busy = false
	if w.cancel != nil {
		defer w.cancel()
		w.cancel = nil
	}
	current := sess.Observation()
	effective, e := Resolve(parent, s.DB, info.TaskID)
	currentTask, taskErr := s.taskContext(parent, info)
	if parent.Err() != nil || info.Status != session.StatusRunning || info.StopRequested || taskErr != nil || currentTask != task || e != nil || effective.Key() != p.Key() || current.Input != obs.Input || current.UnsupportedSize {
		s.Metrics.monitorEvent(p.ID, "obsolete", 1)
		slog.Debug("discarding obsolete terminal classification", "session", info.ID)
		return
	}
	// Provider failures must back off even when terminal output kept changing.
	if err != nil {
		slog.Debug("terminal classification failed; backing off", "session", info.ID, "error", err, "backoff_seconds", 20)
		sess.SetMonitorStatus(session.MonitorStatus{State: "unknown", Health: "unavailable", Detail: err.Error()})
		_ = s.Inbox.HideObserved(parent, info.ID, true)
		w.retryAfter = time.Now().Add(20 * time.Second)
		return
	}
	// An old question can remain visible after progress. Never accept an old
	// screen merely because its evidence excerpt is still present.
	if current.Revision != obs.Revision {
		var reusable bool
		d, reusable = rebaseRoutineDecision(d, obs, current, task.Engine)
		if !reusable {
			if d.Kind == "none" {
				if delay := w.noteStaleRoutineResult(time.Now()); delay > 0 {
					slog.Debug("terminal routine classification backed off", "session", info.ID, "backoff_seconds", delay.Seconds())
				}
			}
			// A dialog can repaint while its first classification is running.
			// Recheck valid, still-visible attention immediately rather than
			// falling back to the generation delay of the previous decision.
			if d.Kind != "none" && validateDecision(d, obs) == nil && strings.Contains(current.Screen, d.Evidence) {
				w.urgent = true
			}
			s.Metrics.monitorEvent(p.ID, "stale", 1)
			slog.Debug("terminal changed during classification", "session", info.ID, "revision", obs.Revision, "current_revision", current.Revision)
			sess.SetMonitorStatus(session.MonitorStatus{State: "unknown", Health: "ready", Detail: "Terminal changed during analysis; waiting for stable evidence"})
			_ = s.Inbox.HideObserved(parent, info.ID, true)
			return
		}
		slog.Debug("terminal routine result survived cosmetic repaint", "session", info.ID, "revision", obs.Revision, "current_revision", current.Revision)
	}
	if err = validateDecision(d, current); err != nil {
		sess.SetMonitorStatus(session.MonitorStatus{State: "unknown", Health: "unavailable", Detail: err.Error()})
		w.retryAfter = time.Now().Add(20 * time.Second)
		return
	}
	var droppedWork, droppedLinks int
	d, droppedWork, droppedLinks = cleanWorkContext(d, obs)
	if droppedWork > 0 || droppedLinks > 0 {
		s.Metrics.monitorEvent(p.ID, "dropped_work", uint64(droppedWork))
		s.Metrics.monitorEvent(p.ID, "dropped_link", uint64(droppedLinks))
		slog.Debug("discarded invalid optional terminal work context", "session", info.ID, "work_updates", droppedWork, "pr_links", droppedLinks)
	}
	var taskID *int64
	if info.TaskID > 0 {
		id := info.TaskID
		taskID = &id
	}
	if err = store.PutSessionState(parent, s.DB, info.ID, taskID, d.State, start); err != nil {
		s.persistenceFailure(parent, sess, w)
		return
	}
	if d.WorkSummary != "" {
		if err = store.PutSessionWork(parent, s.DB, store.SessionWork{SessionID: info.ID, TaskID: taskID, State: d.State, Summary: d.WorkSummary, Evidence: d.WorkEvidence, Uncertainty: d.WorkUncertainty, ObservedAt: obs.EvidenceAt(d.WorkEvidence)}); err != nil {
			s.persistenceFailure(parent, sess, w)
			return
		}
	}
	for _, link := range d.PRLinks {
		observedLink := store.PRLink{TaskID: info.TaskID, Repository: link.Repository, Number: link.Number, Role: link.Role, Source: "terminal:" + info.ID, Evidence: link.Evidence, Uncertainty: link.Uncertainty, ObservedAt: obs.EvidenceAt(link.Evidence)}
		if err = store.PutSessionPRLink(parent, s.DB, info.ID, observedLink); err != nil {
			s.persistenceFailure(parent, sess, w)
			return
		}
		if info.TaskID <= 0 {
			continue
		}
		if err = store.PutPRLink(parent, s.DB, store.PRLink{TaskID: info.TaskID, Repository: link.Repository, Number: link.Number, Role: link.Role, Source: "terminal:" + info.ID, Evidence: link.Evidence, Uncertainty: link.Uncertainty, ObservedAt: obs.EvidenceAt(link.Evidence)}); err != nil {
			s.persistenceFailure(parent, sess, w)
			return
		}
	}
	freshRequest := w.episodeInput != current.Input && !obs.InputAt.IsZero() && obs.EvidenceAt(d.Evidence).After(obs.InputAt)
	w.revision = current.Revision
	w.input = current.Input
	w.profile = p.Key()
	w.taskContext = task
	w.evidence = current
	w.evidence.At = obs.EvidenceAt(d.Evidence)
	w.decision = d
	observedAt := obs.At
	if obs.InputAt.After(observedAt) {
		observedAt = obs.InputAt
	}
	sess.SetMonitorStatus(session.MonitorStatus{State: d.State, Health: "ready", ObservedAt: observedAt})
	recordAccepted := func() {
		if w.generationStopped && w.observedRevision == obs.Revision && current.Revision == obs.Revision {
			w.generationStopped = false
		}
		w.resetStaleBackoff()
		slog.Debug("terminal classified", "session", info.ID, "state", d.State, "latency_ms", time.Since(start).Milliseconds(), "evidence_age_ms", max(int64(0), time.Since(obs.EvidenceAt(d.Evidence)).Milliseconds()))
		s.Metrics.monitorEvent(p.ID, "accepted", 1)
	}

	queued := w.codex.duplicate(d, current.Screen)
	if d.Kind == "none" || d.State == "unknown" || queued {
		if d.State == "working" || d.State == "idle" || queued {
			if err := s.Inbox.SupersedeObserved(parent, info.ID); err != nil {
				s.persistenceFailure(parent, sess, w)
				return
			}
			w.active = false
			w.fingerprint = ""
			if err := s.persist(parent, info.ID, w); err != nil {
				s.persistenceFailure(parent, sess, w)
				return
			}
			w.reusable = !queued
		}
		recordAccepted()
		return
	}
	// Rewording a question or switching between a question and a native menu
	// updates the same attention episode. Only observed progress, fresh input
	// followed by new evidence, or a completion boundary creates a new one.
	fingerprint := "attention"
	if d.Kind == "completion" {
		fingerprint = "completion"
	}
	if !w.active || w.fingerprint != fingerprint || freshRequest {
		if w.active {
			if err := s.Inbox.SupersedeObserved(parent, info.ID); err != nil {
				s.persistenceFailure(parent, sess, w)
				return
			}
		}
		w.episode = uuid.NewString()
		w.episodeInput = current.Input
		w.fingerprint = fingerprint
		w.active = true
		w.seen = false
	}
	if d.Kind == "completion" && s.Presence.ViewingAt(info.ID, obs.EvidenceAt(d.Evidence)) {
		w.seen = true
	}
	if err := s.persist(parent, info.ID, w); err != nil {
		s.persistenceFailure(parent, sess, w)
		return
	}
	recordAccepted()
	if !s.Presence.ViewingSession(info.ID) && !w.seen {
		publicationCtx := parent
		if len(publications) > 0 {
			publicationCtx = publications[0]
		}
		s.publish(publicationCtx, info, w)
	}
}
func (s *Service) persist(ctx context.Context, id string, w *watch) error {
	raw, _ := json.Marshal(w.decision)
	_, e := s.DB.ExecContext(ctx, `INSERT INTO monitor_episodes(session_id,episode_id,fingerprint,decision,seen,active,input_generation) VALUES(?,?,?,?,?,?,?) ON CONFLICT(session_id) DO UPDATE SET episode_id=excluded.episode_id,fingerprint=excluded.fingerprint,decision=excluded.decision,seen=excluded.seen,active=excluded.active,input_generation=excluded.input_generation`, id, w.episode, w.fingerprint, string(raw), w.seen, w.active, w.episodeInput)
	if e != nil {
		slog.Warn("persist monitor episode", "error", e)
	}
	return e
}
func (s *Service) publish(ctx context.Context, info session.Info, w *watch) {
	sess, ok := s.Sessions.Get(info.ID)
	if !ok || sess.Info().Status != session.StatusRunning || sess.Info().StopRequested {
		return
	}
	current := sess.Observation()
	if current.Revision != w.revision || current.Input != w.input {
		return
	}
	if s.Presence.ViewingSession(info.ID) {
		return
	}
	task, err := s.taskContext(ctx, info)
	if err != nil || task != w.taskContext {
		return
	}
	d := w.decision
	kind := "question"
	question := d.Question
	mode := d.InputMode
	if info.Engine == "antigravity" && mode == "text" && !antigravity.EmptyEditor(current.Screen) {
		mode = "terminal"
	}
	var options []inbox.Option
	if d.Kind == "question" && mode == "text" {
		for i, label := range d.Options {
			options = append(options, inbox.Option{ID: fmt.Sprintf("choice-%d", i+1), Label: label})
		}
	}
	if d.Kind == "completion" {
		kind = "completion"
		question = "Work completed"
		mode = "none"
		options = inbox.CompletionOptions(info.TaskID, w.taskContext.Source, w.taskContext.Status, d.CompletionActions)
	} else if d.Kind == "permission" || d.Kind == "error" {
		mode = "terminal"
		if question == "" {
			question = "Please review this in the terminal."
		}
	}
	// Only the deterministic terminal profile can enable native choice delivery.
	if info.Engine == "claude" && d.Kind == "question" && d.State == "waiting" {
		if dialog, ok := terminalchoice.Claude(current.Screen); ok {
			mode = terminalchoice.Mode
			question = dialog.Question
			options = nil
			for i, label := range dialog.Options {
				options = append(options, inbox.Option{ID: fmt.Sprintf("choice-%d", i+1), Label: label})
			}
		}
	}
	if mode != "text" && mode != terminalchoice.Mode {
		mode = "terminal"
	}
	summary := d.Summary
	if summary == "" {
		summary = question
	}
	message := d.Context
	if strings.TrimSpace(message) == "" {
		// Older saved decisions have only evidence. Relay that text directly.
		message = d.Evidence
	}
	if strings.TrimSpace(message) == "" {
		message = summary
	}
	abstract := []rune(summary)
	if len(abstract) > 480 {
		abstract = abstract[:480]
	}
	var published inbox.Result
	err = s.Presence.WhileAway(info.ID, func() error {
		var err error
		published, err = s.Inbox.Observe(ctx, inbox.Identity{TaskID: info.TaskID, SessionID: info.ID}, inbox.Create{Key: "observer:" + w.episode, Abstract: string(abstract), Summary: summary, Question: question, Context: message, Explanation: d.Explanation, Options: options}, kind, mode, w.revision, w.input)
		return err
	})
	if err == nil && published.Question.ID != "" {
		if published.Outcome == "created" {
			slog.Debug("terminal item queued in inbox", "session", info.ID, "kind", d.Kind, "evidence_age_ms", max(int64(0), time.Since(w.evidence.At).Milliseconds()))
		}
		// publish can run under the monitor scheduler lock. The Inbox model must
		// not block monitoring or presence updates for other sessions.
		s.jobs.Add(1)
		go func(id string) {
			defer s.jobs.Done()
			if err := s.Inbox.FinalizePublication(ctx, id); err != nil {
				slog.Warn("finalize observation publication", "question", id, "error", err)
			}
		}(published.Question.ID)
	}
	if err != nil {
		slog.Warn("publish observation", "error", err)
	}
}

// Restoring an existing card is a publication too. Serialize it with new
// heartbeats so an older scheduler read cannot undo a just-arrived hide.
func (s *Service) visibility(ctx context.Context, id string, hide bool) error {
	if hide {
		return s.Inbox.HideObserved(ctx, id, true)
	}
	return s.Presence.WhileAway(id, func() error { return s.Inbox.HideObserved(ctx, id, false) })
}
func (s *Service) persistenceFailure(ctx context.Context, sess *session.Session, w *watch) {
	w.revision = 0
	w.reusable = false
	w.decision = Decision{State: "unknown", Kind: "none", InputMode: "none"}
	_ = s.Inbox.HideObserved(ctx, sess.Info().ID, true)
	sess.SetMonitorStatus(session.MonitorStatus{State: "unknown", Health: "unavailable", Detail: "Could not save monitoring state"})
}

func (s *Service) taskContext(ctx context.Context, info session.Info) (TaskContext, error) {
	task := TaskContext{ID: info.TaskID, Engine: info.Engine, Scope: "task"}
	if info.Global || info.TaskID == 0 {
		task.Scope = "scratchpad"
		return task, nil
	}
	err := s.DB.QueryRowContext(ctx, `SELECT t.title,t.description,t.status,t.source,p.id,p.name,COALESCE(p.github_repo,'') FROM tasks t JOIN projects p ON p.id=t.project_id WHERE t.id=?`, info.TaskID).Scan(&task.Title, &task.Description, &task.Status, &task.Source, &task.ProjectID, &task.ProjectName, &task.Repository)
	return task, err
}
