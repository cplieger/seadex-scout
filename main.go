// Command seadex-scout compares a Sonarr and Radarr library with SeaDex and
// offers SeaDex's releases to them as a feed.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/cplieger/go/process/command"
	"github.com/cplieger/go/process/health"
	"github.com/cplieger/seadex-scout/internal/app"
)

//go:generate sh scripts/describe.sh

// description is written by the build before this one (scripts/describe.sh).
//
//go:embed openapi.json
var description []byte

// buildVersion is the release's tag; the image build sets it.
var buildVersion string

// The ports inside the container; what is published is compose's part.
const (
	plainPort  = ":9118"
	httpsPort  = ":9443"
	healthPort = "127.0.0.1:9090"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string) int {
	conf := app.Config{
		Data: envOr("SEADEX_SCOUT_DATA", "/data"), Version: version(), Description: description,
		Plain: envOr("SEADEX_SCOUT_PLAIN", plainPort), HTTPS: envOr("SEADEX_SCOUT_HTTPS", httpsPort), Ops: envOr("SEADEX_SCOUT_OPS", healthPort),
		URL: os.Getenv("SEADEX_SCOUT_URL"), ProxySecret: os.Getenv("SEADEX_SCOUT_PROXY_SECRET"),
		Proxies: words(os.Getenv("SEADEX_SCOUT_PROXIES")), Home: words(os.Getenv("SEADEX_SCOUT_HOME_NETWORKS")),
		Log: slog.New(slog.NewJSONHandler(os.Stderr, nil)),
	}
	switch {
	case len(args) > 0 && args[0] == "health":
		return health.Command(ctx, os.Stderr, conf.Ops)
	case len(args) > 0 && args[0] == "-describe":
		return describe(ctx, conf, args[1:])
	case len(args) > 0:
		conf.Log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
		return command.Run(ctx, app.Commands(conf, os.Stdin, os.Stdout, os.Stderr), args)
	}
	slog.SetDefault(conf.Log)
	if err := serve(ctx, conf); err != nil {
		conf.Log.Error("seadex-scout ended", "error", err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, conf app.Config) error {
	a, err := app.Open(ctx, conf)
	if err != nil {
		return err
	}
	return errors.Join(a.Serve(ctx), a.Close())
}

// describe writes the description of the calls into a file. It opens an app
// in a folder of its own and runs nothing.
func describe(ctx context.Context, conf app.Config, args []string) int {
	set := flag.NewFlagSet("-describe", flag.ContinueOnError)
	if err := set.Parse(args); err != nil || set.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "seadex-scout -describe <file>")
		return 2
	}
	err := func() error {
		dir, err := os.MkdirTemp("", "seadex-scout")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir) //nolint:errcheck // a folder in the temporary files
		conf.Data, conf.Description, conf.Log = dir, nil, slog.New(slog.DiscardHandler)
		a, err := app.Open(ctx, conf)
		if err != nil {
			return err
		}
		text, err := a.Generate()
		if err == nil {
			err = os.WriteFile(filepath.Clean(set.Arg(0)), text, 0o600)
		}
		return errors.Join(err, a.Close())
	}()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func envOr(name, standard string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return standard
}

// words splits a list written with commas or spaces.
func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

// version names this build: the release's tag, else what Go recorded.
func version() string {
	if buildVersion != "" {
		return buildVersion
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "dev"
}
