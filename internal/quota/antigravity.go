package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

var agyVersion = regexp.MustCompile(`\b[vV]?(\d+\.\d+\.\d+)\b`)

// Only call the dedicated quota command. Older CLIs might interpret an
// unknown subcommand as a prompt. Never start a login or a model session.
func fetchAntigravity(ctx context.Context, bin string) (Result, error) {
	version, err := runAgy(ctx, bin, "--version")
	if ctx.Err() != nil {
		return Result{}, errUnavailable
	}
	match := agyVersion.FindSubmatch(version)
	if err != nil || len(match) < 2 || semver.Compare("v"+string(match[1]), "v1.5.22") < 0 {
		return Result{}, errNoCredentials
	}
	if _, err := runAgy(ctx, bin, "login", "--status"); err != nil {
		if ctx.Err() != nil {
			return Result{}, errUnavailable
		}
		return Result{}, errNoCredentials
	}
	body, err := runAgy(ctx, bin, "usage", "--json")
	if err != nil {
		return Result{}, errUnavailable
	}
	return normalizeAntigravity(body)
}

// A signed-in CLI manages its own credentials. Discard stderr, never log
// stdout and avoid loading configuration from a project directory.
func runAgy(ctx context.Context, bin string, args ...string) ([]byte, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errUnavailable
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = home
	cmd.WaitDelay = 200 * time.Millisecond
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "KAMACU_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	var out quotaOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, errUnavailable
	}
	return out.buf.Bytes(), nil
}

type quotaOutput struct{ buf bytes.Buffer }

func (out *quotaOutput) Write(p []byte) (int, error) {
	if out.buf.Len()+len(p) > 1<<20 {
		return 0, errUnavailable
	}
	return out.buf.Write(p)
}

func normalizeAntigravity(body []byte) (Result, error) {
	var response struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						ID       string   `json:"id"`
						Window   string   `json:"window"`
						Fraction *float64 `json:"remaining_fraction"`
						Reset    string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(body, &response) != nil || response.Status != "SUCCESS" || response.Command.Name != "usage" {
		return Result{}, errUnavailable
	}
	var res Result
	for _, group := range response.Command.Data.Groups {
		// Antigravity can include separate limits for third-party models.
		// Only Gemini usage belongs in this panel.
		if !strings.HasPrefix(strings.ToLower(group.Name), "gemini") {
			continue
		}
		label := strings.TrimSuffix(group.Name, " Models")
		for _, b := range group.Buckets {
			if b.Fraction == nil || *b.Fraction < 0 || *b.Fraction > 1 || b.Window == "" || b.ID == "" {
				continue
			}
			window := b.Window
			if window == "weekly" {
				window = "7d"
			}
			res.Windows = append(res.Windows, Window{
				Key: b.ID, Label: label + " " + window,
				Utilization: 100 - *b.Fraction*100, ResetsAt: geminiReset(b.Reset),
			})
		}
	}
	if len(res.Windows) == 0 {
		return Result{}, errUnavailable
	}
	sort.Slice(res.Windows, func(i, j int) bool { return res.Windows[i].Key < res.Windows[j].Key })
	return res, nil
}
