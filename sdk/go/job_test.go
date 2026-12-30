package parallax

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestJobHandleRunMigrateWaitAndDecode(t *testing.T) {
	var polls int
	var migrateTarget string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/jobs":
			var req SubmitRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode submit: %v", err)
			}
			if req.Module != "batch-ts" || string(req.Input) != `{"limit":20000}` {
				t.Errorf("unexpected submit: %+v", req)
			}
			w.Write([]byte(`{"id":"job-1","module":"batch-ts","owner":"node-a","generation":1,"sequence":0,"status":"running"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/jobs/job-1/migrations":
			var req struct {
				Target    string `json:"target"`
				RequestID string `json:"request_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode migrate: %v", err)
			}
			migrateTarget = req.Target
			if req.RequestID != "req-1" {
				t.Errorf("unexpected request id: %q", req.RequestID)
			}
			w.Write([]byte(`{"id":"job-1","module":"batch-ts","owner":"node-a","generation":1,"sequence":0,"status":"running","target":"node-b"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/jobs/job-1":
			polls++
			if polls == 1 {
				w.Write([]byte(`{"id":"job-1","module":"batch-ts","owner":"node-a","generation":1,"sequence":3,"status":"running","target":"node-b"}`))
				return
			}
			result := base64.StdEncoding.EncodeToString([]byte(`200010000`))
			w.Write([]byte(`{"id":"job-1","module":"batch-ts","owner":"node-b","generation":2,"sequence":4,"status":"completed","result":"` + result + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := Connect(context.Background(), server.URL, WithToken("secret"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := client.Run(context.Background(), "batch-ts", map[string]int{"limit": 20000})
	if err != nil {
		t.Fatal(err)
	}
	if job.ID() != "job-1" {
		t.Fatalf("unexpected id %q", job.ID())
	}
	if _, err := job.Migrate(context.Background(), "node-b", WithRequestID("req-1")); err != nil {
		t.Fatal(err)
	}
	completed, err := job.Wait(context.Background(), WithInterval(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if migrateTarget != "node-b" {
		t.Fatalf("unexpected migration target %q", migrateTarget)
	}
	if completed.Owner != "node-b" || completed.Generation != 2 || completed.Status != "completed" {
		t.Fatalf("unexpected completed job: %+v", completed)
	}
	var value int
	if err := DecodeResult(completed, &value); err != nil {
		t.Fatal(err)
	}
	if value != 200010000 {
		t.Fatalf("unexpected result %d", value)
	}
	if err := job.DecodeResult(&value); err != nil {
		t.Fatal(err)
	}
	if polls < 2 {
		t.Fatalf("expected polling, got %d", polls)
	}
}

func TestJobHandleWaitHonorsContext(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/jobs" {
			w.Write([]byte(`{"id":"job-1","module":"batch","owner":"node-a","generation":1,"sequence":0,"status":"running"}`))
			return
		}
		w.Write([]byte(`{"id":"job-1","module":"batch","owner":"node-a","generation":1,"sequence":0,"status":"running"}`))
	}))
	defer server.Close()

	client, err := Connect(context.Background(), server.URL, WithToken("secret"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := client.Run(context.Background(), "batch", map[string]int{"limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	_, err = job.Wait(ctx, WithInterval(time.Millisecond))
	if !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}
