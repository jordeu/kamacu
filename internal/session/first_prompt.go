package session

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/hinshun/vt10x"

	"kamacu/internal/antigravity"
	"kamacu/internal/observation"
)

// Codex can show its empty composer before initialization finishes.
// Starting MCP servers even has the same interrupt hint as a running turn.
func firstPromptActivity(engine, screen string) (starting, busy bool) {
	if GenerationLine(screen, engine) >= 0 {
		return false, true
	}
	for _, line := range strings.Split(strings.ToLower(screen), "\n") {
		line = strings.TrimSpace(line)
		if engine == "codex" {
			if line == "loading" || strings.Contains(line, "starting mcp servers") {
				starting = true
				continue
			}
			if codexRunning.MatchString(line) || codexInterrupt.MatchString(line) {
				return false, true
			}
		}
		if inboxScreenShowsWork(line) {
			return false, true
		}
	}
	return starting, false
}

func monitorBlocksPrompt(monitor MonitorStatus, obs observation.Snapshot) bool {
	if obs.OutputAt.After(monitor.ObservedAt) {
		return false
	}
	return monitor.State == "working" || monitor.State == "waiting" || monitor.State == "error"
}

// A repaint can invalidate readiness before the write lock is acquired.
// Only ErrObservedChanged guarantees zero bytes written and permits another
// observation. Keep a single deadline across all such repaints.
func (s *Session) submitFirstPrompt(ctx context.Context, body, submit []byte, headless bool) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	// A phone has no xterm to answer the CLI's initial cursor query. Replay
	// any early output, then handle live queries only until prompt delivery.
	// The initial PTY and vt10x both start at 80x24.
	var output <-chan []byte
	var terminal vt10x.Terminal
	var tail []byte
	var reports bytes.Buffer
	if headless {
		const id = "assistant-startup"
		output = s.Attach(id)
		defer s.Detach(id)
		terminal = vt10x.New(vt10x.WithWriter(&reports))
	}
	for {
		info, obs := s.Info(), s.Observation()
		if info.Kind != KindAgent || info.Status != StatusRunning || info.StopRequested || obs.Input != 0 {
			return time.Time{}, ErrObservedChanged
		}
		if info.Engine == "antigravity" && antigravity.TrustDialog(obs.Screen) {
			return time.Time{}, ErrObservedChanged
		}
		starting, busy := firstPromptActivity(info.Engine, obs.Screen)
		if busy || !starting && monitorBlocksPrompt(info.Monitor, obs) {
			return time.Time{}, ErrObservedChanged
		}
		// A short turn may have disappeared between polls.
		for _, screen := range obs.History {
			if _, busy := firstPromptActivity(info.Engine, screen); busy {
				return time.Time{}, ErrObservedChanged
			}
		}
		if !starting && time.Since(obs.OutputAt) >= 250*time.Millisecond && pendingInputPrompt(info.Engine, obs) {
			at, err := s.submitObserved(obs.Revision, 0, body, submit, func(current observation.Snapshot) bool {
				return ctx.Err() == nil && !monitorBlocksPrompt(s.monitor, current) && !current.UnsupportedSize
			})
			if !errors.Is(err, ErrObservedChanged) {
				return at, err
			}
		}
		select {
		case <-ctx.Done():
			return time.Time{}, ErrObservedChanged
		case <-s.Done():
			return time.Time{}, ErrObservedChanged
		case chunk, ok := <-output:
			if !ok {
				return time.Time{}, ErrObservedChanged
			}
			tail = writeTerminalChunk(terminal, tail, chunk)
			if reports.Len() != 0 {
				// Only terminal reports, never keys, pastes or dialog answers.
				if ctx.Err() != nil || reports.Len() > 1024 || isUserInput(reports.Bytes()) {
					return time.Time{}, ErrObservedChanged
				}
				if err := s.WriteInput(reports.Bytes()); err != nil {
					return time.Time{}, ErrObservedChanged
				}
				reports.Reset()
			}
		case <-ticker.C:
		}
	}
}

// A slash command can open a call without generating an assistant turn.
// Report only the guarded write, never infer that voice is connected.
func (s *Session) SendAssistantPrompt(ctx context.Context, body, submit []byte, headless bool) string {
	if s.assistantID == "" {
		return "not_ready"
	}
	_, err := s.submitFirstPrompt(ctx, body, submit, headless)
	if errors.Is(err, ErrObservedChanged) {
		return "not_ready"
	}
	if err != nil {
		return "uncertain"
	}
	return "submitted"
}

// SendFirstPrompt is only for a newly spawned agent. The original session
// pointer and zero input generation pin the write to its untouched terminal.
func (s *Session) SendFirstPrompt(ctx context.Context, body, submit []byte) string {
	at, err := s.submitFirstPrompt(ctx, body, submit, false)
	if errors.Is(err, ErrObservedChanged) {
		return "not_ready"
	}
	if err != nil {
		return "uncertain"
	}

	// The normal working status includes our own input and terminal echoes.
	// Require a recognizable generation indicator first rendered after Enter.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		obs := s.Observation()
		if obs.Input != 1 {
			return "uncertain"
		}
		i := GenerationLine(obs.Screen, s.engine)
		if i >= 0 && i < len(obs.LineTimes) && obs.LineTimes[i].After(at) {
			line := strings.TrimSpace(strings.Split(obs.Screen, "\n")[i])
			if !strings.Contains(string(body), line) {
				return "delivered"
			}
		}
		select {
		case <-ctx.Done():
			return "uncertain"
		case <-s.Done():
			return "uncertain"
		case <-ticker.C:
		}
	}
}
