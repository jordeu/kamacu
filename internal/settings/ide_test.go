package settings_test

import (
	"strings"
	"testing"

	"kamacu/internal/settings"
)

func TestValidateIDE(t *testing.T) {
	for _, tc := range []struct {
		key     string
		valid   []string
		invalid []string
	}{
		{settings.KeyIDEEditor, settings.AllowedEditors(), []string{"", "some-editor", "code ."}},
		{settings.KeyIDESSHHost,
			[]string{"", "laptop", "user@home-box", "dev_user@lab.example.org", "127.0.0.1"},
			[]string{"ssh://host", "-option", "user@", "a@b@c", "user:secret@host", "dev:2222", "host/dir", "box?x", "a\nb", strings.Repeat("x", 256)}},
		{settings.KeyIDEURLTemplate,
			[]string{"", "idea://open?file={file}&line={line}", "vscode-insiders://file{file}:{line}", "editor://open?root={path}&host={host}"},
			[]string{"https://example.com/{path}", "file://{file}", "jaVaScript://{file}", "data://{path}", "code {file}", "vscode://file", "vscode://file{file}:{unknown}", "bad://{file}{", "{host}://open{path}", "zed://file{file}\n", "editor://open{path}" + strings.Repeat("x", 2048)}},
	} {
		for _, value := range tc.valid {
			if err := settings.Validate(tc.key, value); err != nil {
				t.Errorf("valid %s %q: %v", tc.key, value, err)
			}
		}
		for _, value := range tc.invalid {
			if err := settings.Validate(tc.key, value); err == nil {
				t.Errorf("accepted invalid %s %q", tc.key, value)
			}
		}
	}
}
