package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// GuestMain is also used by the gh and aws links in the read-only tool
// bundle. There is deliberately no command to execute anything on the host.
func GuestMain(args []string) error {
	if os.Geteuid() != 1002 || len(args) == 0 {
		return errors.New("expected the SmolVM task user")
	}
	if err := os.Chdir("/storage/workspace"); err != nil {
		return err
	}
	switch args[0] {
	case "seed":
		if _, err := os.Stat(".git"); err == nil {
			return errors.New("refusing to overwrite an existing guest checkout")
		}
		for _, cmd := range [][]string{
			{"/bin/cp", "-R", "/opt/input/project/.", "."},
			{"/opt/tools/bin/git", "init", "-q", "--template=", "--initial-branch=task"},
			{"/opt/tools/bin/git", "config", "user.name", "Kamacu task"},
			{"/opt/tools/bin/git", "config", "user.email", "task@localhost"},
			{"/opt/tools/bin/git", "add", "--force", "--all", "--", "."},
			{"/opt/tools/bin/git", "commit", "-qm", "Filtered task snapshot", "--allow-empty"},
		} {
			c := exec.Command(cmd[0], cmd[1:]...)
			c.Stderr = os.Stderr
			if err := c.Run(); err != nil {
				return fmt.Errorf("prepare guest checkout: %w", err)
			}
		}
		return nil
	case "check":
		if _, err := os.Stat(".git/HEAD"); err != nil {
			return err
		}
		if _, err := os.Stat("/opt/tools/bin/bash"); err != nil {
			return err
		}
		if _, err := os.Stat("/dev/kvm"); !os.IsNotExist(err) {
			return errors.New("unexpected guest KVM device")
		}
		routes, err := os.ReadFile("/proc/net/route")
		if err != nil || len(strings.Split(strings.TrimSpace(string(routes)), "\n")) != 1 {
			return errors.New("unexpected guest network")
		}
		if f, err := os.CreateTemp("/opt/input", "test-"); err == nil {
			f.Close()
			os.Remove(f.Name())
			return errors.New("input volume is writable")
		}
		fmt.Print("ready")
		return nil
	case "relay":
		return relay()
	case "ping":
		conn, err := net.DialTimeout("tcp", guestAddress, time.Second)
		if err != nil {
			return err
		}
		return conn.Close()
	case "changes":
		return guestChanges()
	case "read":
		if len(args) != 2 || !validPath(args[1]) || sensitive(args[1]) {
			return errors.New("invalid request")
		}
		root, err := os.Open(".")
		if err != nil {
			return err
		}
		defer root.Close()
		f, err := openSource(root, args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxReview+1))
		if err != nil || len(b) > maxReview {
			return errors.New("file too large")
		}
		return json.NewEncoder(os.Stdout).Encode(b)
	case "run":
		return guestRun(args[1:])
	}
	return errors.New("unsupported guest operation")
}

const guestAddress = "127.0.0.1:17412"
const gateway = "http://" + guestAddress

func relay() error {
	// Loopback inside this guest only. The host independently validates
	// each request, even if a guest program completely bypasses this relay.
	t := &http.Transport{DisableKeepAlives: true, DisableCompression: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", "/run/kamacu/model.sock")
	}}
	s := http.Server{Addr: guestAddress, ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Scheme = "http"
		r.URL.Host = "model"
		r.RequestURI = ""
		resp, err := t.RoundTrip(r)
		if err != nil {
			http.Error(w, "model connection unavailable", 502)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(resp.StatusCode)
		buf := make([]byte, 16<<10)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 {
				if _, e := w.Write(buf[:n]); e != nil {
					return
				}
				w.(http.Flusher).Flush()
			}
			if err != nil {
				return
			}
		}
	})}
	return s.ListenAndServe()
}

// Local clients see a disposable placeholder. The selected model, allowed
// endpoints, authorization and spending limits are enforced on the host.
func guestRun(args []string) error {
	if len(args) != 5 {
		return errors.New("missing launch parameters")
	}
	engine, model, action, id, task := args[0], args[1], args[2], args[3], args[4]
	env := append(os.Environ(), "KAMACU_TASK_ID="+task, "PWD=/storage/workspace", "GIT_CEILING_DIRECTORIES=/storage",
		"GOROOT=/opt/tools/go", "GOTOOLCHAIN=local", "CGO_ENABLED=0",
		"GOPROXY=file:///opt/input/packages/go", "PIP_NO_INDEX=1", "PIP_FIND_LINKS=/opt/input/packages/wheels", "UV_OFFLINE=1", "UV_NO_INDEX=1", "UV_FIND_LINKS=/opt/input/packages/wheels", "UV_PYTHON_DOWNLOADS=never", "npm_config_offline=true", "npm_config_audit=false", "npm_config_update_notifier=false")
	var argv []string
	resume := action == "resume"
	switch engine {
	case "bash":
		argv = []string{"bash", "--noprofile", "--norc", "-i"}
	case "claude":
		env = append(env, "ANTHROPIC_API_KEY=kamacu-guest", "ANTHROPIC_BASE_URL="+gateway, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1")
		flag := "--session-id"
		if resume {
			flag = "--resume"
		}
		argv = []string{"claude", "--bare", "--no-chrome", "--model", model, flag, id}
	case "codex":
		env = append(env, "KAMACU_MODEL_KEY=kamacu-guest")
		argv = []string{"codex", "--no-alt-screen", "--no-daemon", "--model", model,
			"-c", `web_search="disabled"`,
			"-c", `model_provider="kamacu"`,
			"-c", `model_providers.kamacu={name="Kamacu", base_url="` + gateway + `/v1", wire_api="responses", env_key="KAMACU_MODEL_KEY"}`}
		if resume {
			argv = append(argv, "resume")
		} // task-private picker, never --last
	case "pi":
		dir := "/home/worker/.pi/agent"
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		providers := map[string]any{"kamacu": map[string]any{"baseUrl": gateway + "/v1", "api": "openai-completions", "apiKey": "kamacu-guest", "models": []map[string]string{{"id": model, "name": model}}}}
		if err := writeJSON(dir+"/models.json", map[string]any{"providers": providers}); err != nil {
			return err
		}
		flag := "--session-id"
		if resume {
			flag = "--session"
		}
		argv = []string{"pi", "--no-extensions", "--no-mcp", "--model", "kamacu/" + model, flag, id}
	case "opencode":
		provider := map[string]any{"npm": "@ai-sdk/openai-compatible", "name": "Kamacu",
			"options": map[string]string{"baseURL": gateway + "/v1", "apiKey": "kamacu-guest"},
			"models":  map[string]any{model: map[string]string{"name": model}}}
		config, _ := json.Marshal(map[string]any{"autoupdate": false, "enabled_providers": []string{"kamacu"}, "model": "kamacu/" + model, "small_model": "kamacu/" + model, "provider": map[string]any{"kamacu": provider}})
		env = append(env, "OPENCODE_CONFIG_CONTENT="+string(config), "OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_MODELS_FETCH=true", "OPENCODE_DISABLE_DEFAULT_PLUGINS=true")
		argv = []string{"opencode", "--model", "kamacu/" + model}
		if resume {
			return errors.New("open the task-local session picker inside OpenCode")
		}
	default:
		return errors.New("unknown guest agent")
	}
	// Smoke-test the same provider configuration without driving a TUI.
	// Only the opt-in VM tests use this mode, with an in-memory provider.
	if action == "probe" {
		switch engine {
		case "claude", "pi":
			argv = append(argv, "-p", "kamacu-ping")
		case "codex":
			argv = append(argv, "exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "kamacu-ping")
		case "opencode":
			argv = append([]string{"opencode", "run"}, append(argv[1:], "kamacu-ping")...)
		}
	}
	return syscall.Exec(filepath.Join("/opt/tools/bin", engine), argv, env)
}
