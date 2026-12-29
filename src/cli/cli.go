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
	"strings"
	"time"

	parallax "github.com/Voyrox/Parallax/sdk/go"
	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/auth"
	certmgr "github.com/Voyrox/Parallax/src/cert"
	"github.com/Voyrox/Parallax/src/store"
	"github.com/Voyrox/Parallax/src/worker"
)

func Execute(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: parallax coordinator|worker|token|cert|storage|whoami|deploy|run|inspect|migrate|recover|migration|cancel-migration|nodes")
	}
	if args[0] == "coordinator" {
		return coordinator(ctx, args[1:])
	}
	if args[0] == "worker" {
		return runWorker(ctx, args[1:])
	}
	if args[0] == "token" {
		return token(args[1:])
	}
	if args[0] == "cert" {
		return certificate(args[1:])
	}
	if args[0] == "storage" {
		return storage(args[1:])
	}
	credential, err := readToken()
	if err != nil {
		return err
	}
	client, err := parallax.Connect(env("PARALLAX_URL", "http://127.0.0.1:8080"), credential)
	if err != nil {
		return err
	}
	var result any
	switch args[0] {
	case "whoami":
		result, err = client.Whoami(ctx)
	case "deploy":
		if len(args) != 3 {
			return errors.New("usage: parallax deploy NAME FILE.wasm|FILE.js|FILE.ts|FILE.py")
		}
		result, err = client.DeployFile(ctx, args[1], args[2])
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
	case "migration", "cancel-migration":
		if len(args) != 2 {
			return errors.New("usage: parallax " + args[0] + " JOB_ID")
		}
		if args[0] == "migration" {
			result, err = client.Migration(ctx, args[1])
		} else {
			result, err = client.CancelMigration(ctx, args[1])
		}
	case "migrate", "recover":
		if len(args) != 3 && len(args) != 4 {
			return errors.New("usage: parallax " + args[0] + " JOB_ID TARGET_NODE [REQUEST_ID]")
		}
		requestID := ""
		if len(args) == 4 {
			requestID = args[3]
		}
		result, err = client.RequestMigration(ctx, args[1], args[2], requestID, args[0] == "recover")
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
	insecure := fs.Bool("insecure-local", false, "disable auth on loopback only")
	cert := fs.String("tls-cert", "", "TLS certificate file")
	key := fs.String("tls-key", "", "TLS private key file")
	managed := fs.Bool("managed-tls", false, "use private CA and automatically renew the server certificate")
	if err := fs.Parse(args); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	local := (ip != nil && ip.IsLoopback()) || host == "localhost"
	if (*cert == "") != (*key == "") {
		return errors.New("provide both TLS certificate and key")
	}
	if *managed && *cert != "" {
		return errors.New("managed TLS cannot be combined with external TLS files")
	}
	if !local && (*insecure || (*cert == "" && !*managed)) {
		return errors.New("non-loopback coordinator requires authentication and TLS")
	}
	s, err := store.Open(*dir)
	if err != nil {
		return err
	}
	defer s.Close()
	var handler http.Handler
	if *insecure {
		handler = api.New(s)
		slog.Warn("local authentication disabled")
	} else {
		signer, err := auth.Open(*dir)
		if err != nil {
			return err
		}
		defer signer.Close()
		handler = api.New(s, signer)
	}
	server := &http.Server{Addr: *listen, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	if *managed {
		manager := certmgr.New(*dir)
		if err = manager.Ensure(); err != nil {
			return err
		}
		server.TLSConfig, err = manager.Config()
		if err != nil {
			return err
		}
		go func() {
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := manager.Ensure(); err != nil {
						slog.Error("TLS renewal", "error", err)
					}
				}
			}
		}()
	} else if *cert != "" {
		server.TLSConfig, err = certmgr.ReloadingConfig(*cert, *key)
		if err != nil {
			return err
		}
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	slog.Info("coordinator started", "listen", ln.Addr())
	done := make(chan error, 1)
	go func() {
		if server.TLSConfig != nil {
			done <- server.ServeTLS(ln, "", "")
		} else {
			done <- server.Serve(ln)
		}
	}()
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
	credential, err := readToken()
	if err != nil {
		return err
	}
	client, err := parallax.Connect(*url, credential)
	if err != nil {
		return err
	}
	identity, err := client.Whoami(ctx)
	if err != nil {
		return err
	}
	if identity.Role != "local" && (identity.Role != auth.Worker || identity.Subject != *id) {
		return errors.New("worker token must match worker ID")
	}
	w := worker.Worker{ID: *id, Client: client, Interval: *interval, StepTimeout: *timeout, AllowNativeGuest: *native}
	slog.Info("worker started", "id", *id)
	return w.Run(ctx)
}

func token(args []string) error {
	if len(args) > 0 && (args[0] == "list" || args[0] == "revoke") {
		action := args[0]
		fs := flag.NewFlagSet("token "+action, flag.ContinueOnError)
		dir := fs.String("data", "data", "coordinator data directory")
		id := fs.String("id", "", "credential ID")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("unexpected argument")
		}
		signer, err := auth.Open(*dir)
		if err != nil {
			return err
		}
		defer signer.Close()
		if action == "revoke" {
			if err = signer.Revoke(*id); err != nil {
				return err
			}
			fmt.Println("revoked", *id)
			return nil
		}
		list, err := signer.List()
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(list)
	}
	fs := flag.NewFlagSet("token", flag.ContinueOnError)
	dir := fs.String("data", "data", "coordinator data directory")
	role := fs.String("role", "operator", "operator or worker")
	subject := fs.String("subject", "", "operator name or exact worker ID")
	ttl := fs.Duration("ttl", 24*time.Hour, "token lifetime")
	if err := fs.Parse(args); err != nil {
		return err
	}
	signer, err := auth.Open(*dir)
	if err != nil {
		return err
	}
	defer signer.Close()
	raw, err := signer.Issue(*role, *subject, *ttl)
	if err != nil {
		return err
	}
	fmt.Println(raw)
	return nil
}

func readToken() (string, error) {
	if token := os.Getenv("PARALLAX_TOKEN"); token != "" {
		return token, nil
	}
	path := os.Getenv("PARALLAX_TOKEN_FILE")
	if path == "" {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return "", err
	}
	if len(raw) > 4096 {
		return "", errors.New("token file exceeds limit")
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", errors.New("empty token file")
	}
	return token, nil
}

func certificate(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: parallax cert init|renew|status --data DIR [--hosts DNS,IP]")
	}
	action := args[0]
	fs := flag.NewFlagSet("cert "+action, flag.ContinueOnError)
	dir := fs.String("data", "data", "coordinator data directory")
	hosts := fs.String("hosts", "", "comma-separated TLS DNS names or IPs")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected argument")
	}
	manager := certmgr.New(*dir)
	var names []string
	if *hosts != "" {
		names = strings.Split(*hosts, ",")
	}
	var err error
	switch action {
	case "init":
		err = manager.Init(names)
	case "renew":
		err = manager.Renew(names)
	case "status":
	default:
		return errors.New("unknown certificate command")
	}
	if err != nil {
		return err
	}
	status, err := manager.Status()
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(status)
}

func storage(args []string) error {
	if len(args) == 0 || (args[0] != "gc" && args[0] != "verify" && args[0] != "backup" && args[0] != "restore") {
		return errors.New("usage: parallax storage gc|verify|backup|restore --data DIR [--retain N] [--backup DIR] (coordinator stopped)")
	}
	fs := flag.NewFlagSet("storage "+args[0], flag.ContinueOnError)
	dir := fs.String("data", "data", "coordinator data directory")
	retain := fs.Int("retain", 10, "number of latest checkpoints to retain per job")
	backup := fs.String("backup", "", "backup directory")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected argument")
	}
	if args[0] == "backup" || args[0] == "restore" {
		if *backup == "" {
			return errors.New("--backup is required")
		}
		var result any
		var err error
		if args[0] == "backup" {
			result, err = store.Backup(*dir, *backup)
		} else {
			result, err = store.Restore(*backup, *dir)
		}
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	}
	s, err := store.Open(*dir)
	if err != nil {
		return err
	}
	defer s.Close()
	var result any
	if args[0] == "verify" {
		result, err = s.Verify()
	} else {
		result, err = s.GC(*retain)
	}
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}
