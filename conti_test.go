package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func perform(handler http.Handler, method, address, origin, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, address, strings.NewReader(body))
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestGatewayLoginAndOrigin(t *testing.T) {
	a := &auth{key: []byte(strings.Repeat("a", 32)), login: "test", password: "example",
		secure: true, sessions: make(map[string]int64)}
	const panelOrigin = "https://local.test:8080"
	const nativeOrigin = "https://local.test:8081"
	handler := originGuard(panelOrigin, panel(a, nil, t.TempDir()), false)
	native := originGuard(nativeOrigin, openCode(a, workspace{}, panelOrigin), true)

	tests := []struct {
		method, path, origin, body string
		want                       int
	}{
		{"GET", "/api/me", "", "", 401},
		{"POST", "/api/login", "https://outside.test", "", 403},
		{"POST", "/api/login", "", "", 403},
		{"POST", "/api/login", panelOrigin, `{"login":"test","password":"wrong"}`, 401},
		{"POST", "/api/login", panelOrigin, `{"login":"new","password":"example"}`, 401},
	}
	for _, test := range tests {
		response := perform(handler, test.method, panelOrigin+test.path, test.origin, test.body, nil)
		if response.Code != test.want {
			t.Fatalf("%s %s: got %d, want %d", test.method, test.path, response.Code, test.want)
		}
	}
	protected := perform(native, "GET", nativeOrigin+"/api/info", "", "", nil)
	if protected.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous upstream request: %d", protected.Code)
	}
	login := perform(handler, "POST", panelOrigin+"/api/login", panelOrigin, `{"login":"test","password":"example"}`, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d: %s", login.Code, login.Body)
	}
	cookies := login.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("login did not set a private HTTPS cookie")
	}
	cookie := cookies[0]
	check := func(method, path, origin string, credential *http.Cookie, want int) {
		t.Helper()
		response := perform(handler, method, panelOrigin+path, origin, "", credential)
		if response.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, response.Code, want)
		}
	}
	check("GET", "/api/me", "", cookie, http.StatusOK)
	tampered := *cookie
	tampered.Value += "A"
	check("GET", "/api/me", "", &tampered, http.StatusUnauthorized)
	check("POST", "/api/logout", nativeOrigin, cookie, http.StatusForbidden)
	check("POST", "/api/logout", panelOrigin, cookie, http.StatusNoContent)
	check("GET", "/api/me", "", cookie, http.StatusUnauthorized)
}

type testTransport func(*http.Request) (*http.Response, error)

func (transport testTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestProxyUsesInternalCredentials(t *testing.T) {
	a := &auth{key: []byte(strings.Repeat("a", 32)), login: "test", password: "example",
		sessions: make(map[string]int64)}
	const panelOrigin = "http://localhost:8080"
	const nativeOrigin = "http://localhost:8081"
	login := perform(http.HandlerFunc(a.loginHandler), "POST", panelOrigin+"/api/login", panelOrigin,
		`{"login":"test","password":"example"}`, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d", login.Code)
	}
	upstream, err := url.Parse("http://alpha:4096")
	if err != nil {
		t.Fatal(err)
	}
	native := originGuard(nativeOrigin, openCode(a, workspace{web: upstream, password: "internal"}, panelOrigin), true)

	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	calls := 0
	http.DefaultTransport = testTransport(func(request *http.Request) (*http.Response, error) {
		calls++
		user, password, ok := request.BasicAuth()
		if !ok || user != "opencode" || password != "internal" || request.Header.Get("Cookie") != "" {
			t.Error("internal request has unexpected credentials")
		}
		if request.URL.Host != "alpha:4096" || request.URL.Path != "/api/info" {
			t.Errorf("wrong target: %s", request.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{
			"Set-Cookie": {"conti_session=unexpected"}, "Access-Control-Allow-Origin": {"*"},
		}, Body: io.NopCloser(strings.NewReader(`{"healthy":true}`))}, nil
	})
	response := perform(native, "GET", nativeOrigin+"/api/info", nativeOrigin, "", login.Result().Cookies()[0])
	if calls != 1 || response.Code != http.StatusOK || response.Header().Get("Set-Cookie") != "" ||
		response.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("proxy response: %d, headers %v, upstream calls %d", response.Code, response.Header(), calls)
	}
}

type testLog struct {
	Run    run    `json:"run"`
	Output []byte `json:"output"`
	Next   int64  `json:"next"`
}

func collect(t *testing.T, handler http.Handler, id string, offset int64) testLog {
	t.Helper()
	response := perform(handler, "GET", fmt.Sprintf("http://runner/runs/%s/log?offset=%d", id, offset), "", "", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("read log: %d: %s", response.Code, response.Body)
	}
	var result testLog
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func awaitLog(t *testing.T, handler http.Handler, id string, condition func(testLog) bool) testLog {
	t.Helper()
	var value testLog
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		value = collect(t, handler, id, 0)
		if condition(value) {
			return value
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition did not hold: %+v, output %q", value.Run, value.Output)
	return value
}

func startTestCommand(t *testing.T, handler http.Handler, dir, command string) run {
	t.Helper()
	body, err := json.Marshal(map[string]string{"dir": dir, "command": command})
	if err != nil {
		t.Fatal(err)
	}
	response := perform(handler, "POST", "http://runner/runs", "", string(body), nil)
	if response.Code != http.StatusAccepted {
		t.Fatalf("start: %d: %s", response.Code, response.Body)
	}
	var record run
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestCommandJournal(t *testing.T) {
	root := t.TempDir()
	j, err := loadJournal(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := j.handler()
	record := startTestCommand(t, handler, root, "printf 'первая\\n'; sleep 0.25; printf 'вторая\\n' >&2; exit 7")
	first := awaitLog(t, handler, record.ID, func(result testLog) bool {
		return result.Run.Status == "running" && len(result.Output) > 0
	})
	if string(first.Output) != "первая\n" {
		t.Fatalf("partial output = %q", first.Output)
	}
	awaitLog(t, handler, record.ID, func(result testLog) bool { return result.Run.Status == "failed" })

	restored, err := loadJournal(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := collect(t, restored.handler(), record.ID, first.Next)
	if string(last.Output) != "вторая\n" || last.Run.ExitCode == nil || *last.Run.ExitCode != 7 {
		t.Fatalf("restored command: %+v, output %q", last.Run, last.Output)
	}

	running := startTestCommand(t, handler, root, "printf 'ready'; sleep 30")
	awaitLog(t, handler, running.ID, func(result testLog) bool { return string(result.Output) == "ready" })
	response := perform(handler, "POST", "http://runner/runs/"+running.ID+"/stop", "", "", nil)
	if response.Code != http.StatusAccepted {
		t.Fatalf("stop: %d: %s", response.Code, response.Body)
	}
	awaitLog(t, handler, running.ID, func(result testLog) bool { return result.Run.Status == "stopped" })
}

func TestJournalRecoversInterruptedRun(t *testing.T) {
	root := t.TempDir()
	j, err := loadJournal(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	record := run{ID: randomID(), Dir: root, Command: "sleep 30", Status: "running"}
	if err := os.Mkdir(j.path(record.ID, ""), 0700); err != nil {
		t.Fatal(err)
	}
	if err := j.save(record); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(j.path(record.ID, "output.log"), []byte("before restart\n"), 0600); err != nil {
		t.Fatal(err)
	}

	restored, err := loadJournal(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	result := collect(t, restored.handler(), record.ID, 0)
	if result.Run.Status != "interrupted" || result.Run.ExitCode != nil || string(result.Output) != "before restart\n" {
		t.Fatalf("interrupted run: %+v, output %q", result.Run, result.Output)
	}
}

func gitTest(t *testing.T, args ...string) []byte {
	t.Helper()
	output, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return output
}

func TestPushUsesApprovedCommit(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	remote := filepath.Join(root, "remote")
	bundle := filepath.Join(root, "push.bundle")
	stage := filepath.Join(root, "stage")
	gitTest(t, "init", "--quiet", source)
	gitTest(t, "-C", source, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "--quiet", "--allow-empty", "-m", "beta")
	commit := strings.TrimSpace(string(gitTest(t, "-C", source, "rev-parse", "HEAD")))
	gitTest(t, "-C", source, "bundle", "create", bundle, "HEAD")
	gitTest(t, "init", "--quiet", "--bare", remote)
	ref := "refs/heads/topic"
	promote := func(expected string) ([]byte, error) {
		return exec.Command("/bin/bash", "-euc", pushScript, "test-push", bundle, remote, ref, expected, stage).CombinedOutput()
	}
	badCommit := strings.Repeat("a", 40)
	output, err := promote(badCommit)
	if err == nil || !strings.Contains(string(output), "differs from approved commit") {
		t.Fatalf("mismatched bundle: %v: %s", err, output)
	}
	if output := gitTest(t, "-C", remote, "for-each-ref"); len(output) != 0 {
		t.Fatalf("mismatched commit updated remote: %s", output)
	}
	if output, err := promote(commit); err != nil {
		t.Fatalf("approved push: %v: %s", err, output)
	}
	if got := strings.TrimSpace(string(gitTest(t, "-C", remote, "rev-parse", ref))); got != commit {
		t.Fatalf("remote ref = %s, want %s", got, commit)
	}
}

func TestSessionCleanupScopesUpstream(t *testing.T) {
	upstream, err := url.Parse("http://alpha:4096")
	if err != nil {
		t.Fatal(err)
	}
	a := &auth{key: []byte(strings.Repeat("a", 32)), login: "test", password: "example",
		sessions: make(map[string]int64)}
	const origin = "http://localhost:8080"
	handler := originGuard(origin, panel(a, []workspace{{ID: "alpha", web: upstream, password: "internal"}}, t.TempDir()), false)
	login := perform(handler, "POST", origin+"/api/login", origin, `{"login":"test","password":"example"}`, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d", login.Code)
	}
	cookie := login.Result().Cookies()[0]
	original := sessionClient.Transport
	t.Cleanup(func() { sessionClient.Transport = original })
	var calls int
	sessionClient.Transport = testTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		credentials, password, ok := req.BasicAuth()
		if !ok || credentials != "opencode" || password != "internal" || req.URL.Host != "alpha:4096" {
			t.Fatalf("unexpected upstream: %s", req.URL)
		}
		switch req.Method {
		case "GET":
			if req.URL.Path != "/api/session" || req.URL.Query().Get("search") != "review" {
				t.Fatalf("unexpected session listing URL: %s", req.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
				`{"data":[{"id":"ses_123","title":"review","location":{"directory":"/workspace/demo"},"projectID":"hidden"}]}`))}, nil
		case "DELETE":
			if req.URL.Path != "/api/session/ses_123" {
				t.Fatalf("unexpected session deletion URL: %s", req.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("true"))}, nil
		default:
			t.Fatalf("unexpected method: %s", req.Method)
			return nil, nil
		}
	})

	address := origin + "/api/workspaces/alpha/sessions"
	list := perform(handler, "GET", address+"?search=review", "", "", cookie)
	if list.Code != 200 || !strings.Contains(list.Body.String(), `"directory":"/workspace/demo"`) || strings.Contains(list.Body.String(), "projectID") {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}
	query := "/ses_123"
	if response := perform(handler, "DELETE", address+query, "http://localhost:8081", "", cookie); response.Code != 403 {
		t.Fatalf("foreign origin delete: %d", response.Code)
	}
	if response := perform(handler, "DELETE", address+query, origin, "", nil); response.Code != 401 {
		t.Fatalf("anonymous delete: %d", response.Code)
	}
	if response := perform(handler, "DELETE", address+query, origin, "", cookie); response.Code != 204 {
		t.Fatalf("authenticated delete: %d %s", response.Code, response.Body)
	}
	if calls != 2 {
		t.Fatalf("upstream calls: %d", calls)
	}
}
