package settings

import (
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"kamacu/internal/ide"
)

// The browser may have editors that aren't installed on the server.
func AllowedEditors() []string {
	return slices.Concat([]string{"auto"}, ide.Presets(), []string{"custom", "none"})
}

var ideSSHHost = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9._-]*@)?[a-zA-Z0-9_][a-zA-Z0-9._-]*$`)

var ideSample = strings.NewReplacer("{path}", "/work", "{file}", "/work/main.go", "{line}", "1", "{host}", "dev")

func validateIDEURLTemplate(value string) error {
	if value == "" {
		return nil // Reset the template independently of the editor selection.
	}
	if len(value) > 2048 || strings.Contains(value, "\\") || strings.ContainsFunc(value, unicode.IsSpace) || strings.ContainsFunc(value, unicode.IsControl) {
		return errors.New("Enter an editor URL of up to 2048 bytes without spaces or backslashes.")
	}
	if !strings.Contains(value, "{path}") && !strings.Contains(value, "{file}") {
		return errors.New("Include {path} for the worktree or {file} for the selected file.")
	}
	sample := ideSample.Replace(value)
	if strings.ContainsAny(sample, "{}") {
		return errors.New("Use only {path}, {file}, {line} and {host} in the editor URL.")
	}
	// Require a literal desktop protocol. Do not let a placeholder choose
	// the scheme, navigate the browser to a website or evaluate a script.
	scheme, _, ok := strings.Cut(value, "://")
	u, err := url.Parse(sample)
	if !ok || err != nil || u.Scheme == "" || u.Scheme != strings.ToLower(scheme) {
		return errors.New("Use an editor URL such as vscode-insiders://file{file}:{line}.")
	}
	switch u.Scheme {
	case "javascript", "vbscript", "data", "blob", "file", "http", "https", "ftp", "about", "shell", "command":
		return errors.New("Use a desktop editor URL scheme.")
	}
	return nil
}
