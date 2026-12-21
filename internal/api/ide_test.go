package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenIDE(t *testing.T) {
	srv, _, _ := newDiffServer(t)
	id, root := provisionTaskWithWorktree(t, srv, gitRepoWithCommit(t))
	home := t.TempDir()
	log := filepath.Join(home, "launch.log")
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("DISPLAY", ":test")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("PATH", bin)
	t.Setenv("VISUAL", "idea --ignored")
	t.Setenv("EDITOR", "")
	t.Setenv("LAUNCH_LOG", log)
	launcher := filepath.Join(bin, "idea")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$LAUNCH_LOG\"\n"
	if err := os.WriteFile(launcher, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	getEditor := func() map[string]any {
		_, all := doJSON(t, "GET", srv.URL+"/api/settings", nil)
		return all["ide_editor"].(map[string]any)
	}
	entry := getEditor()
	if entry["value"] != "auto" || entry["local_launch"] != true || entry["detected"].([]any)[0] != "jetbrains" {
		t.Fatal(entry)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("detection ran an editor")
	}

	endpoint := fmt.Sprintf("http://localhost:7333/api/tasks/%d/open-ide", id)
	launch := func(body string, alter func(*http.Request), want int) {
		t.Helper()
		req := httptest.NewRequest("POST", endpoint, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:23456"
		req.Header.Set("Origin", "http://localhost:7333")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if alter != nil {
			alter(req)
		}
		rec := httptest.NewRecorder()
		srv.Config.Handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("open %s = %d, want %d: %s", body, rec.Code, want, rec.Body.String())
		}
	}
	const folder = `{"editor":"jetbrains"}`
	for _, alter := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Sec-Fetch-Site") },
		func(r *http.Request) { r.Header.Set("Origin", "https://example.com") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Set("X-Forwarded-Host", "tunnel.example") },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.1:80" },
		func(r *http.Request) { r.Host = "other.example" },
	} {
		launch(folder, alter, 403)
	}
	t.Setenv("SSH_CONNECTION", "active")
	launch(folder, nil, 403)
	t.Setenv("SSH_CONNECTION", "")
	launch(`{"editor":"vscode"}`, nil, 409)
	launch(`{"editor":"custom"}`, nil, 409)
	launch(`{"editor":"jetbrains","file":"../outside","line":2}`, nil, 400)
	launch(`{"editor":"jetbrains","file":"/etc/passwd","line":2}`, nil, 400)
	launch(`{"editor":"jetbrains","file":"file.txt","line":-1}`, nil, 400)
	launch(`{"editor":"jetbrains","file":"missing","line":42}`, nil, 404)
	if err := os.Symlink(launcher, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	launch(`{"editor":"jetbrains","file":"link","line":1}`, nil, 404)
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("editor launched before authorization")
	}

	filename := "file with $ and ;.go"
	if err := os.WriteFile(filepath.Join(root, filename), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	launch(folder, nil, 202)
	launch(`{"editor":"jetbrains","file":"file with $ and ;.go","line":17}`, nil, 202)
	set := func(key, value string) {
		status, _ := doJSON(t, "PUT", srv.URL+"/api/settings/"+key, map[string]string{"value": value})
		if status != 200 {
			t.Fatal(status)
		}
	}
	set("ide_ssh_host", "home")
	launch(folder, nil, 409)
	set("ide_ssh_host", "")
	set("ide_editor", "cursor")
	launch(folder, nil, 409)
	if err := os.WriteFile(filepath.Join(bin, "code"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	entry = getEditor()
	if entry["value"] != "cursor" || len(entry["detected"].([]any)) < 2 {
		t.Fatal(entry)
	}
	got, err := os.ReadFile(log)
	if want := root + "\n--line\n17\n" + filepath.Join(root, filename) + "\n"; err != nil || string(got) != want {
		t.Fatalf("got %q (%v), want %q", got, err, want)
	}
}
