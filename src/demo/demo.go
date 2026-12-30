// Package demo runs a small local cluster whose workers viewers can kill, in the
// terminal or on a page, while the job carries on from its last checkpoint.
package demo

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Voyrox/Parallax/src/api"
	"github.com/Voyrox/Parallax/src/auth"
	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/scheduler"
	"github.com/Voyrox/Parallax/src/store"
)

const (
	// lease is far below the 30-second default so that viewers see a recovery quickly.
	lease      = 3 * time.Second
	tick       = 100 * time.Millisecond
	workerPoll = "180ms"
)

var workerIDs = []string{"NN001", "NN002", "NN003"}

//go:embed fractal.wasm
var guest []byte

type process struct {
	cmd     *exec.Cmd
	done    chan struct{}
	stopped time.Time
	counted bool // guarded by cluster.mu
}

func (p *process) alive() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

type cluster struct {
	store   *store.Store
	signer  *auth.Signer
	module  core.Module
	url     string
	program string
	logs    io.Writer
	want    string

	mu      sync.Mutex
	closed  bool
	workers map[string]*process
	run     run
}

// Options selects how the demo is shown.
type Options struct {
	Web     bool   // serve a page instead of drawing in the terminal
	Listen  string // address of the page
	Verbose bool   // print worker logs; only with Web
}

// Run shows the demo until ctx is cancelled or the viewer quits, then removes
// everything it created.
func Run(ctx context.Context, options Options) (retErr error) {
	if options.Verbose && !options.Web {
		return errors.New("--verbose needs --web, because logs would cover the terminal demo")
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	var show func(context.Context, *cluster, <-chan error) error
	if options.Web {
		page, err := listenPage(options.Listen)
		if err != nil {
			return err
		}
		defer page.Close()
		show = func(ctx context.Context, c *cluster, failed <-chan error) error {
			return serve(ctx, c, page, failed)
		}
	} else {
		if err := requireTerminal(os.Stdin, os.Stdout); err != nil {
			return err
		}
		show = func(ctx context.Context, c *cluster, failed <-chan error) error {
			return play(ctx, c, os.Stdin, os.Stdout, failed)
		}
	}

	dir, err := os.MkdirTemp("", "parallax-demo-")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(dir)) }()
	c, err := open(filepath.Join(dir, "data"), program)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, c.close()) }()
	if options.Verbose {
		c.logs = os.Stderr
	}

	control, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	c.url = "http://" + control.Addr().String()
	coordinator := &http.Server{Handler: api.New(c.store, c.signer), ReadHeaderTimeout: 5 * time.Second}
	defer coordinator.Close()
	failed := make(chan error, 2)
	go func() { failed <- coordinator.Serve(control) }()
	for _, id := range workerIDs {
		if err := c.start(id); err != nil {
			return err
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		if err := c.renderReference(runCtx); err != nil && runCtx.Err() == nil {
			failed <- fmt.Errorf("render reference image: %w", err)
		}
	}()
	return show(runCtx, c, failed)
}

func listenPage(address string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if !loopback(host) {
		slog.Warn("demo page is reachable from other machines", "listen", address)
	}
	page, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("open the demo page (choose another address with --listen): %w", err)
	}
	return page, nil
}

func serve(ctx context.Context, c *cluster, page net.Listener, failed <-chan error) error {
	site := &http.Server{Handler: c.handler(), ReadHeaderTimeout: 5 * time.Second}
	defer site.Close()
	stopped := make(chan error, 1)
	go func() { stopped <- site.Serve(page) }()
	if _, err := fmt.Fprintf(os.Stdout, "Open http://%s and start killing workers. Press Ctrl+C to stop.\n", displayAddress(page.Addr())); err != nil {
		return err
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-failed:
			return err
		case err := <-stopped:
			return err
		case <-ticker.C:
			if err := c.advance(); err != nil {
				slog.Error("demo", "error", err)
			}
		}
	}
}

func open(dir, program string) (*cluster, error) {
	s, err := store.Open(dir)
	if err != nil {
		return nil, err
	}
	config := scheduler.Default()
	config.AutoRecover = true
	config.HeartbeatTTL = lease
	config.Freshness = lease / 2
	config.RecoveryBackoff = time.Second
	config.PrepareTimeout = lease
	if err = s.ConfigureScheduler(config); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	signer, err := auth.Open(dir)
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	module, err := s.Deploy(core.Module{Name: "fractal", Language: core.LanguageWasm, Code: guest})
	if err != nil {
		return nil, errors.Join(err, signer.Close(), s.Close())
	}
	module.Code = guest
	return &cluster{store: s, signer: signer, module: module, program: program, logs: io.Discard, workers: map[string]*process{}}, nil
}

func (c *cluster) close() error {
	c.mu.Lock()
	c.closed = true
	workers := make([]*process, 0, len(c.workers))
	for _, p := range c.workers {
		workers = append(workers, p)
	}
	c.mu.Unlock()
	var errs []error
	for _, p := range workers {
		errs = append(errs, stop(p))
	}
	return errors.Join(append(errs, c.signer.Close(), c.store.Close())...)
}

// start launches a worker as a separate process unless it is already running.
func (c *cluster) start(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("the demo is stopping")
	}
	if c.workers[id].alive() {
		return nil
	}
	token, err := c.signer.Issue(auth.Worker, id, 24*time.Hour)
	if err != nil {
		return err
	}
	cmd := exec.Command(c.program, "worker", "--id", id, "--url", c.url, "--interval", workerPoll, "--drain-timeout", "0s")
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "PARALLAX_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "PARALLAX_TOKEN="+token)
	cmd.Stderr = c.logs
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", id, err)
	}
	p := &process{cmd: cmd, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		p.stopped = time.Now()
		slog.Debug("worker exited", "id", id, "error", err)
		close(p.done)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.count(p) // Someone may have killed it from another terminal.
	}()
	c.workers[id] = p
	return nil
}

// kill ends a worker without giving it any chance to clean up or hand over.
func (c *cluster) kill(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.workers[id]
	if !p.alive() {
		return nil
	}
	if err := stop(p); err != nil {
		return err
	}
	c.count(p)
	return nil
}

// count records a worker's death once. The caller holds c.mu.
func (c *cluster) count(p *process) {
	if !p.counted && !c.closed && c.run.status == core.Running {
		c.run.kills++
	}
	p.counted = true
}

func stop(p *process) error {
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	<-p.done
	return nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func displayAddress(addr net.Addr) string {
	host, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}
