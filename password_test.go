package main

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestPanelPasswordChangeSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.sqlite")
	newGateway := func() (*auth, http.Handler) {
		t.Helper()
		store, err := openSettings(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.db.Close() })
		a := &auth{key: []byte(strings.Repeat("a", 32)), login: "test", password: "example",
			sessions: make(map[string]int64), settings: store}
		if err := a.loadPassword(context.Background()); err != nil {
			t.Fatal(err)
		}
		return a, originGuard("http://localhost:8080", panel(a, nil, t.TempDir()), false)
	}
	const origin = "http://localhost:8080"
	a, handler := newGateway()
	login := func(password string, want int) *http.Cookie {
		t.Helper()
		got := perform(handler, "POST", origin+"/api/login", origin, `{"login":"test","password":"`+password+`"}`, nil)
		if got.Code != want {
			t.Fatalf("login: got %d, want %d", got.Code, want)
		}
		if want == http.StatusOK {
			return got.Result().Cookies()[0]
		}
		return nil
	}
	cookie := login("example", http.StatusOK)
	other := login("example", http.StatusOK)
	change := func(current string, credential *http.Cookie, want int) {
		t.Helper()
		got := perform(handler, "PUT", origin+"/api/settings/password", origin,
			`{"currentPassword":"`+current+`","newPassword":"new password"}`, credential)
		if got.Code != want {
			t.Fatalf("change: got %d, want %d", got.Code, want)
		}
	}
	change("example", nil, http.StatusUnauthorized)
	change("wrong", cookie, http.StatusForbidden)
	change("example", cookie, http.StatusNoContent)
	change("new password", other, http.StatusUnauthorized)
	change("example", cookie, http.StatusForbidden)
	login("example", http.StatusUnauthorized)
	login("new password", http.StatusOK)

	if err := a.settings.db.Close(); err != nil {
		t.Fatal(err)
	}
	_, handler = newGateway()
	login("example", http.StatusUnauthorized)
	login("new password", http.StatusOK)
}
