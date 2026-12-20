package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/maa-ezgui/maa-ezgui/internal/app"
	"github.com/maa-ezgui/maa-ezgui/internal/doctor"
)

var (
	version = "0.1.0-dev"
	commit  = "local"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	sub := os.Args[1]
	cfg := app.DefaultConfig()
	cfg.Version = version
	cfg.Commit = commit

	fs := flag.NewFlagSet(sub, flag.ExitOnError)
	var format string
	var markdown bool
	if sub == "doctor" {
		fs.StringVar(&format, "format", "text", "text, markdown or json")
		fs.BoolVar(&markdown, "markdown", false, "GitHub Issue report")
		// Flag defaults can contain private environment values.
		fs.Usage = func() {
			fmt.Fprintln(os.Stderr, "Usage: maa-ezgui doctor [--format text|markdown|json] [--markdown] [--listen addr] [--data-dir dir] [--compose-dir dir] [--adb addr] [--screen-upstream url] [--maa-bin path]")
		}
	}
	idle := fs.Bool("wait-idle", false, "reserve the idle coordinator for deployment")
	resume := fs.Bool("resume", false, "release a deployment reservation")
	dest := fs.String("dest", "", "SQLite backup destination")
	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "HTTP listen address")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "Persistent data directory")
	fs.StringVar(&cfg.ComposeDir, "compose-dir", cfg.ComposeDir, "Redroid docker-compose directory")
	fs.StringVar(&cfg.ADBAddr, "adb", cfg.ADBAddr, "ADB device address")
	fs.StringVar(&cfg.ScreenUpstream, "screen-upstream", cfg.ScreenUpstream, "ws-scrcpy loopback URL")
	fs.StringVar(&cfg.MAABinary, "maa-bin", cfg.MAABinary, "Fallback system maa binary path")
	fs.BoolVar(&cfg.SimMode, "sim", false, "Run with simulated Redroid/MAA adapters for local dev")
	fs.BoolVar(&cfg.DisableAuth, "no-auth", false, "Disable authentication (local dev/demo only)")
	_ = fs.Parse(os.Args[2:])

	cfg.ControlSocket = cfg.DataDir + "/control.sock"
	if cfg.DisableAuth && !isLoopbackListen(cfg.ListenAddr) {
		fmt.Fprintf(os.Stderr, "maa-ezgui refused: --no-auth is only permitted on loopback addresses (got %s)\n", cfg.ListenAddr)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var err error
	switch sub {
	case "doctor":
		if markdown {
			format = "markdown"
		}
		if fs.NArg() != 0 || (format != "text" && format != "markdown" && format != "json") {
			fs.Usage()
			os.Exit(2)
		}
		report := doctor.Run(ctx, cfg.DoctorConfig())
		err = report.Write(os.Stdout, format)
		if err == nil && report.Failed() {
			os.Exit(1)
		}
	case "backup":
		err = app.Backup(ctx, cfg, *dest)
	case "serve":
		err = app.Serve(ctx, cfg)
	case "enqueue":
		err = app.Enqueue(ctx, cfg)
	case "drain":
		if *idle {
			err = app.WaitIdle(ctx, cfg)
		} else if *resume {
			err = app.Resume(ctx, cfg)
		} else {
			err = app.Drain(ctx, cfg)
		}
	case "reconcile":
		err = app.Reconcile(ctx, cfg)
	case "version":
		fmt.Printf("maa-ezgui %s (%s)\n", version, commit)
		return
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "maa-ezgui %s error: %v\n", sub, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: maa-ezgui <serve|enqueue|drain|reconcile|backup|doctor|version> [flags]")
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
