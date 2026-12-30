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
	"github.com/Voyrox/Parallax/src/demo"
	"github.com/Voyrox/Parallax/src/scheduler"
	"github.com/Voyrox/Parallax/src/store"
	"github.com/Voyrox/Parallax/src/worker"
)

// version is set by the release build. Source builds use the default value.
var version = "dev"

func Execute(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: parallax version|demo|coordinator|worker|token|cert|storage|whoami|deploy|run|inspect|migrate|recover|migration|cancel-migration|nodes|node|drain|resume")
	}
	if args[0] == "version" {
		if len(args) != 1 {
			return errors.New("usage: parallax version")
		}
		_, err := fmt.Fprintln(os.Stdout, version)
		return err
	}
	if args[0] == "demo" {
		return runDemo(ctx, args[1:])
	}
	if args[0] == "coordinator" {
		return coordinator(ctx, args[1:])
	}
	if args[0] == "worker" {
		return runWorker(ctx, args[1:])
	}
	if args[0] == "token" {
		return token(ctx, args[1:])
	}
	if args[0] == "cert" {
		return certificate(args[1:])
	}
	if args[0] == "storage" {
		return storage(args[1:])
	}
	client, err := connect(env("PARALLAX_URL", "http://127.0.0.1:8080"))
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
	case "node", "drain", "resume":
		if len(args) != 2 {
			return errors.New("usage: parallax " + args[0] + " NODE")
		}
		switch args[0] {
		case "node":
			result, err = client.Node(ctx, args[1])
		case "drain":
			result, err = client.Drain(ctx, args[1])
		case "resume":
			result, err = client.Resume(ctx, args[1])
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
	insecure := fs.Bool("insecure-local", false, "disable auth on loopback only")
	cert := fs.String("tls-cert", "", "TLS certificate file")
	key := fs.String("tls-key", "", "TLS private key file")
	managed := fs.Bool("managed-tls", false, "use private CA and automatically renew the server certificate")
	config := scheduler.Default()
	fs.StringVar(&config.Placement, "placement", config.Placement, "least-jobs, round-robin or capacity")
	fs.BoolVar(&config.Auto, "auto-migrate", false, "automatically relocate overloaded workers")
	fs.BoolVar(&config.AutoRecover, "auto-recover", false, "automatically recover jobs from expired workers")
	fs.DurationVar(&config.RequestTimeout, "migration-request-timeout", config.RequestTimeout, "maximum wait for source checkpoint")
	fs.DurationVar(&config.PrepareTimeout, "migration-prepare-timeout", config.PrepareTimeout, "maximum wait for destination preparation")
	fs.DurationVar(&config.RecoveryBackoff, "recovery-backoff", config.RecoveryBackoff, "minimum retry delay for failed drain or recovery")
	fs.DurationVar(&config.Cooldown, "migration-cooldown", config.Cooldown, "minimum time between migrations of a job")
	fs.DurationVar(&config.Dwell, "migration-dwell", config.Dwell, "minimum age of a checkpointed job")
	fs.IntVar(&config.Budget, "migration-budget", config.Budget, "maximum concurrent migrations")
	fs.IntVar(&config.Samples, "migration-samples", config.Samples, "consecutive fresh overload samples")
	fs.Float64Var(&config.Margin, "migration-margin", config.Margin, "minimum projected load-score improvement")
	interval := fs.Duration("scheduler-interval", 2*time.Second, "scheduler evaluation interval")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := config.Validate(); err != nil {
		return err
	}
	if *interval <= 0 || *interval >= config.Freshness {
		return errors.New("scheduler interval must be positive and below telemetry freshness")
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
	if err = s.ConfigureScheduler(config); err != nil {
		return err
	}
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
	slog.Info("coordinator started", "listen", ln.Addr(), "placement", config.Placement, "auto_migrate", config.Auto, "auto_recover", config.AutoRecover)
	{
		schedulerCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		defer func() { stop(); <-done }()
		go func() {
			defer close(done)
			ticker := time.NewTicker(*interval)
			defer ticker.Stop()
			for {
				select {
				case <-schedulerCtx.Done():
					return
				case <-ticker.C:
					decision, err := s.Schedule()
					if err != nil {
						slog.Error("scheduler", "error", err)
					} else if decision != nil {
						slog.Info("scheduled migration", "reason", decision.Reason, "job", decision.JobID, "source", decision.Source, "target", decision.Target, "score_improvement", decision.Improvement, "request_id", decision.RequestID)
					}
				}
			}
		}()
	}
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

func runDemo(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	var options demo.Options
	fs.BoolVar(&options.Web, "web", false, "show the demo on a local page instead of in the terminal")
	fs.StringVar(&options.Listen, "listen", "127.0.0.1:8088", "address of the page")
	fs.BoolVar(&options.Verbose, "verbose", false, "show worker logs (with --web)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: parallax demo [--web] [--listen ADDRESS] [--verbose]")
	}
	return demo.Run(ctx, options)
}

func runWorker(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	id := fs.String("id", "", "worker ID")
	url := fs.String("url", env("PARALLAX_URL", "http://127.0.0.1:8080"), "coordinator URL")
	interval := fs.Duration("interval", 250*time.Millisecond, "poll interval")
	timeout := fs.Duration("step-timeout", 2*time.Second, "maximum step time")
	drain := fs.Duration("drain-timeout", 30*time.Second, "maximum graceful shutdown time; 0 disables draining")
	native := fs.Bool("allow-native-guest", false, "execute trusted JavaScript, TypeScript and Python with worker privileges")
	sandboxImage := fs.String("native-sandbox-image", "", "run native guests in this local rootless Podman image (sha256 ID)")
	memory := fs.Uint("wasm-memory-pages", 256, "maximum Wasm linear memory pages (64 KiB each)")
	cache := fs.Int("wasm-cache", 64, "maximum cached compiled modules")
	nodeHeap := fs.Int("node-heap-mb", 128, "Node.js old-space heap limit in MiB")
	pythonMemory := fs.Int("python-memory-mb", 256, "Python address-space limit in MiB")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *native && *sandboxImage != "" {
		return errors.New("choose either --allow-native-guest or --native-sandbox-image")
	}
	if *id == "" || *interval <= 0 || *timeout <= 0 || *drain < 0 || *drain > 10*time.Minute || *interval+*timeout >= 15*time.Second || *memory < 1 || *memory > 4096 || *cache < 1 || *cache > 256 || *nodeHeap < 16 || *nodeHeap > 4096 || *pythonMemory < 16 || *pythonMemory > 4096 {
		return errors.New("worker requires --id, positive interval + timeout below 15s, memory pages 1–4096, cache entries 1–256 and native memory limits 16–4096 MiB")
	}
	client, err := connect(*url)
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
	w := worker.Worker{ID: *id, Client: client, Interval: *interval, StepTimeout: *timeout, DrainTimeout: *drain, AllowNativeGuest: *native, NativeSandboxImage: *sandboxImage, WasmMemoryPages: uint32(*memory), WasmCache: *cache, NodeHeapMB: *nodeHeap, PythonMemoryMB: *pythonMemory}
	slog.Info("worker started", "id", *id)
	return w.Run(ctx)
}

func token(ctx context.Context, args []string) (retErr error) {
	if len(args) > 0 && (args[0] == "list" || args[0] == "revoke" || args[0] == "rotate") {
		action := args[0]
		fs := flag.NewFlagSet("token "+action, flag.ContinueOnError)
		dir := fs.String("data", "data", "coordinator data directory")
		id := fs.String("id", "", "credential ID")
		overlap := fs.Duration("overlap", 24*time.Hour, "keep the previous signing key valid for this duration")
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
		defer func() { retErr = errors.Join(retErr, signer.Close()) }()
		if action == "rotate" {
			kid, err := signer.Rotate(ctx, *overlap)
			if err == nil {
				_, err = fmt.Fprintln(os.Stdout, kid)
			}
			return err
		}
		if action == "revoke" {
			if err = signer.Revoke(*id); err != nil {
				return err
			}
			_, err = fmt.Fprintln(os.Stdout, "revoked", *id)
			return err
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
	access := fs.Duration("access-ttl", 0, "issue a renewable session with this access lifetime (1m-1h); --ttl is the session lifetime")
	if err := fs.Parse(args); err != nil {
		return err
	}
	signer, err := auth.Open(*dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, signer.Close()) }()
	if *access != 0 {
		session, err := signer.IssueSession(ctx, *role, *subject, *ttl, *access)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(session)
	}
	raw, err := signer.Issue(*role, *subject, *ttl)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, raw)
	return err
}

func readToken() (string, error) {
	return readSecret("PARALLAX_TOKEN")
}

func connect(url string) (*parallax.Client, error) {
	trust := parallax.WithCAFile(os.Getenv("PARALLAX_CA_FILE"))
	refresh, err := readSecret("PARALLAX_REFRESH_TOKEN")
	if err != nil {
		return nil, err
	}
	if refresh != "" {
		return parallax.ConnectWithOptions(url, trust, parallax.WithRefreshToken(refresh))
	}
	token, err := readToken()
	if err != nil {
		return nil, err
	}
	return parallax.ConnectWithOptions(url, trust, parallax.WithToken(token))
}

func readSecret(key string) (string, error) {
	if token := os.Getenv(key); token != "" {
		return token, nil
	}
	path := os.Getenv(key + "_FILE")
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
		return errors.New("usage: parallax cert init|renew|status|stage-ca|activate-ca|retire-ca --data DIR [--hosts DNS,IP]")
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
	case "stage-ca":
		err = manager.StageCA()
	case "activate-ca":
		err = manager.ActivateCA()
	case "retire-ca":
		err = manager.RetireCA()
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
