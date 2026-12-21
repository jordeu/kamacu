package ide

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDetectEditors(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	bin := filepath.Join(root, "tools/bin")
	scan := func(prefs ...string) []Installation {
		return detect(root, home, filepath.Join(home, ".local/share"), []string{"", ".", "relative", bin}, prefs...)
	}
	add := func(path string, mode os.FileMode) string {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	add("tools/bin/idea", 0644)
	add("opt/code-server/bin/code", 0755)
	add("home/.local/vscode-empty/README", 0644)
	if got := scan(); len(got) != 0 {
		t.Fatal(got)
	}
	code := add("tools/bin/code", 0755)
	if got := scan(); !reflect.DeepEqual(got, []Installation{{"vscode", code}}) {
		t.Fatal(got)
	}
	idea := add("home/.local/share/JetBrains/Toolbox/scripts/idea", 0755)
	add("home/.local/opt/intellij-community-2026.3.2/bin/idea", 0755)
	add("Applications/Visual Studio Code.app/Contents/Resources/app/bin/code", 0755)
	add("tools/bin/evil", 0755)
	installed := []Installation{
		{"jetbrains", idea}, {"vscode", code},
		{"cursor", add("home/.local/bin/cursor", 0755)},
		{"windsurf", add("opt/Windsurf/bin/windsurf", 0755)},
		{"zed", add("home/.local/share/flatpak/exports/bin/dev.zed.Zed", 0755)},
		{"pycharm", add("snap/bin/pycharm-community", 0755)},
		{"goland", add("home/.local/share/JetBrains/Toolbox/apps/GoLand/ch-0/243.1/bin/goland.sh", 0755)},
		{"webstorm", add("Applications/WebStorm.app/Contents/MacOS/webstorm", 0755)},
		{"phpstorm", add("home/Library/Application Support/JetBrains/Toolbox/scripts/phpstorm", 0755)},
		{"rubymine", add("home/.local/share/JetBrains/Toolbox/apps/rubymine/bin/rubymine", 0755)},
		{"clion", add("home/Applications/CLion.app/Contents/MacOS/clion", 0755)},
		{"rider", add("var/lib/flatpak/exports/bin/com.jetbrains.Rider", 0755)},
		{"rustrover", add("opt/RustRover-2026.2/bin/rustrover", 0755)},
		{"datagrip", add("home/.local/opt/DataGrip-2026/bin/datagrip.sh", 0755)},
		{"dataspell", add("tools/bin/dataspell.sh", 0755)},
	}
	if got := scan("not-installed", "evil"); !reflect.DeepEqual(got, installed) {
		t.Fatalf("got %+v, want %+v", got, installed)
	}
	if got := scan("/usr/bin/code --wait", "idea"); got[0].ID != "vscode" || got[1].ID != "jetbrains" || len(got) != len(installed) {
		t.Fatal(got)
	}
	if got := scan("vi", "zed --wait"); got[0].ID != "zed" {
		t.Fatal(got)
	}
	if err := os.Remove(code); err != nil {
		t.Fatal(err)
	}
	if got := scan("code"); got[0].Launcher != filepath.Join(root, "Applications/Visual Studio Code.app/Contents/Resources/app/bin/code") {
		t.Fatal(got)
	}
}

func TestLauncherArguments(t *testing.T) {
	path := "/one directory/-a $name;.go"
	for _, tc := range []struct {
		id   string
		args []string
	}{
		{"vscode", []string{"--goto", path + ":12"}},
		{"cursor", []string{"--goto", path + ":12"}},
		{"windsurf", []string{"--goto", path + ":12"}},
		{"jetbrains", []string{"--line", "12", path}},
		{"pycharm", []string{"--line", "12", path}},
		{"zed", []string{path + ":12"}},
	} {
		app := Installation{ID: tc.id}
		if got := app.arguments(path, 12); !reflect.DeepEqual(got, tc.args) {
			t.Errorf("%s: %q", tc.id, got)
		}
		if got := app.arguments("/work tree", 0); !reflect.DeepEqual(got, []string{"/work tree"}) {
			t.Fatal(got)
		}
	}
}
