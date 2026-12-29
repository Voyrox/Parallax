package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/store"
	"github.com/Voyrox/Parallax/src/worker"
)

func Execute(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: parallax coordinator|worker|deploy|run|inspect|migrate|recover|nodes")
	}
	if args[0] == "coordinator" {
		return coordinator(ctx, args[1:])
	}
	if args[0] == "worker" {
		return runWorker(ctx, args[1:])
	}
	client := parallax.NewClient(env("PARALLAX_URL", "http://127.0.0.1:8080"))
	var result any
	var err error
	switch args[0] {
	case "deploy":
		if len(args) != 3 {
			return errors.New("usage: parallax deploy NAME FILE.wasm|FILE.js|FILE.ts|FILE.py")
		}
		var code []byte
		code, err = os.ReadFile(args[2])
		if err == nil {
			var language string
			switch strings.ToLower(filepath.Ext(args[2])) {
			case ".wasm":
				language = core.LanguageWasm
			case ".js", ".mjs":
				language = core.LanguageJavaScript
			case ".ts", ".mts":
				language = core.LanguageTypeScript
			case ".py":
				language = core.LanguagePython
			default:
				return errors.New("unsupported module file extension")
			}
			result, err = client.DeployLanguage(ctx, args[1], language, code)
		}
	case "run":
		if len(args) < 3 || len(args) > 4 {
			return errors.New("usage: parallax run MODULE INPUT_FILE [NODE]")
		}
		var input []byte
		input, err = os.ReadFile(args[2])
		node := ""
		if len(args) == 4 {
			node = args[3]
		}
		if err == nil {
			result, err = client.Submit(ctx, parallax.SubmitRequest{Module: args[1], Input: input, Node: node})
		}
	case "inspect":
		if len(args) != 2 {
			return errors.New("usage: parallax inspect JOB_ID")
		}
		result, err = client.Job(ctx, args[1])
	case "migrate", "recover":
		if len(args) != 3 {
			return errors.New("usage: parallax " + args[0] + " JOB_ID TARGET_NODE")
		}
		if args[0] == "migrate" {
			result, err = client.Migrate(ctx, args[1], args[2])
		} else {
			result, err = client.Recover(ctx, args[1], args[2])
		}
	case "nodes":
		if len(args) != 1 {
			return errors.New("usage: parallax nodes")
		}
		result, err = client.Nodes(ctx)
	default:
		return fmt.Errorf("unknown command: %s", args[0])
	}
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func coordinator(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("coordinator", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "coordinator listen address")
	dir := fs.String("data", "data", "persistent data directory")
	insecure := fs.Bool("allow-insecure-remote", false, "allow unauthenticated non-loopback connections")
	if err := fs.Parse(args); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if !*insecure && (ip == nil || !ip.IsLoopback()) && host != "localhost" {
		return errors.New("non-loopback bind requires --allow-insecure-remote; use only on trusted isolated networks")
	}
	s, err := store.Open(*dir)
	if err != nil {
		return err
	}
	defer s.Close()
	server := &http.Server{Addr: *listen, Handler: api.New(s), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	slog.Info("coordinator started", "listen", ln.Addr())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := server.Shutdown(stop)
		if err != nil {
			server.Close()
		}
		<-done
		return err
	}
}

func runWorker(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	id := fs.String("id", "", "worker ID")
	url := fs.String("url", env("PARALLAX_URL", "http://127.0.0.1:8080"), "coordinator URL")
	interval := fs.Duration("interval", 250*time.Millisecond, "poll interval")
	timeout := fs.Duration("step-timeout", 2*time.Second, "maximum step time")
	native := fs.Bool("allow-native-guest", false, "execute trusted JavaScript, TypeScript and Python with worker privileges")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *id == "" || *interval <= 0 || *timeout <= 0 || *interval+*timeout >= 15*time.Second {
		return errors.New("worker requires --id and positive interval + timeout below 15s")
	}
	w := worker.Worker{ID: *id, Client: parallax.NewClient(*url), Interval: *interval, StepTimeout: *timeout, AllowNativeGuest: *native}
	slog.Info("worker started", "id", *id)
	return w.Run(ctx)
}
