package parallax

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

type SubmitRequest = core.SubmitRequest
type Job = core.Job
type Module = core.Module

type Client struct {
	base      string
	token     string
	http      *http.Client
	refresh   string
	trust     *trustFile
	renewGate chan struct{}
	access    string
	expiresAt int64
}

type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("parallax: %d: %s", e.Status, e.Message) }

type Option func(*Client)

func WithToken(token string) Option { return func(c *Client) { c.token = token } }

// WithRefreshToken exchanges a session secret for short-lived access tokens.
// When provided, it takes precedence over a static access token.
func WithRefreshToken(secret string) Option {
	return func(c *Client) {
		c.refresh = secret
		c.renewGate = make(chan struct{}, 1)
	}
}

func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) {
		if client != nil {
			c.http = client
		}
	}
}

func NewClient(base string, opts ...Option) *Client {
	c := &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Connect validates the coordinator origin and configures the client.
func Connect(ctx context.Context, base string, opts ...Option) (*Client, error) {
	if err := validateOrigin(base); err != nil {
		return nil, err
	}
	client := NewClient(base, opts...)
	if client.refresh != "" {
		if _, err := client.accessToken(ctx); err != nil {
			return nil, err
		}
	}
	return client, nil
}

// ConnectWithOptions preserves the previous signature for compatibility.
func ConnectWithOptions(base string, opts ...Option) (*Client, error) {
	return Connect(context.Background(), base, opts...)
}

func validateOrigin(base string) error {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return fmt.Errorf("invalid coordinator URL")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()))) {
		return fmt.Errorf("remote coordinator requires HTTPS")
	}
	return nil
}

type Identity struct {
	Role      string `json:"role"`
	Subject   string `json:"sub"`
	ID        string `json:"jti,omitempty"`
	ExpiresAt int64  `json:"exp,omitempty"`
}

type RunOption func(*SubmitRequest)

func Target(node string) RunOption {
	return func(r *SubmitRequest) { r.Node = node }
}

type WaitOption func(*waitConfig)

type waitConfig struct {
	interval time.Duration
}

func WithInterval(interval time.Duration) WaitOption {
	return func(c *waitConfig) { c.interval = interval }
}

type MigrationOption func(*core.MigrationRequest)

func WithRequestID(requestID string) MigrationOption {
	return func(r *core.MigrationRequest) { r.RequestID = requestID }
}

type JobHandle struct {
	client *Client
	job    Job
}

func (j *JobHandle) ID() string     { return j.job.ID }
func (j *JobHandle) Job() Job       { return j.job }
func (j *JobHandle) Status() string { return j.job.Status }
func (j *JobHandle) Owner() string  { return j.job.Owner }

func (j *JobHandle) Refresh(ctx context.Context) (Job, error) {
	job, err := j.client.Job(ctx, j.job.ID)
	if err == nil {
		j.job = job
	}
	return j.job, err
}

func (j *JobHandle) Wait(ctx context.Context, opts ...WaitOption) (Job, error) {
	cfg := waitConfig{interval: time.Second}
	for _, opt := range opts {
		opt(&cfg)
	}
	job, err := j.client.Wait(ctx, j.job.ID, cfg.interval)
	if err == nil {
		j.job = job
	}
	return j.job, err
}

func (j *JobHandle) Migrate(ctx context.Context, target string, opts ...MigrationOption) (Job, error) {
	job, err := j.client.RequestMigration(ctx, j.job.ID, target, migrationOptions(opts).RequestID, false)
	if err == nil {
		j.job = job
	}
	return j.job, err
}

func (j *JobHandle) Recover(ctx context.Context, target string, opts ...MigrationOption) (Job, error) {
	job, err := j.client.RequestMigration(ctx, j.job.ID, target, migrationOptions(opts).RequestID, true)
	if err == nil {
		j.job = job
	}
	return j.job, err
}

func (j *JobHandle) Migration(ctx context.Context) (core.Migration, error) {
	return j.client.Migration(ctx, j.job.ID)
}

func (j *JobHandle) CancelMigration(ctx context.Context) (core.Migration, error) {
	return j.client.CancelMigration(ctx, j.job.ID)
}

func migrationOptions(opts []MigrationOption) core.MigrationRequest {
	req := core.MigrationRequest{}
	for _, opt := range opts {
		opt(&req)
	}
	return req
}

// DecodeResult decodes a JSON result into v. Use Job.Result for raw bytes.
func DecodeResult(job Job, v any) error {
	if len(job.Result) == 0 {
		return fmt.Errorf("job has no result")
	}
	return json.Unmarshal(job.Result, v)
}

// DecodeResult decodes the current job's JSON result into v.
func (j *JobHandle) DecodeResult(v any) error {
	return DecodeResult(j.job, v)
}

func (c *Client) Whoami(ctx context.Context) (Identity, error) {
	var out Identity
	_, err := c.request(ctx, "GET", "/v1/auth/me", nil, &out)
	return out, err
}

func (c *Client) SubmitJSON(ctx context.Context, module string, input any, node string) (Job, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return Job{}, err
	}
	return c.Submit(ctx, SubmitRequest{Module: module, Input: data, Node: node})
}

func (c *Client) Run(ctx context.Context, module string, input any, opts ...RunOption) (*JobHandle, error) {
	req := SubmitRequest{Module: module}
	for _, opt := range opts {
		opt(&req)
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	req.Input = data
	job, err := c.Submit(ctx, req)
	if err != nil {
		return nil, err
	}
	return &JobHandle{client: c, job: job}, nil
}

func (c *Client) RunBytes(ctx context.Context, module string, input []byte, opts ...RunOption) (*JobHandle, error) {
	req := SubmitRequest{Module: module, Input: input}
	for _, opt := range opts {
		opt(&req)
	}
	job, err := c.Submit(ctx, req)
	if err != nil {
		return nil, err
	}
	return &JobHandle{client: c, job: job}, nil
}

func (c *Client) request(ctx context.Context, method, path string, input, output any) (int, error) {
	token, err := c.accessToken(ctx)
	if err != nil {
		return 0, err
	}
	return c.send(ctx, method, path, token, input, output)
}

func (c *Client) accessToken(ctx context.Context) (string, error) {
	if c.refresh == "" {
		return c.token, nil
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case c.renewGate <- struct{}{}:
	}
	defer func() { <-c.renewGate }()
	now := time.Now().Unix()
	if c.expiresAt > now+15 {
		return c.access, nil
	}
	var next struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expires_at"`
	}
	status, err := c.send(ctx, "POST", "/v1/auth/renew", c.refresh, nil, &next)
	if err != nil {
		if ctx.Err() == nil && (status == 0 || status >= 500) && c.expiresAt > time.Now().Unix() {
			return c.access, nil
		}
		return "", err
	}
	if next.Token == "" || next.ExpiresAt <= time.Now().Unix() {
		return "", fmt.Errorf("invalid session renewal response")
	}
	c.access, c.expiresAt = next.Token, next.ExpiresAt
	return c.access, nil
}

func (c *Client) send(ctx context.Context, method, path, token string, input, output any) (int, error) {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return 0, err
	}
	if token != "" {
		if err := validateOrigin(c.base); err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := c.http
	if c.trust != nil && req.URL.Scheme == "https" {
		client, err = c.trust.client(c.http)
		if err != nil {
			return 0, err
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e); err != nil || e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
		return resp.StatusCode, &APIError{Status: resp.StatusCode, Message: e.Error}
	}
	if output != nil && resp.StatusCode != http.StatusNoContent {
		const maxResponse = 12 << 20
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponse)).Decode(output); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

func (c *Client) Deploy(ctx context.Context, name string, code []byte) (core.Module, error) {
	return c.DeployLanguage(ctx, name, core.LanguageWasm, code)
}

func (c *Client) DeployLanguage(ctx context.Context, name, language string, code []byte) (core.Module, error) {
	var out core.Module
	_, err := c.request(ctx, "POST", "/v1/modules", core.Module{Name: name, Language: language, Code: code}, &out)
	return out, err
}

func (c *Client) DeployFile(ctx context.Context, name, path string) (Module, error) {
	language, err := LanguageForFile(path)
	if err != nil {
		return Module{}, err
	}
	code, err := os.ReadFile(path)
	if err != nil {
		return Module{}, err
	}
	return c.DeployLanguage(ctx, name, language, code)
}

func LanguageForFile(path string) (string, error) {
	path = strings.ToLower(path)
	if strings.HasSuffix(path, ".wasm.zip") {
		return "", fmt.Errorf("Wasm modules do not support dependency bundles")
	}
	switch filepath.Ext(strings.TrimSuffix(path, ".zip")) {
	case ".wasm":
		return core.LanguageWasm, nil
	case ".js", ".mjs":
		return core.LanguageJavaScript, nil
	case ".ts", ".mts":
		return core.LanguageTypeScript, nil
	case ".py":
		return core.LanguagePython, nil
	default:
		return "", fmt.Errorf("unsupported module extension")
	}
}

func (c *Client) Wait(ctx context.Context, id string, interval time.Duration) (Job, error) {
	if interval <= 0 {
		return Job{}, fmt.Errorf("poll interval must be positive")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		job, err := c.Job(ctx, id)
		if err != nil {
			return job, err
		}
		switch job.Status {
		case core.Completed:
			return job, nil
		case core.Failed:
			return job, fmt.Errorf("job failed: %s", job.Error)
		}
		select {
		case <-ctx.Done():
			return job, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (c *Client) Submit(ctx context.Context, input SubmitRequest) (Job, error) {
	var out Job
	_, err := c.request(ctx, "POST", "/v1/jobs", input, &out)
	return out, err
}

func (c *Client) Job(ctx context.Context, id string) (Job, error) {
	var out Job
	_, err := c.request(ctx, "GET", "/v1/jobs/"+url.PathEscape(id), nil, &out)
	return out, err
}

func (c *Client) Migrate(ctx context.Context, id, target string) (Job, error) {
	var out Job
	_, err := c.request(ctx, "POST", "/v1/jobs/"+url.PathEscape(id)+"/migrations", core.MigrationRequest{Target: target}, &out)
	return out, err
}

func (c *Client) Recover(ctx context.Context, id, target string) (Job, error) {
	var out Job
	_, err := c.request(ctx, "POST", "/v1/jobs/"+url.PathEscape(id)+"/recover", core.MigrationRequest{Target: target}, &out)
	return out, err
}

func (c *Client) Nodes(ctx context.Context) ([]core.Node, error) {
	var out []core.Node
	_, err := c.request(ctx, "GET", "/v1/nodes", nil, &out)
	return out, err
}

func (c *Client) Register(ctx context.Context, node string) error {
	return c.RegisterLanguages(ctx, node, nil)
}

func (c *Client) RegisterLanguages(ctx context.Context, node string, languages []string) error {
	return c.RegisterResources(ctx, node, languages, nil)
}

func (c *Client) RegisterResources(ctx context.Context, node string, languages []string, resources *core.Resources) error {
	_, err := c.request(ctx, "PUT", "/v1/nodes/"+url.PathEscape(node), core.Node{Languages: languages, Resources: resources}, nil)
	return err
}

func (c *Client) Assignment(ctx context.Context, node string) (*core.Assignment, error) {
	var out core.Assignment
	code, err := c.request(ctx, "GET", "/v1/nodes/"+url.PathEscape(node)+"/assignment", nil, &out)
	if err != nil || code == http.StatusNoContent {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Commit(ctx context.Context, id string, req core.CommitRequest) (Job, error) {
	var out Job
	_, err := c.request(ctx, "POST", "/v1/jobs/"+url.PathEscape(id)+"/commit", req, &out)
	return out, err
}

func (c *Client) RequestMigration(ctx context.Context, id, target, requestID string, recovery bool) (Job, error) {
	var out Job
	path := "/migrations"
	if recovery {
		path = "/recover"
	}
	_, err := c.request(ctx, "POST", "/v1/jobs/"+url.PathEscape(id)+path, core.MigrationRequest{Target: target, RequestID: requestID}, &out)
	return out, err
}

func (c *Client) Migration(ctx context.Context, id string) (core.Migration, error) {
	var out core.Migration
	_, err := c.request(ctx, "GET", "/v1/jobs/"+url.PathEscape(id)+"/migration", nil, &out)
	return out, err
}

func (c *Client) CancelMigration(ctx context.Context, id string) (core.Migration, error) {
	var out core.Migration
	_, err := c.request(ctx, "POST", "/v1/jobs/"+url.PathEscape(id)+"/migration/cancel", nil, &out)
	return out, err
}

func (c *Client) Preparation(ctx context.Context, node string) (*core.Preparation, error) {
	var out core.Preparation
	code, err := c.request(ctx, "GET", "/v1/nodes/"+url.PathEscape(node)+"/preparation", nil, &out)
	if err != nil || code == http.StatusNoContent {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Prepared(ctx context.Context, id string, req core.PreparedRequest) (core.Migration, error) {
	var out core.Migration
	_, err := c.request(ctx, "POST", "/v1/migrations/"+url.PathEscape(id)+"/prepared", req, &out)
	return out, err
}

func (c *Client) Node(ctx context.Context, node string) (core.Node, error) {
	var out core.Node
	_, err := c.request(ctx, "GET", "/v1/nodes/"+url.PathEscape(node)+"/status", nil, &out)
	return out, err
}
func (c *Client) Drain(ctx context.Context, node string) (core.Node, error) {
	return c.nodeAction(ctx, node, "drain")
}
func (c *Client) Resume(ctx context.Context, node string) (core.Node, error) {
	return c.nodeAction(ctx, node, "resume")
}
func (c *Client) Join(ctx context.Context, node string) (core.Node, error) {
	return c.nodeAction(ctx, node, "join")
}
func (c *Client) Leave(ctx context.Context, node string) (core.Node, error) {
	return c.nodeAction(ctx, node, "leave")
}
func (c *Client) nodeAction(ctx context.Context, node, action string) (core.Node, error) {
	var out core.Node
	_, err := c.request(ctx, "POST", "/v1/nodes/"+url.PathEscape(node)+"/"+action, nil, &out)
	return out, err
}
