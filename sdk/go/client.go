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
	base  string
	token string
	http  *http.Client
}

type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("parallax: %d: %s", e.Status, e.Message) }

type Option func(*Client)

func WithToken(token string) Option { return func(c *Client) { c.token = token } }
func NewClient(base string, opts ...Option) *Client {
	c := &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func Connect(base, token string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("invalid coordinator URL")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()))) {
		return nil, fmt.Errorf("remote coordinator requires HTTPS")
	}
	return NewClient(base, WithToken(token)), nil
}

type Identity struct {
	Role      string `json:"role"`
	Subject   string `json:"sub"`
	ID        string `json:"jti,omitempty"`
	ExpiresAt int64  `json:"exp,omitempty"`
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

func (c *Client) request(ctx context.Context, method, path string, input, output any) (int, error) {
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
	if c.token != "" {
		if _, err := Connect(c.base, ""); err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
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
	switch strings.ToLower(filepath.Ext(path)) {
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
