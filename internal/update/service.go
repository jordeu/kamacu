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
	Current         string    `json:"current"`
	AutomaticChecks bool      `json:"automatic_checks"`
	DisabledReason  string    `json:"disabled_reason,omitempty"`
	LastCheckedAt   time.Time `json:"last_checked_at,omitzero"`
	CheckError      string    `json:"check_error,omitempty"`
	LatestVersion   string    `json:"latest_version,omitempty"`
	// Only a validated, installable upgrade is ever an offer.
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
	return disabledReason(version) == ""
}

func disabledReason(version string) string {
	tag := "v" + strings.TrimPrefix(version, "v")
	switch {
	case version == "dev":
		return "Automatic checks and installation are disabled to protect your local development build."
	case semver.Prerelease(tag) != "":
		return "Automatic checks and installation are disabled for prereleases and snapshots."
	case !stable(tag):
		return "This build has a custom or unknown version. Only stable Kamacu releases support automatic checks and installation."
	case (runtime.GOOS != "linux" && runtime.GOOS != "darwin") ||
		(runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64"):
		return "Automatic checks and installation require Linux or macOS on AMD64 or ARM64."
	default:
		return ""
	}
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
	current := version
	if stable(version) {
		current = strings.TrimPrefix(version, "v")
	}
	s := &Service{
		status:  Status{Current: current, Stage: "idle", DisabledReason: disabledReason(version)},
		client:  &http.Client{CheckRedirect: checkRedirect},
		restart: restart,
	}
	if s.status.DisabledReason == "" {
		s.path, _ = Executable()
		s.original, _ = os.Stat(s.path)
		if s.original == nil || !s.original.Mode().IsRegular() {
			s.status.DisabledReason = "Kamacu could not locate its running binary. Automatic checks and installation are disabled."
		}
	}
	s.status.AutomaticChecks = s.status.DisabledReason == ""
	return s
}

// Status never waits on GitHub. All tabs share one automatic check, at most
// hourly while the UI is in use. Checks and installs use the server lifetime.
func (s *Service) Status(ctx context.Context) Status {
	return s.statusFor(ctx, false)
}

// Check bypasses both the hourly cache and the failure backoff. Unsupported
// builds can look up the latest stable version only on explicit request.
func (s *Service) Check(ctx context.Context) Status {
	return s.statusFor(ctx, true)
}

func (s *Service) statusFor(ctx context.Context, refresh bool) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.running() || s.status.Stage == "checking" {
		return s.status
	}
	if refresh || (s.status.AutomaticChecks && time.Now().After(s.nextCheck)) {
		previous := s.status
		s.status.Stage = "checking"
		s.status.CheckError = ""
		go s.check(ctx, previous)
	}
	return s.status
}

func (s *Service) check(ctx context.Context, previous Status) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	latest, release, err := s.latest(ctx, previous)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Keep any previous offer and its installation failure on a transient
	// lookup error. The two errors have different recovery actions.
	s.status.Stage = previous.Stage
	now := time.Now()
	s.status.LastCheckedAt = now.UTC()
	if err != nil {
		slog.Debug("checking for Kamacu updates", "error", err)
		s.status.CheckError = err.Error()
		s.nextCheck = now.Add(15 * time.Minute)
		return
	}
	s.nextCheck = now.Add(time.Hour)
	s.status.LatestVersion = latest
	if release == nil || s.status.Release == nil || s.status.Release.Version != release.Version {
		s.status.Stage = "idle"
		s.status.Error = ""
		s.status.Downloaded = 0
	}
	s.status.Release = release
}

// Start only accepts the version whose release notes the user saw.
func (s *Service) Start(ctx context.Context, version string) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.status.AutomaticChecks {
		return Status{}, errors.New(s.status.DisabledReason)
	}
	if s.status.Stage == "checking" {
		return Status{}, errors.New("Wait for the release check to finish before updating.")
	}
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
