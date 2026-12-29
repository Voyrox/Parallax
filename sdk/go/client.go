package parallax

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Voyrox/Parallax/src/core"
)

type SubmitRequest = core.SubmitRequest
type Job = core.Job
type Module = core.Module

type Client struct {
	base string
	http *http.Client
}

type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("parallax: %d: %s", e.Status, e.Message) }

func NewClient(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 15 * time.Second}}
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
	_, err := c.request(ctx, "PUT", "/v1/nodes/"+url.PathEscape(node), core.Node{Languages: languages}, nil)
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
