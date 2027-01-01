package maa

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

type CLIConfig struct {
	BundleRoot, SystemBinary, SystemDataDir, UserFilesDir, ADBAddress string
}

type CLIExecutor struct{ cfg CLIConfig }

var _ domain.MAAExecutor = (*CLIExecutor)(nil)

const unmanaged = "system"

// DefaultDataDir is the system CLI's per-user MaaCore and resource directory.
func DefaultDataDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(cmp.Or(os.Getenv("XDG_DATA_HOME"), filepath.Join(home, ".local/share")), "maa")
}

func NewCLIExecutor(cfg CLIConfig) *CLIExecutor {
	cfg.SystemBinary = cmp.Or(cfg.SystemBinary, "/usr/local/bin/maa")
	cfg.ADBAddress = cmp.Or(cfg.ADBAddress, "127.0.0.1:5555")
	if cfg.SystemDataDir == "" {
		cfg.SystemDataDir = DefaultDataDir()
	}
	return &CLIExecutor{cfg}
}

func (executor *CLIExecutor) ActiveBundleID(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if executor.cfg.BundleRoot == "" {
		return unmanaged, nil
	}
	root, err := filepath.Abs(executor.cfg.BundleRoot)
	if err != nil {
		return "", err
	}
	current := filepath.Join(root, "current")
	if _, err := os.Lstat(current); errors.Is(err, os.ErrNotExist) {
		return unmanaged, nil
	}
	resolved, err := filepath.EvalSymlinks(current)
	if err != nil {
		return "", err
	}
	releases, err := filepath.EvalSymlinks(filepath.Join(root, "releases"))
	if err != nil {
		return "", err
	}
	if filepath.Dir(resolved) != releases || filepath.Base(resolved) == unmanaged {
		return "", errors.New("invalid release target")
	}
	return filepath.Base(resolved), nil
}

func (executor *CLIExecutor) DryRun(ctx context.Context, toml string) (string, error) {
	dir, err := os.MkdirTemp("", "maa-dry-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	var output strings.Builder
	_, err = executor.Run(ctx, domain.ExecutionRequest{AttemptDir: dir, Compiled: domain.CompiledTask{TOML: toml}, DryRunOnly: true}, func(event domain.StepEvent) {
		if event.Kind == domain.StepEventLogLine && output.Len() < 65536 {
			output.WriteString(event.Line + "\n")
		}
	})
	return output.String(), err
}

func (executor *CLIExecutor) Run(ctx context.Context, req domain.ExecutionRequest, emit func(domain.StepEvent)) (domain.ExecutionOutcome, error) {
	failed := domain.ExecutionOutcome{ExitCode: -1, FailureClass: "setup"}
	if req.AttemptDir == "" {
		return failed, errors.New("missing attempt directory")
	}
	dir, err := filepath.Abs(req.AttemptDir)
	if err != nil {
		return failed, err
	}
	if req.BundleID == "" {
		req.BundleID, err = executor.ActiveBundleID(ctx)
		if err != nil {
			return failed, err
		}
	}
	config, cache, state := filepath.Join(dir, "config"), filepath.Join(dir, "cache"), filepath.Join(dir, "state")
	for _, path := range []string{config, cache, state} {
		if err := os.MkdirAll(path, 0700); err != nil {
			return failed, err
		}
	}
	if executor.cfg.UserFilesDir != "" {
		if absUserFiles, absErr := filepath.Abs(executor.cfg.UserFilesDir); absErr == nil {
			for _, sub := range []string{"infrast", "copilot", "ssscopilot", "tasks", "videos"} {
				src := filepath.Join(absUserFiles, sub)
				if info, statErr := os.Stat(src); statErr == nil && info.IsDir() {
					_ = os.Symlink(src, filepath.Join(config, sub))
				}
			}
		}
	}
	binary, data := executor.cfg.SystemBinary, executor.cfg.SystemDataDir
	var mirror *FrozenMirror
	if req.BundleID == unmanaged {
		mirror, err = cacheMirror(os.DirFS(cache), "")
	} else {
		if !filepath.IsLocal(req.BundleID) || filepath.Base(req.BundleID) != req.BundleID || req.BundleID == "." || executor.cfg.BundleRoot == "" {
			return failed, errors.New("invalid bundle ID")
		}
		defer os.RemoveAll(cache)
		bundle, absErr := filepath.Abs(filepath.Join(executor.cfg.BundleRoot, "releases", req.BundleID))
		if absErr != nil {
			return failed, absErr
		}
		binary, data = filepath.Join(bundle, "bin/maa"), filepath.Join(bundle, "data")
		source, openErr := os.OpenRoot(filepath.Join(bundle, "cache"))
		if openErr == nil {
			defer source.Close()
			if err := os.CopyFS(cache, source.FS()); err != nil {
				return failed, err
			}
		} else if !errors.Is(openErr, os.ErrNotExist) {
			return failed, openErr
		}
		mirror, err = NewFrozenMirror(bundle)
	}
	if err != nil {
		return failed, err
	}
	defer mirror.Close()
	cli := "[resource]\nauto_update = false\n[hot_update]\nauto_update = false\n"
	if mirror.HasFiles {
		cli += fmt.Sprintf("api_url = %q\n", mirror.URL)
	}
	if err := os.WriteFile(filepath.Join(config, "cli.toml"), []byte(cli), 0600); err != nil {
		return failed, err
	}
	adbAddr := cmp.Or(req.ADBAddress, executor.cfg.ADBAddress)
	profilesDir := filepath.Join(config, "profiles")
	if err := os.MkdirAll(profilesDir, 0700); err != nil {
		return failed, err
	}
	profile := fmt.Sprintf(`[connection]
preset = "ADB"
adb_path = "adb"
address = %q

[static_options]
cpu_ocr = true

[instance_options]
touch_mode = "ADB"
deployment_with_pause = false
adb_lite_enabled = false
kill_adb_on_exit = false
`, adbAddr)
	if err := os.WriteFile(filepath.Join(profilesDir, "default.toml"), []byte(profile), 0600); err != nil {
		return failed, err
	}
	input := filepath.Join(dir, "input.toml")
	if err := os.WriteFile(input, []byte(req.Compiled.TOML), 0600); err != nil {
		return failed, err
	}
	args := []string{"--batch", "run", input, "--addr", adbAddr}
	if req.DryRunOnly {
		args = append(args, "--dry-run")
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "TZ=Asia/Shanghai", "MAA_LOG=info", "MAA_LOG_PREFIX=Never", "MAA_DATA_DIR=" + data, "MAA_CONFIG_DIR=" + config, "MAA_CACHE_DIR=" + cache, "MAA_STATE_DIR=" + state}
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 3 * time.Second
	parser := NewStepParser(req.Compiled.Steps, emit)
	stdout, stderr := &lineWriter{parser: parser}, &lineWriter{parser: parser}
	for _, stream := range []*lineWriter{stdout, stderr} {
		name := "stdout.log"
		if stream == stderr {
			name = "stderr.log"
		}
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			return failed, err
		}
		defer file.Close()
		stream.raw = file
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	stdout.flush()
	stderr.flush()
	outcome := parser.Outcome()
	for index := range outcome.StepResults {
		outcome.StepResults[index].AttemptID = req.AttemptID
	}
	if cmd.ProcessState != nil {
		outcome.ExitCode = cmd.ProcessState.ExitCode()
	} else {
		outcome.ExitCode = -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ProcessState != nil {
			outcome.ExitCode = exitErr.ProcessState.ExitCode()
		}
	}
	switch {
	case ctx.Err() != nil:
		outcome.FailureClass = "cancelled"
		err = ctx.Err()
	case err != nil:
		outcome.FailureClass = "process"
	case outcome.ErrorCnt > 0 || outcome.FailureClass != "":
		outcome.FailureClass = "task"
		err = errors.New("MAA reported task failure")
	case !req.DryRunOnly && outcome.CompletedCnt < len(req.Compiled.Steps):
		outcome.FailureClass = "incomplete"
		err = errors.New("missing MAA step completion")
	}
	return outcome, err
}

type lineWriter struct {
	raw     io.Writer
	parser  *StepParser
	pending bytes.Buffer
}

func (stream *lineWriter) Write(data []byte) (int, error) {
	size, err := stream.raw.Write(data)
	if err != nil {
		return size, err
	}
	for len(data) > 0 {
		line, tail, complete := bytes.Cut(data, []byte{'\n'})
		if room := 65536 - stream.pending.Len(); room > 0 {
			stream.pending.Write(line[:min(room, len(line))])
		}
		if complete {
			stream.flush()
		}
		data = tail
	}
	return size, nil
}

func (stream *lineWriter) flush() {
	if stream.pending.Len() > 0 {
		stream.parser.Consume(stream.pending.String())
		stream.pending.Reset()
	}
}

// ResourceDir resolves the same base resources as a newly started run.
func (executor *CLIExecutor) ResourceDir(ctx context.Context) (string, error) {
	id, err := executor.ActiveBundleID(ctx)
	if err != nil {
		return "", err
	}
	if id == unmanaged {
		return filepath.Join(executor.cfg.SystemDataDir, "resource"), nil
	}
	return filepath.Join(executor.cfg.BundleRoot, "releases", id, "data", "resource"), nil
}
