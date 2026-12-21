package main

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsPersistKeysWithoutExposingThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.sqlite")
	store, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	a := &auth{key: []byte(strings.Repeat("a", 32)), login: "test", password: "example",
		sessions: make(map[string]int64), settings: store}
	const origin = "http://localhost:8080"
	handler := originGuard(origin, panel(a, nil, t.TempDir()), false)
	login := perform(handler, "POST", origin+"/api/login", origin, `{"login":"test","password":"example"}`, nil)
	if login.Code != 200 {
		t.Fatalf("login: %d", login.Code)
	}
	cookie := login.Result().Cookies()[0]
	address := origin + "/api/settings"
	if got := perform(handler, "GET", address, "", "", nil); got.Code != 401 {
		t.Fatalf("anonymous settings read: %d", got.Code)
	}
	const body = `{"revision":0,"agents":"# Workflow","providers":[{"id":"lab","name":"Lab","baseURL":"https://lab.example/v1","apiKey":"secret-test-key","protocol":"chat","models":[{"id":"coder","modelID":"org/model","context":8192,"output":1024,"tools":true,"vision":false}]}]}`
	put := func(raw string, want int) string {
		t.Helper()
		got := perform(handler, "PUT", address, origin, raw, cookie)
		if got.Code != want {
			t.Fatalf("settings: got %d want %d, %s", got.Code, want, got.Body)
		}
		if strings.Contains(got.Body.String(), "secret-test-key") {
			t.Fatal("secret in settings response")
		}
		return got.Body.String()
	}
	first := put(body, 200)
	if !strings.Contains(first, `"hasKey":true`) {
		t.Fatal("missing indication that a key is saved")
	}
	if !strings.Contains(first, `"instructions":{"personality":"","data":"# Workflow"}`) {
		t.Fatal("legacy instructions were not exposed in data")
	}
	put(body, 409)
	edit := strings.ReplaceAll(strings.ReplaceAll(body, `"revision":0`, `"revision":1`), "secret-test-key", "")
	put(strings.Replace(edit, "lab.example", "different.example", 1), 400)
	put(edit, 200)
	update := strings.NewReplacer(
		`"revision":1`, `"revision":2`,
		`"agents":"# Workflow"`, `"instructions":{"personality":"Спокойный","data":"https://tasks.example"}`,
	).Replace(edit)
	put(update, 200)
	providersOnly := strings.NewReplacer(
		`"revision":1,`, `"revision":3,`,
		`"agents":"# Workflow",`, "",
	).Replace(edit)
	put(providersOnly, 200)
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := openSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.db.Close()
	snapshot, err := readSettings(context.Background(), restored.db)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Providers) != 1 || snapshot.Providers[0].APIKey != "secret-test-key" ||
		snapshot.agentInstructions() != (agentInstructions{"Спокойный", "https://tasks.example"}) ||
		snapshot.Agents != "" || snapshot.Revision != 4 {
		t.Fatal("settings were not restored with their key and revision")
	}
	want := "# personality\n\nСпокойный\n\n# data\n\nhttps://tasks.example\n\n# conti-github\n\n" + contiGitHubInstructions + "\n"
	if got := snapshot.agentsMarkdown(); got != want {
		t.Fatalf("unexpected generated AGENTS.md: %q", got)
	}
}

func TestModelConfigPreservesAdvancedOptions(t *testing.T) {
	model, err := openCodeModel(modelSettings{
		ModelID: "org/model", Context: 8000, Input: 7000, Output: 1000, Tools: true, Vision: true,
		Advanced: json.RawMessage(`{"settings":{"temperature":0.3},"capabilities":{"output":["text"]}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"capabilities":{"input":["text","image"],"output":["text"],"tools":true},"limit":{"context":8000,"input":7000,"output":1000},"modelID":"org/model","settings":{"temperature":0.3}}`
	data, err := json.Marshal(model)
	if err != nil || string(data) != want {
		t.Fatalf("model config = %s, error = %v", data, err)
	}
}

func TestRouterAIBootstrapPreservesPanelSettings(t *testing.T) {
	ctx := context.Background()
	store, err := openSettings(filepath.Join(t.TempDir(), "settings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	if _, err := store.db.Exec(`UPDATE user_settings SET revision = 4, document = '{"agents":"User preferences","providers":[]}'`); err != nil {
		t.Fatal(err)
	}
	if err := store.seedRouterAI(ctx, "deploy/routerai.json", "routerai-test-key"); err != nil {
		t.Fatal(err)
	}
	first, err := readSettings(ctx, store.db)
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision != 5 || first.agentInstructions().Data != "User preferences" || len(first.Providers) != 1 {
		t.Fatal("bootstrap did not preserve existing settings")
	}
	provider := first.Providers[0]
	if provider.ID != routerAIProviderID || provider.APIKey != "routerai-test-key" ||
		len(provider.Models) != 1 || provider.Models[0].ID != "deepseek-v4.1-flash-1017" {
		t.Fatal("bootstrap did not load the RouterAI provider and model")
	}
	if _, err := store.db.Exec(`UPDATE user_settings SET revision = 6, document = '{"providers":[]}'`); err != nil {
		t.Fatal(err)
	}
	if err := store.seedRouterAI(ctx, "deploy/routerai.json", "routerai-test-key"); err != nil {
		t.Fatal(err)
	}
	second, err := readSettings(ctx, store.db)
	if err != nil {
		t.Fatal(err)
	}
	if second.Revision != 6 || len(second.Providers) != 0 {
		t.Fatal("bootstrap restored a provider removed in the panel")
	}
}

func TestManualCommandRejectsUnknownUser(t *testing.T) {
	j, err := loadJournal(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer j.db.Close()
	got := perform(j.handler(), http.MethodPost, "http://runner/runs", "",
		`{"command":"id","dir":"/","user":"nobody"}`, nil)
	if got.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status %d", got.Code)
	}
}
