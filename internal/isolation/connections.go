package isolation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// These are server administrator settings, never request bodies, worker
// metadata, arguments, or settings returned by the browser API.
type connections struct {
	stamp  string
	Engine string `json:"engine"`
	Model  string `json:"model"`
	Key    string `json:"apiKey"`
	GitHub struct {
		Repository string `json:"repository"`
		Number     int    `json:"number"`
		Head       string `json:"head"`
		Token      string `json:"token"`
	} `json:"github"`
	AWS struct {
		Profile string `json:"profile"`
		Region  string `json:"region"`
		Account string `json:"account"`
		ARN     string `json:"arn"`
		Bucket  string `json:"bucket"`
		Prefix  string `json:"prefix"`
	} `json:"aws"`
	Packages []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
		Sum  string `json:"sha256"`
	} `json:"packages"`
}

// SQLite project IDs can be reused after deletion. Include the random
// project generation in the file identity so new owners get no old key.
func (p Plan) connectionFile() string {
	return fmt.Sprintf("%d-%s.json", p.Project, p.Generation)
}

func (m *Manager) connections(p Plan) (connections, error) {
	var c connections
	if !p.Access.Model && !p.Access.GitHub && !p.Access.AWS && !p.Access.Packages {
		return c, nil
	}
	path := filepath.Join(m.root, "connections")
	if !generation.MatchString(p.Generation) || !filepath.IsAbs(m.root) || checkPrivateDir(m.root) != nil || checkPrivateDir(path) != nil {
		return c, errors.New("connections require private Kamacu VM directories owned by the current user (0700)")
	}
	root, err := os.Open(path)
	if err != nil {
		return c, errors.New("configure the selected project connections in the private Kamacu VM directory first")
	}
	defer root.Close()
	f, err := openSource(root, p.connectionFile())
	if err != nil {
		return c, errors.New("missing private isolation connections file for this project")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || connectionStamp(st) == "" || st.Mode().Perm()&0077 != 0 || st.Size() > 256<<10 {
		return c, errors.New("project connections need a private file (0600, up to 256 KiB)")
	}
	dec := json.NewDecoder(io.LimitReader(f, (256<<10)+1))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
		return connections{}, errors.New("invalid isolation connections file")
	}
	// Fail closed if the file changed during parsing.
	after, err := f.Stat()
	if err != nil || connectionStamp(after) != connectionStamp(st) {
		return connections{}, errors.New("connection file changed while reading")
	}
	c.stamp = connectionStamp(st)
	// Only retain credentials associated with the enabled grants.
	if !p.Access.Model {
		c.Engine, c.Model, c.Key = "", "", ""
	}
	if !p.Access.GitHub {
		c.GitHub = connections{}.GitHub
	}
	if !p.Access.AWS {
		c.AWS = connections{}.AWS
	}
	if !p.Access.Packages {
		c.Packages = nil
	}
	if p.Access.Model && (p.Engine != c.Engine || !modelName.MatchString(c.Model) || c.Key == "" || strings.ContainsAny(c.Key, "\r\n")) {
		return c, errors.New("configure a pinned model and API key for the selected agent")
	}
	gh := c.GitHub
	if p.Access.GitHub && (!repoName.MatchString(gh.Repository) || gh.Number <= 0 || !commit.MatchString(gh.Head) || gh.Token == "" || strings.ContainsAny(gh.Token, "\r\n")) {
		return c, errors.New("configure a GitHub repository, pull request, head and scoped token")
	}
	aws := c.AWS
	if p.Access.AWS && (!safeName.MatchString(aws.Profile) || !safeName.MatchString(aws.Region) || !accountID.MatchString(aws.Account) || !strings.HasPrefix(aws.ARN, "arn:aws:sts::"+aws.Account+":assumed-role/") || !rolePrefix.MatchString(aws.ARN)) {
		return c, errors.New("configure a staging AWS identity with an explicit role ARN prefix")
	}
	if p.Access.AWS && (aws.Bucket != "" || aws.Prefix != "") && (!bucketName.MatchString(aws.Bucket) || !validPath(strings.TrimSuffix(aws.Prefix, "/")) || !strings.HasSuffix(aws.Prefix, "/") || strings.HasPrefix(aws.Prefix, "-")) {
		return c, errors.New("an S3 grant requires an explicit bucket and a nonempty directory prefix ending in /")
	}
	return c, nil
}

var (
	generation = regexp.MustCompile(`^[0-9a-f]{32}$`)
	rolePrefix = regexp.MustCompile(`^arn:aws:sts::[0-9]{12}:assumed-role/[a-zA-Z0-9_+=,.@-]{1,64}/$`)
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	modelName  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,99}$`)
	safeName   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	repoName   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]*/[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)
	commit     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	accountID  = regexp.MustCompile(`^[0-9]{12}$`)
)

func secureClient() *http.Client {
	return &http.Client{Transport: &http.Transport{DisableCompression: true, MaxIdleConnsPerHost: 2, ResponseHeaderTimeout: 100 * time.Second}, Timeout: 4 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Prefetch only public, explicitly pinned artifacts. No code, lockfile URL,
// installer hooks, PATH lookups or downloaded binaries run on the host.
func (m *Manager) packages(ctx context.Context, dir string, c connections) error {
	if len(c.Packages) == 0 || len(c.Packages) > 512 {
		return errors.New("select 1 to 512 pinned packages in the connection file")
	}
	var total int64
	for _, p := range c.Packages {
		u, err := url.Parse(p.URL)
		group, _, ok := strings.Cut(p.Name, "/")
		if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || !validPath(p.Name) || !ok || len(p.Sum) != 64 {
			return errors.New("invalid package manifest entry")
		}
		switch group + "@" + u.Host {
		case "go@proxy.golang.org", "wheels@files.pythonhosted.org", "npm@registry.npmjs.org", "gradle@repo.maven.apache.org", "gradle@downloads.gradle.org":
		default:
			return errors.New("package registry is outside the public allowlist")
		}
		req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
		if err != nil {
			return errors.New("invalid package request")
		}
		resp, err := m.client.Do(req)
		if err != nil {
			return errors.New("package registry unreachable")
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			return errors.New("package unavailable or redirected")
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, (64<<20)+1))
		resp.Body.Close()
		total += int64(len(data))
		if err != nil || len(data) > 64<<20 || total > maxBytes || fmt.Sprintf("%x", sha256.Sum256(data)) != p.Sum {
			return errors.New("package exceeds quota or failed integrity verification")
		}
		if _, err = copyFile(bytes.NewReader(data), filepath.Join(dir, p.Name), 0644, int64(len(data))); err != nil {
			return err
		}
	}
	return nil
}
