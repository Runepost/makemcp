package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/runepost/makemcp/internal/gateway"
	"github.com/runepost/makemcp/internal/makefile"
	"github.com/runepost/makemcp/internal/pin"
	"github.com/runepost/makemcp/internal/sandbox"
)

const token = "0123456789abcdef0123456789abcdef"

const testMakefile = `.PHONY: hello rollback slow
## mcp: Say hello
## mcp-arg: NAME string /[A-Za-z]{1,20}/ -- Who
## mcp-arg: LOUD bool optional
hello:
	@echo "hello $$NAME loud=[$$LOUD] token=[$$MAKEMCP_TOKEN]"

## mcp: Dangerous
## mcp-danger: true
rollback:
	@echo rolled back

## mcp: Slow
## mcp-timeout: 1
slow:
	@sleep 30
`

type env struct {
	ts   *httptest.Server
	srv  *Server
	dir  string
	sess string
}

func setup(t *testing.T, mk string) *env {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(mk), 0o644); err != nil {
		t.Fatal(err)
	}
	src, err := makefile.Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := sandbox.Select("none")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	gw, err := gateway.New(gateway.Config{Source: src, Pin: pin.Working, Sandbox: sb, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{Gateway: gw, Token: token, AllowOrigins: []string{"https://ok.example"}, Version: "test", Logger: logger})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &env{ts: ts, srv: srv, dir: dir}
}

func (e *env) post(t *testing.T, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", e.ts.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	if e.sess != "" {
		req.Header.Set("Mcp-Session-Id", e.sess)
	}
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (e *env) init(t *testing.T, caps string) {
	t.Helper()
	resp := e.post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":`+caps+`}}`, nil)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("initialize: %d", resp.StatusCode)
	}
	e.sess = resp.Header.Get("Mcp-Session-Id")
	if e.sess == "" {
		t.Fatal("no session id")
	}
	e.post(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil).Body.Close()
}

type rpc struct {
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func decode(t *testing.T, resp *http.Response) rpc {
	t.Helper()
	defer resp.Body.Close()
	var r rpc
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

type toolRes struct {
	IsError bool `json:"isError"`
	Content []struct{ Text string }
}

func call(t *testing.T, e *env, name, args string) toolRes {
	t.Helper()
	r := decode(t, e.post(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`, nil))
	if r.Error != nil {
		t.Fatalf("rpc error: %+v", r.Error)
	}
	var tr toolRes
	if err := json.Unmarshal(r.Result, &tr); err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestAuthAndOrigin(t *testing.T) {
	e := setup(t, testMakefile)
	body := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	for name, hdr := range map[string]map[string]string{
		"no token":    {"Authorization": ""},
		"wrong token": {"Authorization": "Bearer " + strings.Repeat("x", 32)},
		"basic":       {"Authorization": "Basic " + token},
	} {
		resp := e.post(t, body, hdr)
		resp.Body.Close()
		if resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: status %d, WWW-Authenticate %q", name, resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
		}
		if resp.Header.Get("Link") != "" {
			t.Errorf("%s: must not advertise OAuth discovery", name)
		}
	}
	// The token in the query string is not accepted.
	req, _ := http.NewRequest("POST", e.ts.URL+"/mcp?token="+token, strings.NewReader(body))
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("query token: %d", resp.StatusCode)
	}

	resp = e.post(t, body, map[string]string{"Origin": "https://evil.example"})
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Errorf("bad origin: %d", resp.StatusCode)
	}
	e.init(t, `{}`)
	resp = e.post(t, body, map[string]string{"Origin": "https://ok.example"})
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("allowed origin: %d", resp.StatusCode)
	}
}

func TestSessionRequired(t *testing.T) {
	e := setup(t, testMakefile)
	resp := e.post(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil)
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("no session: %d", resp.StatusCode)
	}
	e.sess = "bogus"
	resp = e.post(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil)
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("bad session: %d", resp.StatusCode)
	}
}

func TestToolsList(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{}`)
	r := decode(t, e.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil))
	var out struct {
		Tools []struct {
			Name        string
			InputSchema map[string]any
			Annotations map[string]bool
		}
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Tools) != 3 || out.Tools[0].Name != "hello" {
		t.Fatalf("%+v", out)
	}
	if !out.Tools[1].Annotations["destructiveHint"] || out.Tools[0].Annotations["destructiveHint"] {
		t.Errorf("annotations: %+v", out.Tools)
	}
	if out.Tools[0].InputSchema["additionalProperties"] != false {
		t.Error("schema must forbid extra properties")
	}
}

func TestCallRunsTargetWithEnvOnly(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{}`)

	tr := call(t, e, "hello", `{"NAME":"World","LOUD":true}`)
	if tr.IsError {
		t.Fatalf("%+v", tr)
	}
	var res struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
	}
	json.Unmarshal([]byte(tr.Content[0].Text), &res)
	if !strings.Contains(res.Stdout, "hello World loud=[1] token=[]") {
		t.Fatalf("stdout = %q (token must not leak to make)", res.Stdout)
	}

	tr = call(t, e, "hello", `{"NAME":"World","LOUD":false}`)
	json.Unmarshal([]byte(tr.Content[0].Text), &res)
	if !strings.Contains(res.Stdout, "loud=[]") {
		t.Fatalf("false must be empty: %q", res.Stdout)
	}
}

func TestValidationErrorsAreToolResults(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{}`)
	for name, args := range map[string]string{
		"missing":   `{}`,
		"unknown":   `{"NAME":"a","EXTRA":"b"}`,
		"injection": `{"NAME":"$(id)"}`,
		"semicolon": `{"NAME":"a;id"}`,
		"dash":      `{"NAME":"-rf"}`,
		"type":      `{"NAME":5}`,
	} {
		tr := call(t, e, "hello", args)
		if !tr.IsError {
			t.Errorf("%s: want isError, got %+v", name, tr)
		}
	}
}

func TestUnknownToolIsProtocolError(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{}`)
	r := decode(t, e.post(t, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope","arguments":{}}}`, nil))
	if r.Error == nil || r.Error.Code != errInvalidParams {
		t.Fatalf("%+v", r)
	}
}

func TestDangerRefusedWithoutElicitation(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{}`)
	tr := call(t, e, "rollback", `{}`)
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "cannot ask") {
		t.Fatalf("%+v", tr)
	}
}

// elicitFlow performs a danger call and answers the elicitation with action.
// With escapeID the reply re-encodes the request id with a JSON escape, which
// is the same string but different bytes.
func elicitFlow(t *testing.T, e *env, action string, escapeID ...bool) toolRes {
	t.Helper()
	resp := e.post(t, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"rollback","arguments":{}}}`, nil)
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type %q", ct)
	}
	sc := bufio.NewScanner(resp.Body)
	var final toolRes
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
		}
		json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m)
		if m.Method == "elicitation/create" {
			id := string(m.ID)
			if len(escapeID) > 0 && escapeID[0] {
				id = strings.Replace(id, "-", `\u002d`, 1)
			}
			reply := `{"jsonrpc":"2.0","id":` + id + `,"result":{"action":"` + action + `"}}`
			r := e.post(t, reply, nil)
			r.Body.Close()
			if r.StatusCode != 202 {
				t.Fatalf("reply status %d", r.StatusCode)
			}
			continue
		}
		json.Unmarshal(m.Result, &final)
		return final
	}
	t.Fatal("stream ended without a result")
	return final
}

func TestDangerElicitation(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{"elicitation":{}}`)

	tr := elicitFlow(t, e, "accept")
	if tr.IsError || !strings.Contains(tr.Content[0].Text, "rolled back") {
		t.Fatalf("accept: %+v", tr)
	}
	for _, action := range []string{"decline", "cancel"} {
		tr = elicitFlow(t, e, action)
		if !tr.IsError || !strings.Contains(tr.Content[0].Text, "not confirmed") {
			t.Fatalf("%s: %+v", action, tr)
		}
	}
}

func TestTimeoutResult(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{}`)
	start := time.Now()
	tr := call(t, e, "slow", `{}`)
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, `"timed_out":true`) {
		t.Fatalf("%+v", tr)
	}
	if time.Since(start) > 15*time.Second {
		t.Fatal("took too long")
	}
}

func TestNonZeroExitIsError(t *testing.T) {
	e := setup(t, ".PHONY: bad\n## mcp: Fails\nbad:\n\t@echo oops >&2; exit 4\n")
	e.init(t, `{}`)
	tr := call(t, e, "bad", `{}`)
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, `"exit_code":2`) {
		// make reports its own failure status (2) for a failing recipe.
		t.Fatalf("%+v", tr)
	}
	if !strings.Contains(tr.Content[0].Text, "oops") {
		t.Fatalf("stderr missing: %+v", tr)
	}
}

func TestBusy(t *testing.T) {
	e := setup(t, ".PHONY: wait\n## mcp: Waits\nwait:\n\t@sleep 2\n")
	e.init(t, `{}`)
	done := make(chan toolRes, 2)
	for i := 0; i < 2; i++ {
		go func() {
			r := e.post(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait","arguments":{}}}`, nil)
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			var x rpc
			json.Unmarshal(b, &x)
			var tr toolRes
			json.Unmarshal(x.Result, &tr)
			done <- tr
		}()
	}
	time.Sleep(700 * time.Millisecond)
	tr := call(t, e, "wait", `{}`)
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "busy") {
		t.Fatalf("third call: %+v", tr)
	}
	<-done
	<-done
}

func TestBatchAndGarbageRejected(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{}`)
	for _, body := range []string{`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, `{nope`} {
		resp := e.post(t, body, nil)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 400 || !bytes.Contains(b, []byte(`"error"`)) {
			t.Errorf("%q: %d %s", body, resp.StatusCode, b)
		}
	}
}

func TestElicitationReplyIDIsDecoded(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{"elicitation":{}}`)
	tr := elicitFlow(t, e, "accept", true)
	if tr.IsError || !strings.Contains(tr.Content[0].Text, "rolled back") {
		t.Fatalf("a re-encoded id must still match: %+v", tr)
	}
}

func TestCloseStreamsEndsNotificationStream(t *testing.T) {
	e := setup(t, testMakefile)
	e.init(t, `{}`)
	req, _ := http.NewRequest("GET", e.ts.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Mcp-Session-Id", e.sess)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("stream: %d", resp.StatusCode)
	}

	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		close(ended)
	}()
	e.srv.CloseStreams()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("stream stayed open after CloseStreams")
	}
}
