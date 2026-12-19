//go:build !linux

package audio

import "kamacu/internal/session"

func newBackend(_ *session.Manager) (backend, string) {
	return nil, "Browser audio requires Linux with PipeWire and WirePlumber."
}
