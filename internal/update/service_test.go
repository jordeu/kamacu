package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func response(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func TestUnsupportedBuildsOnlyCheckManually(t *testing.T) {
	for _, version := range []string{"dev", "1.2", "1.2.3-SNAPSHOT", "2.0.0-rc.1", "1.2.3+custom", "01.2.3", "vv1.2.3", "vendor-build", ""} {
		t.Run(version, func(t *testing.T) {
			s := New(version, nil)
			var calls atomic.Int32
			s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				if req.URL.String() != latestURL {
					t.Errorf("unexpected download %s", req.URL)
				}
				return response(`{"tag_name":"v1.20.0"}`), nil // No platform assets needed.
			})
			ctx := t.Context()
			st := s.Status(ctx)
			if st.Current != version || Enabled(version) || st.AutomaticChecks || st.DisabledReason == "" || st.Stage != "idle" ||
				!st.LastCheckedAt.IsZero() || st.LatestVersion != "" || st.Release != nil {
				t.Fatalf("unexpected disabled status: %+v", st)
			}
			if st := s.Check(ctx); st.Stage != "checking" {
				t.Fatalf("manual check: %+v", st)
			}
			st = waitStatus(t, s, "idle")
			if st.LatestVersion != "1.20.0" || st.Release != nil || st.CheckError != "" ||
				st.LastCheckedAt.IsZero() || st.AutomaticChecks || st.DisabledReason == "" {
				t.Fatalf("expected information only: %+v", st)
			}
			if _, err := s.Start(ctx, st.LatestVersion); err == nil || err.Error() != st.DisabledReason {
				t.Fatalf("installation on unsupported build: %v", err)
			}
			s.nextCheck = time.Time{}
			if st := s.Status(ctx); st.Stage != "idle" || calls.Load() != 1 {
				t.Fatalf("manual check enabled background requests: %+v", st)
			}
		})
	}
}

func TestCheckOnlyNewerStableReleases(t *testing.T) {
	s := New("1.9.9", nil)
	for _, tc := range []struct {
		tag, extra   string
		valid, offer bool
	}{
		{"v1.10.0", "", true, true},
		{"v1.9.10", "", true, true},
		{"v2.0.0", "", true, true},
		{"v1.9.9", "", true, false},
		{"v1.8.11", "", true, false},
		{"v2.0.0-rc.2", "", false, false},
		{"v2.0.0", `"draft":true,`, false, false},
		{"v2.0.0", `"prerelease":true,`, false, false},
		{"v1.10.0/../../other", "", false, false},
		{"1.10.0", "", false, false},
		{"v2", "", false, false},
	} {
		t.Run(tc.tag+tc.extra, func(t *testing.T) {
			s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != latestURL || req.Method != "GET" || req.Header.Get("Authorization") != "" {
					t.Fatalf("unexpected request %v", req)
				}
				return response(fmt.Sprintf(`{%s"tag_name":%q,"body":"  ## Highlights\n- New tabs\n","assets":[{"name":"checksums.txt"},{"name":%q,"size":99}]}`,
					tc.extra, tc.tag, archiveName(strings.TrimPrefix(tc.tag, "v")))), nil
			})
			latest, r, err := s.latest(t.Context(), s.status)
			if (err == nil) != tc.valid || (r != nil) != tc.offer || (tc.valid && "v"+latest != tc.tag) {
				t.Fatalf("latest=%s release=%+v err=%v", latest, r, err)
			}
			if r != nil && (r.Notes != "## Highlights\n- New tabs" || "v"+r.Version != tc.tag || r.Size != 99) {
				t.Fatalf("wrong offer %+v", r)
			}
		})
	}
}

func TestCheckRequiresMatchingAssets(t *testing.T) {
	s := New("1.0.0", nil)
	for _, assets := range []string{"", `{"name":"checksums.txt"}`,
		fmt.Sprintf(`{"name":%q,"size":99}`, archiveName("2.0.0")),
		fmt.Sprintf(`{"name":"checksums.txt"},{"name":%q,"size":%d}`, archiveName("2.0.0"), maxArchive+1),
		`{"name":"checksums.txt"},{"name":"kamacu_2.0.0_elsewhere.tar.gz","size":99}`} {
		s.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			return response(`{"tag_name":"v2.0.0","assets":[` + assets + `]}`), nil
		})
		if _, r, err := s.latest(t.Context(), s.status); err == nil || r != nil {
			t.Fatalf("offered incomplete release: %+v %v", r, err)
		}
	}
}

func TestRedirects(t *testing.T) {
	for _, raw := range []string{"http://github.com/download", "https://github.com.example.com/download", "https://example.com", "https://user@github.com"} {
		req, _ := http.NewRequest("GET", raw, nil)
		if checkRedirect(req, nil) == nil {
			t.Errorf("allowed redirect to %s", raw)
		}
	}
	req, _ := http.NewRequest("GET", "https://release-assets.githubusercontent.com/object", nil)
	if checkRedirect(req, nil) != nil || checkRedirect(req, make([]*http.Request, 5)) == nil {
		t.Fatal("expected a bounded GitHub release redirect")
	}
}

func archive(t *testing.T, data string, headers ...tar.Header) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range headers {
		if h.Typeflag != tar.TypeSymlink {
			h.Size = int64(len(data))
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size != 0 {
			if _, err := io.WriteString(tw, data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestExtractOnlyRegularKamacu(t *testing.T) {
	h := tar.Header{Name: "kamacu", Typeflag: tar.TypeReg}
	valid := archive(t, "file", h)
	for _, data := range []string{
		"not gzip", valid[:len(valid)-1], archive(t, "file", tar.Header{Name: "../kamacu"}), archive(t, "file", h, h),
		archive(t, "", tar.Header{Name: "kamacu", Typeflag: tar.TypeSymlink, Linkname: "other"}),
		archive(t, "", h),
	} {
		if err := extract(strings.NewReader(data), filepath.Join(t.TempDir(), "bin"), 0755); err == nil {
			t.Fatal("accepted invalid archive")
		}
	}
}

const script = "#!/bin/sh\n[ \"$*\" = --version ] || exit 1\necho 1.10.0\n"

func testService(t *testing.T, restart func(Replacement) error) *Service {
	t.Helper()
	s := New("1.9.9", restart)
	s.path = filepath.Join(t.TempDir(), "kamacu")
	if err := os.WriteFile(s.path, []byte("old"), 0700); err != nil {
		t.Fatal(err)
	}
	s.original, _ = os.Stat(s.path)
	return s
}

func waitStatus(t *testing.T, s *Service, stage string) Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		status := s.Status(t.Context())
		if status.Stage == stage {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected %s, got %+v", stage, status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestManualCheckBypassesCacheAndSharesResults(t *testing.T) {
	ctx := t.Context()
	s := testService(t, func(Replacement) error { t.Error("check restarted the server"); return nil })
	var calls atomic.Int32
	finish := make(chan struct{})
	s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != latestURL || req.Method != "GET" {
			t.Errorf("check requested %v", req)
		}
		switch calls.Add(1) {
		case 1, 4:
			return response(`{"tag_name":"v1.9.9"}`), nil
		case 2:
			return response(fmt.Sprintf(`{"tag_name":"v1.10.0","body":"Changes","assets":[{"name":"checksums.txt"},{"name":%q,"size":99}]}`, archiveName("1.10.0"))), nil
		case 3:
			select {
			case <-finish:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		default:
			t.Error("unexpected release lookup")
			return response(""), nil
		}
	})
	first := waitStatus(t, s, "idle")
	if !first.AutomaticChecks || first.DisabledReason != "" || first.LatestVersion != first.Current ||
		first.Release != nil || first.LastCheckedAt.IsZero() || first.CheckError != "" ||
		s.nextCheck.Sub(first.LastCheckedAt) != time.Hour {
		t.Fatalf("initial check: %+v", first)
	}
	if st := s.Status(ctx); st.Stage != "idle" || calls.Load() != 1 {
		t.Fatalf("ignored cache: %+v", st)
	}
	if st := s.Check(ctx); st.Stage != "checking" {
		t.Fatalf("cached check did not refresh: %+v", st)
	}
	offer := waitStatus(t, s, "idle")
	if offer.Release == nil || offer.Release.Notes != "Changes" || offer.LatestVersion != "1.10.0" ||
		!offer.LastCheckedAt.After(first.LastCheckedAt) || calls.Load() != 2 {
		t.Fatalf("manual offer: %+v", offer)
	}
	// With an existing offer, expose progress and join the same request even
	// when another tab asks for a manual refresh.
	for range 5 {
		if st := s.Check(ctx); st.Stage != "checking" || st.Release != offer.Release || s.Status(ctx).Stage != "checking" {
			t.Fatalf("refresh with an offer: %+v", st)
		}
	}
	if _, err := s.Start(ctx, offer.Release.Version); err == nil {
		t.Fatal("started an installation during a check")
	}
	close(finish)
	failed := waitStatus(t, s, "idle")
	if !strings.Contains(failed.CheckError, "503") || failed.Error != "" || failed.Release != offer.Release ||
		!failed.LastCheckedAt.After(offer.LastCheckedAt) || calls.Load() != 3 {
		t.Fatalf("lookup failure lost the cached offer: %+v", failed)
	}
	if st := s.Check(ctx); st.Stage != "checking" || st.CheckError != "" {
		t.Fatalf("could not retry immediately: %+v", st)
	}
	current := waitStatus(t, s, "idle")
	if current.CheckError != "" || current.Release != nil || current.LatestVersion != current.Current ||
		!current.LastCheckedAt.After(failed.LastCheckedAt) || calls.Load() != 4 {
		t.Fatalf("stale offer after retry: %+v", current)
	}
	if _, err := s.Start(ctx, offer.Release.Version); err == nil {
		t.Fatal("started a withdrawn update")
	}
}

func TestUpdateCachesAndPinsRelease(t *testing.T) {
	ctx := t.Context()
	restarted := make(chan Replacement, 1)
	s := testService(t, func(r Replacement) error { restarted <- r; return nil })
	payload := archive(t, script, tar.Header{Name: "README.md"}, tar.Header{Name: "kamacu"})
	asset := archiveName("1.10.0")
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
	var checks atomic.Int32
	start := make(chan struct{})
	s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case latestURL:
			checks.Add(1)
			return response(fmt.Sprintf(`{"tag_name":"v1.10.0","body":"What's new","assets":[{"name":"checksums.txt"},{"name":%q,"browser_download_url":"https://unexpected.invalid","size":%d,"digest":"sha256:%s"}]}`, asset, len(payload), digest)), nil
		case downloads + "1.10.0/checksums.txt":
			return response(digest + "  " + asset + "\n"), nil
		case downloads + "1.10.0/" + asset:
			select {
			case <-start:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return response(payload), nil
		}
		t.Errorf("unexpected download %s", req.URL)
		return response(""), nil
	})
	if s.Status(ctx).Stage != "checking" {
		t.Fatal("initial status should return without waiting")
	}
	if st := waitStatus(t, s, "idle"); st.Release == nil || st.Release.Notes != "What's new" {
		t.Fatalf("missing release: %+v", st)
	}
	for i := 0; i < 10; i++ {
		s.Status(ctx)
	}
	if checks.Load() != 1 {
		t.Fatalf("checked %d times", checks.Load())
	}
	if _, err := s.Start(ctx, "1.11.0"); err == nil {
		t.Fatal("unoffered version accepted")
	}
	if st, err := s.Start(ctx, "1.10.0"); err != nil || st.Stage != "downloading" {
		t.Fatalf("start: %+v %v", st, err)
	}
	if _, err := s.Start(ctx, "1.10.0"); err == nil {
		t.Fatal("concurrent update accepted")
	}
	if st := s.Check(ctx); st.Stage != "downloading" || checks.Load() != 1 {
		t.Fatalf("refresh interrupted an installation: %+v", st)
	}
	close(start)
	select {
	case swap := <-restarted:
		old, err := os.ReadFile(swap.Backup)
		if err != nil || string(old) != "old" || swap.Version != "1.10.0" {
			t.Fatalf("backup: %q %+v %v", old, swap, err)
		}
		if err := swap.Commit(); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("never restarted: %+v", s.Status(ctx))
	}
	if st := s.Status(ctx); st.Stage != "restarting" || st.Downloaded != int64(len(payload)) {
		t.Fatalf("status: %+v", st)
	}
	next, err := os.ReadFile(s.path)
	if err != nil || string(next) != script {
		t.Fatalf("binary: %q %v", next, err)
	}
	info, err := os.Stat(s.path)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("installation mode: %v %v", info, err)
	}
}

func TestInstallFailuresPreserveOriginal(t *testing.T) {
	for _, tc := range []string{"missing checksum", "duplicate checksum", "bad checksum", "bad digest", "short", "version", "changed", "restart", "network"} {
		t.Run(tc, func(t *testing.T) {
			restarts := 0
			s := testService(t, func(Replacement) error { restarts++; return errors.New("supervisor gone") })
			command := script
			if tc == "version" {
				command = strings.Replace(command, "1.10.0", "1.9.9", 1)
			}
			payload := archive(t, command, tar.Header{Name: "kamacu"})
			r := &Release{Version: "1.10.0", Size: int64(len(payload))}
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
			manifest := digest + "  " + archiveName(r.Version) + "\n"
			want := "old"
			switch tc {
			case "missing checksum":
				manifest = digest + "  unrelated\n"
			case "duplicate checksum":
				manifest += manifest
			case "bad checksum":
				manifest = strings.Replace(manifest, digest, strings.Repeat("0", 64), 1)
			case "bad digest":
				r.digest = "sha256:" + strings.Repeat("0", 64)
			case "short":
				payload = payload[:len(payload)-1]
			case "changed":
				want = "other install"
				if err := os.WriteFile(s.path+".manual", []byte(want), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(s.path+".manual", s.path); err != nil {
					t.Fatal(err)
				}
			}
			s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if tc == "network" {
					return nil, errors.New("offline")
				}
				if strings.HasSuffix(req.URL.Path, "/checksums.txt") {
					return response(manifest), nil
				}
				return response(payload), nil
			})
			if err := s.install(t.Context(), r); err == nil {
				t.Fatal("expected update failure")
			}
			if (tc == "restart") != (restarts == 1) {
				t.Fatalf("unexpected restart count %d", restarts)
			}
			data, err := os.ReadFile(s.path)
			if err != nil || string(data) != want {
				t.Fatalf("installed %q: %v", data, err)
			}
			entries, err := os.ReadDir(filepath.Dir(s.path))
			if err != nil || len(entries) != 1 {
				t.Fatalf("left temporary files: %v %v", entries, err)
			}
		})
	}
}

func TestFailedCheckBacksOffAndAllowsRetry(t *testing.T) {
	s := New("1.9.9", nil)
	var checks atomic.Int32
	s.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		if checks.Add(1) == 1 {
			return nil, context.DeadlineExceeded
		}
		return response(`{"tag_name":"v1.9.9"}`), nil
	})
	before := time.Now()
	s.Status(t.Context())
	st := waitStatus(t, s, "idle")
	if st.Release != nil || st.Error != "" || !strings.Contains(st.CheckError, "reach GitHub") ||
		st.LastCheckedAt.Before(before) || s.nextCheck.Sub(st.LastCheckedAt) != 15*time.Minute {
		t.Fatalf("unexpected status %+v or retry %v", st, s.nextCheck)
	}
	if s.Status(t.Context()).Stage != "idle" || checks.Load() != 1 {
		t.Fatal("automatic check ignored failure backoff")
	}
	s.nextCheck = time.Now().Add(-time.Second)
	st = waitStatus(t, s, "idle")
	if st.CheckError != "" || st.LatestVersion != st.Current || checks.Load() != 2 || s.nextCheck.Sub(st.LastCheckedAt) != time.Hour {
		t.Fatalf("automatic checks did not recover: %+v", st)
	}
}
