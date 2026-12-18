// Package update installs official Kamacu releases. The server chooses the
// release, archive, destination and restart command, never the browser.
package update

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"
)

type Release struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	Size    int64  `json:"size"`
	digest  string
}

type Status struct {
	Current    string   `json:"current"`
	Release    *Release `json:"release,omitempty"`
	Stage      string   `json:"stage"`
	Downloaded int64    `json:"downloaded,omitempty"`
	Error      string   `json:"error,omitempty"`
}

func (s Status) running() bool {
	return s.Stage != "idle" && s.Stage != "checking" && s.Stage != "failed"
}

type Service struct {
	client   *http.Client
	path     string
	original os.FileInfo
	restart  func(Replacement) error

	mu        sync.Mutex
	status    Status
	nextCheck time.Time
}

// Enabled excludes local builds, snapshots and unsupported release targets.
func Enabled(version string) bool {
	return (runtime.GOOS == "linux" || runtime.GOOS == "darwin") &&
		(runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") &&
		stable("v"+strings.TrimPrefix(version, "v"))
}

func stable(tag string) bool {
	return tag != "" && semver.Canonical(tag) == tag && semver.Prerelease(tag) == ""
}

func Executable() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func New(version string, restart func(Replacement) error) *Service {
	s := &Service{
		status:  Status{Current: strings.TrimPrefix(version, "v"), Stage: "idle"},
		client:  &http.Client{CheckRedirect: checkRedirect},
		restart: restart,
	}
	if Enabled(version) {
		s.path, _ = Executable()
		s.original, _ = os.Stat(s.path)
	}
	return s
}

// Status never waits on GitHub. All tabs share one check, at most hourly
// while the UI is in use. Both the check and install use the server lifetime.
func (s *Service) Status(ctx context.Context) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path != "" && !s.status.running() && time.Now().After(s.nextCheck) {
		s.nextCheck = time.Now().Add(time.Hour)
		if s.status.Release == nil {
			s.status.Stage = "checking"
		}
		go s.check(ctx, s.status.Current)
	}
	return s.status
}

func (s *Service) check(ctx context.Context, current string) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	release, err := s.latest(ctx, current)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.running() {
		return
	}
	if err != nil {
		slog.Debug("checking for Kamacu updates", "error", err)
		s.nextCheck = time.Now().Add(15 * time.Minute)
		if s.status.Stage == "checking" {
			s.status.Stage = "idle"
		}
		return
	}
	if release == nil || s.status.Release == nil || s.status.Release.Version != release.Version {
		s.status = Status{Current: current, Stage: "idle"}
	}
	s.status.Release = release
}

// Start only accepts the version whose release notes the user saw.
func (s *Service) Start(ctx context.Context, version string) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	release := s.status.Release
	if release == nil || release.Version != version {
		return Status{}, errors.New("This update is no longer available. Check the latest release.")
	}
	if s.status.running() {
		return Status{}, errors.New("A Kamacu update is already in progress.")
	}
	s.status.Stage = "downloading"
	s.status.Downloaded = 0
	s.status.Error = ""
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		if err := s.install(ctx, release); err != nil {
			slog.Warn("updating Kamacu", "version", version, "error", err)
			s.mu.Lock()
			s.status.Stage = "failed"
			s.status.Error = err.Error()
			s.mu.Unlock()
		}
	}()
	return s.status, nil
}

func (s *Service) progress(stage string, downloaded int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Stage = stage
	s.status.Downloaded = downloaded
}
