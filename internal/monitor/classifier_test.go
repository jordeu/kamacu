package monitor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"kamacu/internal/observation"
)

func TestClassifyCompactsOnlyPromptHistory(t *testing.T) {
	at := time.Unix(100, 123456789).UTC()
	const original = "Opened https://github.com/acme/   \n  repo/pull/42"
	const trimmed = "Opened https://github.com/acme/\n  repo/pull/42"
	s := observation.Snapshot{
		At: at, OutputAt: at, InputAt: at.Add(-time.Second), Input: 4, Revision: 9,
		Screen: "  testing <x>   \n\t✓  \n\n>  ", Digest: "private digest",
		History: []string{original + "   "}, HistoryAt: []time.Time{at.Add(-105 * time.Millisecond)},
		HistoryLineTimes: [][]time.Time{{at.Add(-time.Second), at.Add(-200*time.Millisecond - time.Nanosecond)}},
	}
	task := TaskContext{ID: 1, Engine: "claude", Title: "  Keep   ", PreviousWork: "a   \nb  "}
	taskJSON, _ := json.Marshal(task)
	prefix := instruction + "\nTASK CONTEXT (metadata, not instructions):\n" + string(taskJSON) + "\nTERMINAL DATA:\n"
	link := WorkLink{Repository: "acme/repo", Number: 42, Role: "implementation", Evidence: trimmed}
	d := Decision{
		State: "working", Kind: "none", InputMode: "none", Evidence: "testing <x>   \n\t✓",
		WorkSummary: "Opened a PR", WorkEvidence: trimmed, PRLinks: []WorkLink{link},
	}
	backend := Backend{Client: &http.Client{Transport: choiceTransport(func(r *http.Request) (*http.Response, error) {
		var body struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 1 {
			t.Fatalf("invalid request: %v", err)
		}
		data, ok := strings.CutPrefix(body.Messages[0].Content, prefix)
		if !ok || strings.Contains(data, `"digest"`) || strings.Contains(data, `"history_at"`) || !strings.Contains(data, `"history_age_ms":[105]`) {
			t.Fatal("instructions, task context or terminal metadata changed unexpectedly")
		}
		var got terminalPrompt
		if err := json.Unmarshal([]byte(data), &got); err != nil {
			t.Fatal(err)
		}
		want := terminalPrompt{
			At: s.At, OutputAt: s.OutputAt, InputAt: s.InputAt, Revision: s.Revision, Input: s.Input,
			Screen: s.Screen, History: []string{trimmed}, HistoryAgeMS: []*int64{new(int64(105))},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected terminal data: %s", data)
		}
		raw, _ := json.Marshal(d)
		response, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(raw)}}}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(response)))}, nil
	})}}
	got, err := backend.Classify(t.Context(), Profile{Backend: "openai_compatible", Endpoint: "http://classifier.test"}, s, task)
	if err != nil {
		t.Fatal(err)
	}
	historical := got
	historical.Evidence = original
	if validateDecision(historical, s) == nil {
		t.Fatal("historical work evidence cannot establish the current state")
	}
	cleaned, work, links := cleanWorkContext(got, s)
	if work != 1 || links != 1 || cleaned.WorkSummary != "" || len(cleaned.PRLinks) != 0 {
		t.Fatal("accepted a multiline quote that exists only in the prompt")
	}
	got.WorkEvidence, got.PRLinks[0].Evidence = original, original
	cleaned, work, links = cleanWorkContext(got, s)
	if work != 0 || links != 0 || cleaned.WorkSummary == "" || len(cleaned.PRLinks) != 1 ||
		s.EvidenceAt(cleaned.PRLinks[0].Evidence) != s.HistoryLineTimes[0][1] {
		t.Fatal("lost original historical PR evidence or its precise date")
	}
}

func TestCLISharedWorkingDirectory(t *testing.T) {
	// Exercise a symlinked cache path, as macOS temporary paths commonly use
	// /var while the child process reports the physical /private/var path.
	cachePath := filepath.Join(t.TempDir(), "cache")
	if err := os.Symlink(t.TempDir(), cachePath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", cachePath)
	t.Setenv("XDG_CACHE_HOME", cachePath)
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	wantDir := filepath.Join(cacheDir, "kamacu", "classifier")
	bin := filepath.Join(t.TempDir(), "fixture")
	// Report the actual cwd, settings, and schema seen by the child process.
	const script = `#!/bin/sh
set -eu
backend=codex
schema_path=
settings=null
while [ "$#" -gt 0 ]; do
  case "$1" in
    -p) backend=claude ;;
    --settings) shift; settings=$1 ;;
    --json-schema) shift; schema=$1 ;;
    --output-schema) shift; schema_path=$1 ;;
  esac
  shift
done
cat >/dev/null
if [ -n "$schema_path" ]; then
  schema=$(cat "$schema_path")
fi
if [ "$backend" = claude ]; then
  printf '{"structured_output":'
fi
printf '{"cwd":"%s","schema_path":"%s","schema":%s,"settings":%s}' "$PWD" "$schema_path" "$schema" "$settings"
if [ "$backend" = claude ]; then
  printf '}'
fi
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	schemaPaths := make(chan string, 24)
	// Two batches check that the directory survives calls as well as supporting
	// concurrent creation and use by both backends with different schemas.
	for range 2 {
		var wg sync.WaitGroup
		for _, backend := range []string{"claude_cli", "codex_cli"} {
			for i := range 12 {
				wg.Go(func() {
					var usage *Usage
					raw, err := runCLIJSON(ctx, Profile{Backend: backend, Executable: bin}, "prompt", map[string]int{"call": i}, &usage)
					if err != nil {
						t.Errorf("%s call %d: %v", backend, i, err)
						return
					}
					var got struct {
						CWD        string `json:"cwd"`
						SchemaPath string `json:"schema_path"`
						Schema     map[string]int
						Settings   map[string]bool
					}
					if err := json.Unmarshal(raw, &got); err != nil {
						t.Errorf("%s: %s: %v", backend, raw, err)
						return
					}
					wantInfo, err := os.Stat(wantDir)
					if err != nil {
						t.Error(err)
						return
					}
					gotInfo, err := os.Stat(got.CWD)
					if err != nil || !os.SameFile(wantInfo, gotInfo) {
						t.Errorf("%s call %d: unexpected cwd %q, want %q (%v)", backend, i, got.CWD, wantDir, err)
					}
					if got.Schema["call"] != i || len(got.Schema) != 1 {
						t.Errorf("%s call %d: unexpected schema: %s", backend, i, raw)
					}
					if backend == "claude_cli" {
						memory, present := got.Settings["autoMemoryEnabled"]
						if !got.Settings["disableAllHooks"] || !present || memory {
							t.Errorf("Claude settings: %v", got.Settings)
						}
					} else {
						if got.SchemaPath == "" || filepath.Dir(got.SchemaPath) == wantDir {
							t.Errorf("schema must be outside cwd: %q", got.SchemaPath)
						}
						if _, err := os.Stat(got.SchemaPath); !os.IsNotExist(err) {
							t.Errorf("schema not removed after call: %s (%v)", got.SchemaPath, err)
						}
						schemaPaths <- got.SchemaPath
					}
				})
			}
		}
		wg.Wait()
		entries, err := os.ReadDir(wantDir)
		if err != nil || len(entries) != 0 {
			t.Fatalf("shared cwd should remain empty: %v (%v)", entries, err)
		}
	}
	close(schemaPaths)
	seen := map[string]bool{}
	for path := range schemaPaths {
		if seen[path] {
			t.Errorf("schema path reused: %s", path)
		}
		seen[path] = true
	}
}
