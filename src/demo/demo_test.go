package demo

import (
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Voyrox/Parallax/src/core"
	"github.com/Voyrox/Parallax/src/wasm"
)

func checkpoint(owner string, rows int) core.Job {
	state := make([]byte, 4+rows*width)
	binary.LittleEndian.PutUint32(state, uint32(rows))
	return core.Job{Owner: owner, Status: core.Running, State: state}
}

func TestObserveCountsLostRows(t *testing.T) {
	var r run
	r.observe(core.Job{Owner: "node-a", Status: core.Running})
	r.observe(checkpoint("node-a", 2))
	r.observe(checkpoint("node-b", 3))
	if !slices.Equal(r.rows, []string{"node-a", "node-a", "node-b"}) || r.lost != 0 {
		t.Fatalf("rows=%v lost=%d", r.rows, r.lost)
	}
	r.observe(checkpoint("node-c", 1))
	if len(r.rows) != 1 || r.lost != 2 {
		t.Fatalf("a rollback must be reported: rows=%v lost=%d", r.rows, r.lost)
	}
}

func TestGuestRejectsBadInput(t *testing.T) {
	runtime := wasm.New(t.Context())
	defer func() {
		if err := runtime.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	module := core.Module{Language: core.LanguageWasm, Code: guest, Digest: core.Digest(guest)}
	step := func(data []byte) error {
		_, err := runtime.Step(t.Context(), core.Assignment{Module: module, Job: core.Job{Input: data, InputDigest: core.Digest(data), Module: module.Digest, Generation: 1}})
		return err
	}
	if err := step(input()); err != nil {
		t.Fatal(err)
	}
	if err := step(input()[:39]); err == nil {
		t.Error("accepted short input")
	}
	for name, size := range map[string][2]uint32{"empty": {0, 10}, "large": {4096, 4096}, "overflow": {1 << 16, 1 << 16}} {
		data := input()
		binary.LittleEndian.PutUint32(data, size[0])
		binary.LittleEndian.PutUint32(data[4:], size[1])
		if err := step(data); err == nil {
			t.Errorf("accepted %s image", name)
		}
	}
}

func TestProtectBlocksOtherSites(t *testing.T) {
	handler := protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for _, test := range []struct {
		method, host, header string
		want                 int
	}{
		{"GET", "localhost:8088", "", 200},
		{"GET", "[::1]:8088", "", 200},
		{"GET", "attacker.example:8088", "", 403},
		{"POST", "127.0.0.1:8088", "", 403},
		{"POST", "127.0.0.1:8088", "1", 200},
		{"POST", "attacker.example", "1", 403},
	} {
		req := httptest.NewRequest(test.method, "/", nil)
		req.Host = test.host
		if test.header != "" {
			req.Header.Set("X-Parallax-Demo", test.header)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != test.want {
			t.Errorf("%s %s header=%q: got %d, want %d", test.method, test.host, test.header, rec.Code, test.want)
		}
	}
}
