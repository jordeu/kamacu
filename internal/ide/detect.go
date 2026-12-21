// Package ide discovers desktop editors without running any of the candidates.
package ide

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type product struct {
	id, launchers, folders, flatpaks string
}

// Order breaks ties when neither VISUAL nor EDITOR names an installed editor.
// The first launcher name is also the binary name in standalone installs.
var products = []product{
	{"jetbrains", "idea intellij-idea intellij-idea-community intellij-idea-ultimate", "idea intellij", "com.jetbrains.IntelliJ-IDEA-Community com.jetbrains.IntelliJ-IDEA-Ultimate"},
	{"vscode", "code", "vscode visual-studio-code vs-code", "com.visualstudio.code"},
	{"cursor", "cursor", "cursor", "com.cursor.Cursor"},
	{"windsurf", "windsurf", "windsurf", "com.codeium.Windsurf"},
	{"zed", "zed zeditor", "zed", "dev.zed.Zed"},
	{"pycharm", "pycharm pycharm-community pycharm-professional", "pycharm", "com.jetbrains.PyCharm-Community com.jetbrains.PyCharm-Professional"},
	{"goland", "goland", "goland", "com.jetbrains.GoLand"},
	{"webstorm", "webstorm", "webstorm", "com.jetbrains.WebStorm"},
	{"phpstorm", "phpstorm", "phpstorm", "com.jetbrains.PhpStorm"},
	{"rubymine", "rubymine", "rubymine", "com.jetbrains.RubyMine"},
	{"clion", "clion", "clion", "com.jetbrains.CLion"},
	{"rider", "rider", "rider jetbrains-rider", "com.jetbrains.Rider"},
	{"rustrover", "rustrover", "rustrover", "com.jetbrains.RustRover"},
	{"datagrip", "datagrip", "datagrip", "com.jetbrains.DataGrip"},
	{"dataspell", "dataspell", "dataspell", "com.jetbrains.DataSpell"},
}

func Presets() []string {
	var ids []string
	for _, p := range products {
		ids = append(ids, p.id)
	}
	return ids
}

type Installation struct {
	ID       string
	Launcher string // absolute executable, never supplied by a client
}

func Detect() []Installation {
	home, _ := os.UserHomeDir()
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local/share")
	}
	return detect("/", home, data, filepath.SplitList(os.Getenv("PATH")), os.Getenv("VISUAL"), os.Getenv("EDITOR"))
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func detect(system, home, data string, path []string, preferences ...string) []Installation {
	join := filepath.Join
	toolboxes := []string{join(data, "JetBrains/Toolbox"), join(home, "Library/Application Support/JetBrains/Toolbox")}
	bins := append(slices.Clone(path), join(home, ".local/bin"), join(system, "usr/local/bin"),
		join(system, "opt/homebrew/bin"), join(system, "snap/bin"), join(system, "var/lib/snapd/snap/bin"))
	roots := []string{join(system, "opt"), join(home, "opt"), join(home, ".local"), join(home, ".local/opt"),
		join(home, ".local/apps"), data, join(system, "Applications"), join(home, "Applications")}
	for _, toolbox := range toolboxes {
		bins = append(bins, join(toolbox, "scripts"))
		roots = append(roots, join(toolbox, "apps"))
	}

	// Ignore relative PATH entries and never search the task's working directory.
	found := make(map[string]string)
	commands := make(map[string]string)
	bins = append(bins, join(data, "flatpak/exports/bin"), join(system, "var/lib/flatpak/exports/bin"))
	for _, p := range products {
		names := strings.Fields(p.launchers + " " + p.flatpaks)
		names = append(names, names[0]+".sh")
		for _, name := range names {
			commands[name] = p.id
		}
		for _, dir := range bins {
			if !filepath.IsAbs(dir) {
				continue
			}
			for _, name := range names {
				if path := join(dir, name); executable(path) {
					found[p.id] = path
					break
				}
			}
			if found[p.id] != "" {
				break
			}
		}
	}

	// Standalone archives, macOS bundles and current Toolbox installs. Older
	// Toolbox versions used <product>/ch-<channel>/<build>/bin instead.
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			continue
		}
		entries, _ := os.ReadDir(root)
		for _, entry := range entries {
			if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			folder := strings.ReplaceAll(strings.ToLower(entry.Name()), " ", "-")
			for _, p := range products {
				if found[p.id] != "" || !matchesFolder(folder, p.folders) {
					continue
				}
				dir := join(root, entry.Name())
				found[p.id] = p.installation(dir, filepath.Base(root) == "apps")
			}
		}
	}

	var installed []Installation
	// Treat environment variables as hints only, never as commands.
	for _, pref := range preferences {
		if fields := strings.Fields(pref); len(fields) > 0 {
			id := commands[filepath.Base(strings.Trim(fields[0], "'\""))]
			if launcher := found[id]; launcher != "" {
				installed = append(installed, Installation{id, launcher})
				delete(found, id)
				break
			}
		}
	}
	for _, p := range products {
		if launcher := found[p.id]; launcher != "" {
			installed = append(installed, Installation{p.id, launcher})
		}
	}
	return installed
}

func matchesFolder(name, prefixes string) bool {
	for _, prefix := range strings.Fields(prefixes) {
		if name == prefix || strings.HasPrefix(name, prefix+"-") || strings.HasPrefix(name, prefix+".") {
			return true
		}
	}
	return false
}

func (p product) installation(dir string, toolbox bool) string {
	bin := strings.Fields(p.launchers)[0]
	paths := []string{"bin/" + bin, "bin/" + bin + ".sh", "Contents/Resources/app/bin/" + bin, "Contents/MacOS/" + bin, bin}
	switch p.id {
	case "zed":
		paths = append(paths, "Contents/MacOS/cli")
	case "cursor", "windsurf":
		paths = append(paths, "Contents/Resources/app/bin/code")
	}
	for _, rel := range paths {
		if path := filepath.Join(dir, rel); executable(path) {
			return path
		}
	}
	if toolbox {
		versions, _ := filepath.Glob(filepath.Join(dir, "ch-*", "*"))
		for _, version := range slices.Backward(versions) {
			if path := p.installation(version, false); path != "" {
				return path
			}
		}
	}
	return ""
}
