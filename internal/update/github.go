package update

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"

	"golang.org/x/mod/semver"
)

// The offline browser check substitutes its local release server at link time.
// Neither the environment nor API callers can change the release source.
var (
	latestURL = "https://api.github.com/repos/jordeu/kamacu/releases/latest"
	downloads = "https://github.com/jordeu/kamacu/releases/download/v"
)

const maxArchive = 128 << 20

func archiveName(version string) string {
	return fmt.Sprintf("kamacu_%s_%s_%s.tar.gz", version, runtime.GOOS, runtime.GOARCH)
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	host := req.URL.Hostname()
	if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil ||
		(host != "github.com" && host != "api.github.com" && !strings.HasSuffix(host, ".githubusercontent.com")) {
		return errors.New("unexpected release redirect")
	}
	return nil
}

func (s *Service) get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kamacu-updater")
	resp, err := s.client.Do(req)
	if err != nil {
		// Redirects can contain signed download URLs. Keep them out of logs
		// and out of errors sent to the browser.
		return nil, errors.New("Could not reach GitHub. Check your connection and try again.")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub returned HTTP %d. Try again later.", resp.StatusCode)
	}
	return resp.Body, nil
}

func (s *Service) read(ctx context.Context, url string, limit int64) ([]byte, error) {
	body, err := s.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("Could not read the GitHub release information.")
	}
	return data, nil
}

func (s *Service) latest(ctx context.Context, build Status) (string, *Release, error) {
	data, err := s.read(ctx, latestURL, 2<<20)
	if err != nil {
		return "", nil, err
	}
	var info struct {
		Tag        string `json:"tag_name"`
		Body       string `json:"body"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if json.Unmarshal(data, &info) != nil || info.Draft || info.Prerelease || !stable(info.Tag) {
		return "", nil, errors.New("GitHub did not return a valid stable Kamacu release. Try again later.")
	}
	version := info.Tag[1:]
	// A local build has no ordering against a release. It can still show the
	// stable tag even when no archive exists for the running platform.
	if !build.AutomaticChecks || semver.Compare(info.Tag, "v"+build.Current) <= 0 {
		return version, nil, nil
	}
	r := &Release{Version: version, Notes: strings.TrimSpace(info.Body)}
	var checksums bool
	for _, asset := range info.Assets {
		switch asset.Name {
		case "checksums.txt":
			checksums = true
		case archiveName(r.Version):
			r.Size = asset.Size
			r.digest = asset.Digest
		}
	}
	if !checksums || r.Size <= 0 || r.Size > maxArchive {
		return "", nil, errors.New("The GitHub release is missing a valid download or checksums for this platform. Try again later.")
	}
	return version, r, nil
}

func checksum(manifest []byte, name string) (string, error) {
	var hash string
	for line := range strings.SplitSeq(string(manifest), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != name {
			continue
		}
		if hash != "" {
			return "", errors.New("The release lists more than one checksum for Kamacu.")
		}
		hash = fields[0]
	}
	if b, err := hex.DecodeString(hash); err != nil || len(b) != 32 {
		return "", errors.New("The release has no valid SHA-256 checksum for Kamacu.")
	}
	return strings.ToLower(hash), nil
}
