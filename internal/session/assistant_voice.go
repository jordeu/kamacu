package session

import (
	"context"
	"errors"
	"strings"
	"time"

	"kamacu/internal/observation"
)

// Claude displays this shortcut below the current composer. Older lines in
// the conversation (including a previous "Call ended") are not call state.
func claudeHangUp(screen string) bool {
	i := strings.LastIndex(screen, "❯")
	return i >= 0 && strings.Contains(strings.ToLower(strings.Join(strings.Fields(screen[i:]), " ")), "ctrl+x h to hang up")
}

// RestartAssistantVoice targets the original PTY, never starts a process and
// never repeats an arbitrary startup prompt. A submitted slash command still
// needs a new microphone stream to confirm that the provider accepted it.
func (s *Session) RestartAssistantVoice(ctx context.Context, prompt string, force bool, route func() (listening, playing, ok bool)) string {
	if s.assistantID == "" || s.kind != KindAgent || !s.voiceMu.TryLock() {
		return "not_ready"
	}
	defer s.voiceMu.Unlock()
	if prompt != "/voice call" && prompt != "/voice" {
		return "not_configured"
	}
	if time.Since(s.lastVoice) < 5*time.Second {
		return "not_ready"
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	input := s.Observation().Input
	stopping := false
	for {
		info, obs := s.Info(), s.Observation()
		listening, playing, ok := route()
		if !ok || ctx.Err() != nil || info.Status != StatusRunning || info.StopRequested || obs.Input != input {
			return "not_ready"
		}
		active := listening || playing
		shortcut := s.engine == "claude" && claudeHangUp(obs.Screen)
		if !force && (active || shortcut) {
			return "not_ready"
		}
		starting, busy := firstPromptActivity(s.engine, obs.Screen)
		ready := !starting && !busy && !monitorBlocksPrompt(info.Monitor, obs) &&
			obs.OutputAt.After(obs.InputAt) && pendingInputPrompt(s.engine, obs)
		// During a forced restart wait for both the terminal and the audio
		// graph to acknowledge hang-up before submitting the start command.
		hangUp := !stopping && (active || shortcut)
		if ready && (hangUp || !active && !shortcut && time.Since(obs.OutputAt) >= 250*time.Millisecond) {
			body, submit := prompt, "\r"
			if hangUp {
				switch {
				case shortcut:
					body, submit = "\x18", "h" // Ctrl+X, then H
				case s.engine == "codex" && prompt == "/voice":
					body = "/voice stop"
				default:
					return "not_ready"
				}
			}
			_, err := s.submitObserved(obs.Revision, input, []byte(body), []byte(submit), func(current observation.Snapshot) bool {
				l, p, valid := route()
				return ctx.Err() == nil && valid && (l || p) == active && !monitorBlocksPrompt(s.monitor, current)
			})
			if err != nil {
				if errors.Is(err, ErrObservedChanged) {
					return "not_ready"
				}
				return "uncertain"
			}
			s.lastVoice = time.Now()
			if !hangUp {
				return "submitted"
			}
			input++
			stopping = true
		} else if !stopping && !ready {
			return "not_ready"
		}
		select {
		case <-ctx.Done():
			return "not_ready"
		case <-s.Done():
			return "not_ready"
		case <-tick.C:
		}
	}
}
