package doctor

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Only the probe layer touches the host. Never forward command output, HTTP
// bodies, environment values, paths or OS errors to the report.
type probes struct {
	os, arch   string
	memfd      func() bool
	read       func(string) ([]byte, error)
	stat       func(string) (fs.FileInfo, error)
	link       func(string) (string, error)
	free       func(string) (uint64, error)
	executable func(string) bool
	run        func(context.Context, string, ...string) (string, bool)
	tcp        func(context.Context, string) bool
	health     func(context.Context, string, string) bool
}

func local() probes {
	return probes{
		memfd: func() bool {
			fd, err := unix.MemfdCreate("maa-ezgui-doctor", unix.MFD_CLOEXEC)
			if err != nil {
				return false
			}
			return unix.Close(fd) == nil
		},
		os: runtime.GOOS, arch: runtime.GOARCH, read: os.ReadFile, stat: os.Lstat, link: os.Readlink,
		free: func(path string) (uint64, error) {
			var s syscall.Statfs_t
			err := syscall.Statfs(path, &s)
			return s.Bavail * uint64(s.Bsize), err
		},
		executable: func(name string) bool { _, err := exec.LookPath(name); return err == nil },
		run: func(ctx context.Context, name string, args ...string) (string, bool) {
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, name, args...)
			// No inherited credentials, remote Docker contexts or writable user configuration.
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=/proc/self", "DOCKER_CONFIG=/proc/self", "LC_ALL=C"}
			cmd.WaitDelay = time.Second
			out, err := cmd.Output()
			return string(out), err == nil
		},
		tcp: func(ctx context.Context, addr string) bool {
			d := net.Dialer{Timeout: time.Second}
			conn, err := d.DialContext(ctx, "tcp", addr)
			if err != nil {
				return false
			}
			conn.Close()
			return true
		},
		health: func(ctx context.Context, addr, path string) bool {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health/"+path, nil)
			if err != nil {
				return false
			}
			// A direct round trip neither follows redirects nor consults proxy settings.
			tr := http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: 2 * time.Second, DialContext: (&net.Dialer{Timeout: time.Second}).DialContext}
			resp, err := tr.RoundTrip(req)
			if err != nil {
				return false
			}
			resp.Body.Close()
			return resp.StatusCode == http.StatusOK
		},
	}
}

func (p probes) exists(path string) bool { _, err := p.stat(path); return err == nil }

func (p probes) available(path string) (uint64, error) {
	path = filepath.Clean(path)
	for {
		n, err := p.free(path)
		parent := filepath.Dir(path)
		if !errors.Is(err, fs.ErrNotExist) || parent == path {
			return n, err
		}
		path = parent
	}
}
