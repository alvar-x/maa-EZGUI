package maa

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

func must(test *testing.T, err error) {
	test.Helper()
	if err != nil {
		test.Fatal(err)
	}
}

func steps(names ...string) []domain.CompiledStep {
	var compiled []domain.CompiledStep
	for index, name := range names {
		compiled = append(compiled, domain.CompiledStep{MAAType: name, Ordinal: index + 1})
	}
	return compiled
}

func TestStepParserDuplicatesAndConcurrentLogs(test *testing.T) {
	compiled := steps("Award", "Award", "Fight", "Fight")
	var events []domain.StepEvent
	parser := NewStepParser(compiled, func(event domain.StepEvent) {
		if event.Kind != domain.StepEventLogLine {
			events = append(events, event)
		}
	})
	var streams sync.WaitGroup
	streams.Go(func() {
		for range 100 {
			parser.Consume("other information")
		}
	})
	streams.Go(func() {
		for _, step := range compiled {
			parser.Consume("[INFO] \x1b[32m" + step.MAAType + " Start\x1b[0m\r")
			parser.Consume(step.MAAType + " Completed")
		}
	})
	streams.Wait()
	result := parser.Outcome()
	if result.DegradedParse || result.CompletedCnt != 4 || len(events) != 8 {
		test.Fatal(result, events)
	}
	for index, row := range result.StepResults {
		if row.Status != domain.StepSucceeded || row.Ordinal != index+1 || events[2*index].Ordinal != index+1 || events[2*index+1].Ordinal != index+1 || row.StartedAt == nil || row.FinishedAt == nil {
			test.Fatal(row)
		}
	}
}

func TestStepParserHonestFallback(test *testing.T) {
	for _, line := range []string{"Award Start", "Fight Completed", "Unmapped Start"} {
		parser := NewStepParser(steps("Fight", "Award"), nil)
		parser.Consume(line)
		parser.Consume("Fight Start")
		parser.Consume("Fight Completed")
		outcome := parser.Outcome()
		if !outcome.DegradedParse || outcome.CompletedCnt != 0 {
			test.Fatal(outcome)
		}
		for _, row := range outcome.StepResults {
			if row.Confidence != domain.ConfidenceDegraded || row.Status != domain.StepUnknown {
				test.Fatal(row)
			}
		}
	}
	parser := NewStepParser(steps("Fight", "Award"), nil)
	for _, line := range []string{"Fight Start", "Fight Error", "Award Start", "Award Stopped"} {
		parser.Consume(line)
	}
	outcome := parser.Outcome()
	if outcome.StepResults[0].Status != domain.StepFailed || outcome.StepResults[1].Status != domain.StepStopped {
		test.Fatal(outcome)
	}
}

type blockedNetwork struct{ calls atomic.Int32 }

func (network *blockedNetwork) RoundTrip(*http.Request) (*http.Response, error) {
	network.calls.Add(1)
	return nil, errors.New("unexpected outbound request")
}

func TestFrozenMirrorPinnedOffline(test *testing.T) {
	dir := test.TempDir()
	path := filepath.Join(dir, "tasks.json")
	must(test, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"hot_update":{"resource/tasks.json":"tasks.json"}}`), 0600))
	must(test, os.WriteFile(path, []byte("frozen"), 0600))
	must(test, os.WriteFile(filepath.Join(dir, "private"), []byte("private"), 0600))
	original := http.DefaultTransport
	blocked := &blockedNetwork{}
	http.DefaultTransport = blocked
	defer func() { http.DefaultTransport = original }()
	mirror, err := NewFrozenMirror(dir)
	must(test, err)
	defer mirror.Close()
	if !strings.HasPrefix(mirror.URL, "http://127.0.0.1:") {
		test.Fatal(mirror.URL)
	}
	must(test, os.WriteFile(path, []byte("changed"), 0600))
	client := &http.Client{Transport: &http.Transport{}}
	request := func(route, tag string, status int) string {
		test.Helper()
		req, err := http.NewRequestWithContext(test.Context(), "GET", mirror.URL+route, nil)
		must(test, err)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		response, err := client.Do(req)
		must(test, err)
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		must(test, err)
		if response.StatusCode != status || (status == 200 && string(data) != "frozen") {
			test.Fatalf("%s: %d %q", route, response.StatusCode, data)
		}
		return response.Header.Get("ETag")
	}
	tag := request("/resource/tasks.json", "", 200)
	if tag == "" {
		test.Fatal("missing ETag")
	}
	request("/resource/tasks.json", tag, 304)
	for _, route := range []string{"/unknown", "/private", "/%2e%2e/private", "/resource/tasks.json/..", "/https://example.invalid/"} {
		request(route, "", 404)
	}
	if blocked.calls.Load() != 0 {
		test.Fatal("mirror attempted network fallback")
	}
}

func TestCLIPinsReleaseAndSanitizesEnvironment(test *testing.T) {
	root := test.TempDir()
	bundle := filepath.Join(root, "releases", "one")
	for _, dir := range []string{"bin", "data", "cache/resource/tasks"} {
		must(test, os.MkdirAll(filepath.Join(bundle, dir), 0700))
	}
	must(test, os.WriteFile(filepath.Join(bundle, "manifest.json"), []byte(`{}`), 0600))
	must(test, os.WriteFile(filepath.Join(bundle, "cache/resource/tasks/tasks.json"), []byte("tasks"), 0600))
	script := `#!/bin/sh
set -eu
test "$1" = --batch && test "$2" = run
test "$(cat "$3")" = '[[tasks]]'
test "$4" = --addr && test "$5" = 127.0.0.1:5555
test "$MAA_LOG" = info && test "$MAA_LOG_PREFIX" = Never
test "$TZ" = Asia/Shanghai
test -d "$MAA_STATE_DIR" && test -d "$MAA_DATA_DIR"
test -z "${http_proxy-}${https_proxy-}${HTTP_PROXY-}${HTTPS_PROXY-}${HOST_SECRET-}"
grep -q 'auto_update = false' "$MAA_CONFIG_DIR/cli.toml"
grep -q 'api_url = "http://127.0.0.1:' "$MAA_CONFIG_DIR/cli.toml"
test "$(cat "$MAA_CACHE_DIR/resource/tasks/tasks.json")" = tasks
echo changed > "$MAA_CACHE_DIR/resource/tasks/tasks.json"
printf 'raw output\n'
printf '\033[31mFight Start\033[0m\nFight Completed' >&2
`
	must(test, os.WriteFile(filepath.Join(bundle, "bin/maa"), []byte(script), 0700))
	current := filepath.Join(root, "current")
	must(test, os.Symlink("releases/one", current))
	for _, key := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY", "HOST_SECRET"} {
		test.Setenv(key, "must-not-leak")
	}
	executor := NewCLIExecutor(CLIConfig{BundleRoot: root})
	id, err := executor.ActiveBundleID(test.Context())
	must(test, err)
	must(test, os.Remove(current))
	must(test, os.Symlink("releases/two", current))
	dir := test.TempDir()
	outcome, err := executor.Run(test.Context(), domain.ExecutionRequest{AttemptID: "pin", AttemptDir: dir, BundleID: id, Compiled: domain.CompiledTask{TOML: "[[tasks]]", Steps: steps("Fight")}}, nil)
	must(test, err)
	if outcome.CompletedCnt != 1 || outcome.StepResults[0].AttemptID != "pin" {
		test.Fatal(outcome)
	}
	if _, err := os.Stat(filepath.Join(dir, "cache")); !os.IsNotExist(err) {
		test.Fatal("attempt cache not removed", err)
	}
	for _, name := range []string{"input.toml", "state", "config"} {
		_, err := os.Stat(filepath.Join(dir, name))
		must(test, err)
	}
	for path, want := range map[string]string{filepath.Join(dir, "stdout.log"): "raw output\n", filepath.Join(dir, "stderr.log"): "\x1b[31mFight Start\x1b[0m\nFight Completed", filepath.Join(bundle, "cache/resource/tasks/tasks.json"): "tasks"} {
		data, err := os.ReadFile(path)
		must(test, err)
		if string(data) != want {
			test.Errorf("%s: got %q", path, data)
		}
	}
}

func TestUnmanagedDryRun(test *testing.T) {
	binary := filepath.Join(test.TempDir(), "maa")
	must(test, os.WriteFile(binary, []byte("#!/bin/sh\nset -eu\ntest \"$6\" = --dry-run\necho valid\n"), 0700))
	output, err := NewCLIExecutor(CLIConfig{SystemBinary: binary}).DryRun(test.Context(), "[[tasks]]")
	must(test, err)
	if strings.TrimSpace(output) != "valid" {
		test.Fatal(output)
	}
}

func TestMissingBinaryNoPanic(test *testing.T) {
	dir := test.TempDir()
	exec := NewCLIExecutor(CLIConfig{SystemBinary: filepath.Join(dir, "nonexistent-maa")})
	outcome, err := exec.Run(test.Context(), domain.ExecutionRequest{
		AttemptID:  "a1",
		AttemptDir: dir,
		Compiled:   domain.CompiledTask{TOML: "[[tasks]]", Steps: steps("Fight")},
	}, nil)
	if err == nil {
		test.Fatal("expected error for missing binary")
	}
	if outcome.ExitCode != -1 {
		test.Fatalf("expected ExitCode -1 when ProcessState is nil, got %d", outcome.ExitCode)
	}
}
