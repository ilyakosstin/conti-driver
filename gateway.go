package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const cookieName = "conti_session"
const sessionTTL = 12 * time.Hour

type jwtClaims struct {
	Subject string `json:"sub"`
	ID      string `json:"jti"`
	Expires int64  `json:"exp"`
}

type auth struct {
	settings     *settingsStore
	happ         *http.Client
	docker       *http.Client
	openAI       openAIMonitor
	key          []byte
	login        string
	password     string
	passwordHash []byte
	secure       bool
	mu           sync.Mutex
	sessions     map[string]int64
	attempts     int
	reset        time.Time
}

var jwtHeader = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

func (a *auth) sign(data string) string {
	mac := hmac.New(sha256.New, a.key)
	mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (a *auth) authenticate(r *http.Request) (jwtClaims, bool) {
	var claims jwtClaims
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return claims, false
	}
	header, rest, ok := strings.Cut(cookie.Value, ".")
	payload, signature, hasSignature := strings.Cut(rest, ".")
	if !ok || !hasSignature || header != jwtHeader || !hmac.Equal([]byte(signature), []byte(a.sign(header+"."+payload))) {
		return claims, false
	}
	data, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(data, &claims) != nil || claims.Subject != a.login || claims.Expires <= time.Now().Unix() {
		return claims, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return claims, a.sessions[claims.ID] == claims.Expires
}

func (a *auth) cookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: a.secure, MaxAge: maxAge})
}

func equalSecret(got, expected string) int {
	x, y := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(x[:], y[:])
}

func (a *auth) loginHandler(w http.ResponseWriter, r *http.Request) {
	var input struct{ Login, Password string }
	if readJSON(w, r, &input, 4096) != nil {
		fail(w, http.StatusBadRequest, "Некорректные данные для входа")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if !a.allowPasswordAttempt(w, now) {
		return
	}
	if equalSecret(input.Login, a.login)&a.matchesPassword(input.Password) != 1 {
		a.attempts++
		fail(w, http.StatusUnauthorized, "Неверный логин или пароль")
		return
	}
	a.attempts = 0
	for id, deadline := range a.sessions {
		if deadline <= now.Unix() {
			delete(a.sessions, id)
		}
	}
	claims := jwtClaims{Subject: a.login, ID: randomID(), Expires: now.Add(sessionTTL).Unix()}
	data, _ := json.Marshal(claims)
	unsigned := jwtHeader + "." + base64.RawURLEncoding.EncodeToString(data)
	a.sessions[claims.ID] = claims.Expires
	a.cookie(w, unsigned+"."+a.sign(unsigned), int(sessionTTL.Seconds()))
	jsonResponse(w, http.StatusOK, map[string]string{"login": a.login})
}

type workspace struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	WebURL   string `json:"webUrl"`
	web      *url.URL
	password string
	runner   *http.Client
}

func unixClient(path string) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
}

func workspaceOpenCodeStatus(ctx context.Context, space workspace) (openCodeStatus, bool) {
	status := openCodeStatus{State: "unknown", Detail: "Исполнитель недоступен. Не удалось проверить процесс OpenCode."}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://runner/opencode", nil)
	res, err := space.runner.Do(req)
	if err != nil {
		return status, false
	}
	defer res.Body.Close()
	var current openCodeStatus
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&current) != nil {
		status.Detail = fmt.Sprintf("Не удалось получить состояние OpenCode от исполнителя (HTTP %d).", res.StatusCode)
		return status, true
	}
	return current, true
}

func panel(a *auth, workspaces []workspace, dist string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", a.loginHandler)
	mux.HandleFunc("GET /api/happ", a.handleHapp)
	mux.HandleFunc("PUT /api/happ", a.handleHapp)
	mux.HandleFunc("GET /api/docker", a.handleDocker)
	mux.HandleFunc("GET /api/docker/resources", a.handleDocker)
	mux.HandleFunc("PUT /api/docker/limits", a.handleDocker)
	mux.HandleFunc("POST /api/docker/{action}", a.handleDocker)
	if a.settings != nil {
		mux.HandleFunc("GET /api/settings", a.settings.handle)
		mux.HandleFunc("PUT /api/settings", a.settings.handle)
		mux.HandleFunc("PUT /api/settings/password", a.changePassword)
	}
	mux.HandleFunc("GET /api/settings/agent-instructions", showAgentInstructions)
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, http.StatusOK, map[string]string{"login": a.login})
	})
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		claims, _ := a.authenticate(r)
		a.mu.Lock()
		delete(a.sessions, claims.ID)
		a.mu.Unlock()
		a.cookie(w, "", -1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		type status struct {
			workspace
			openCodeStatus
			Runner bool         `json:"runner"`
			OpenAI openAIStatus `json:"openAI"`
		}
		statuses := make([]status, len(workspaces))
		var group sync.WaitGroup
		for i, space := range workspaces {
			statuses[i].workspace = space
			statuses[i].OpenAI = a.openAI.status()
			group.Add(1)
			go func() {
				defer group.Done()
				statuses[i].openCodeStatus, statuses[i].Runner = workspaceOpenCodeStatus(r.Context(), space)
			}()
		}
		group.Wait()
		jsonResponse(w, http.StatusOK, statuses)
	})
	mux.HandleFunc("/api/workspaces/{workspace}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		for _, space := range workspaces {
			if space.ID == r.PathValue("workspace") {
				path := r.PathValue("path")
				if path == "sessions" || strings.HasPrefix(path, "sessions/") {
					handleSessions(w, r, space)
				} else {
					forwardRunner(w, r, space)
				}
				return
			}
		}
		fail(w, http.StatusNotFound, "Контейнер не найден")
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		fail(w, http.StatusNotFound, "Маршрут не найден")
	})
	mux.Handle("/", http.FileServer(http.Dir(dist)))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			if r.URL.Path != "/api/login" {
				if _, ok := a.authenticate(r); !ok {
					fail(w, http.StatusUnauthorized, "Войдите в панель")
					return
				}
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func forwardRunner(w http.ResponseWriter, r *http.Request, space workspace) {
	path := r.PathValue("path")
	opencodeAction := (path == "opencode" && r.Method == http.MethodPut) ||
		(path == "opencode/restart" && r.Method == http.MethodPost)
	if !opencodeAction && !strings.HasPrefix(path, "runs") && !strings.HasPrefix(path, "pushes") {
		fail(w, http.StatusNotFound, "Маршрут не найден")
		return
	}
	query := (&url.URL{Scheme: "http", Host: "runner", Path: "/" + path, RawQuery: r.URL.RawQuery}).String()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, query, http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		fail(w, http.StatusBadRequest, "Некорректный запрос")
		return
	}
	res, err := space.runner.Do(req)
	if err != nil {
		fail(w, http.StatusBadGateway, "Исполнитель недоступен")
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.StatusCode)
	io.Copy(w, res.Body)
}

func originGuard(origin string, handler http.Handler, proxy bool) http.Handler {
	expected, _ := url.Parse(origin)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		got := r.Header.Get("Origin")
		mutation := r.Method != http.MethodGet && r.Method != http.MethodHead
		browserOnly := !proxy || r.Header.Get("Upgrade") != ""
		if r.Host != expected.Host || (got != "" && got != origin) || (got == "" && browserOnly && (mutation || r.Header.Get("Upgrade") != "")) {
			fail(w, http.StatusForbidden, "Источник запроса запрещён")
			return
		}
		handler.ServeHTTP(w, r)
	})
}

func openCode(a *auth, space workspace, panelURL string) http.Handler {
	proxy := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(space.web)
			req.SetXForwarded()
			if a.secure {
				req.Out.Header.Set("X-Forwarded-Proto", "https")
			}
			req.Out.Host = req.In.Host
			req.Out.Header.Del("Cookie")
			req.Out.SetBasicAuth("opencode", space.password)
		},
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("Set-Cookie")
			response.Header.Del("WWW-Authenticate")
			response.Header.Del("Access-Control-Allow-Origin")
			response.Header.Del("Access-Control-Allow-Credentials")
			response.Header.Set("Cache-Control", "private, no-store")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("OpenCode %s: %v", space.ID, err)
			if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusBadGateway)
				fmt.Fprintf(w, `<!doctype html><html lang="ru"><meta charset="utf-8"><title>OpenCode недоступен</title><p>OpenCode недоступен.</p><small><a href="%s/#opencode-details">Посмотреть причину</a></small></html>`, html.EscapeString(panelURL))
				return
			}
			fail(w, http.StatusBadGateway, "OpenCode недоступен")
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.authenticate(r); !ok {
			w.Header().Set("Cache-Control", "no-store")
			if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
				http.Redirect(w, r, panelURL, http.StatusSeeOther)
				return
			}
			fail(w, http.StatusUnauthorized, "Войдите в панель")
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func runGateway() error {
	key, err := hex.DecodeString(os.Getenv("JWT_KEY"))
	if err != nil || len(key) < 32 || os.Getenv("BETA_LOGIN") == "" || os.Getenv("BETA_PASSWORD") == "" {
		return errors.New("BETA_LOGIN, BETA_PASSWORD and a hex JWT_KEY of at least 32 bytes are required")
	}
	certFile, keyFile := os.Getenv("TLS_CERT"), os.Getenv("TLS_KEY")
	var tlsConfig *tls.Config
	scheme := env("PUBLIC_SCHEME", "http")
	host := env("PUBLIC_HOST", "localhost")
	if certFile != "" || keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return err
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		scheme = "https"
	}
	if scheme != "https" && (scheme != "http" || (host != "localhost" && host != "127.0.0.1" && host != "::1")) {
		return errors.New("PUBLIC_SCHEME must be https for a non-loopback PUBLIC_HOST")
	}
	a := &auth{key: key, login: os.Getenv("BETA_LOGIN"), password: os.Getenv("BETA_PASSWORD"),
		secure: scheme == "https", sessions: make(map[string]int64)}
	if socket := os.Getenv("HAPP_CONTROL_SOCKET"); socket != "" {
		a.happ = unixClient(socket)
		a.happ.Timeout = 150 * time.Second
	}
	if socket := os.Getenv("DOCKER_CONTROL_SOCKET"); socket != "" {
		a.docker = unixClient(socket)
	}
	dist := env("WEB_DIST", "frontend/dist")
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		return err
	}
	makeOrigin := func(port string) string {
		if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
			return scheme + "://" + strings.TrimSuffix(net.JoinHostPort(host, port), ":"+port)
		}
		return scheme + "://" + net.JoinHostPort(host, port)
	}
	panelURL := makeOrigin(env("PANEL_PORT", "8080"))
	password := os.Getenv("OPENCODE_PASSWORD")
	if password == "" {
		return errors.New("OPENCODE_PASSWORD is required")
	}
	space := workspace{
		ID: "beta", Name: "Beta", web: &url.URL{Scheme: "http", Host: "127.0.0.1:4096"}, password: password,
		WebURL: makeOrigin(env("BETA_PORT", "8082")),
		runner: unixClient(env("RUNNER_SOCKET", "/sockets/runner.sock")),
	}
	spaces := []workspace{space}
	settings, err := openSettings(env("SETTINGS_DB", "/var/lib/conti-settings/settings.sqlite"))
	if err != nil {
		return fmt.Errorf("open settings database: %w", err)
	}
	defer settings.db.Close()
	if err := settings.seedRouterAI(context.Background(), "/etc/conti/routerai.json", os.Getenv("ROUTERAI_API_KEY")); err != nil {
		return fmt.Errorf("initialize RouterAI settings: %w", err)
	}
	a.settings = settings
	if err := a.loadPassword(context.Background()); err != nil {
		return fmt.Errorf("load panel password: %w", err)
	}
	go settings.sync(spaces)
	monitorContext, stopMonitor := context.WithCancel(context.Background())
	defer stopMonitor()
	go a.openAI.run(monitorContext)
	listeners := []struct {
		address, origin string
		handler         http.Handler
		proxy           bool
	}{
		{env("PANEL_LISTEN", ":8080"), panelURL, panel(a, spaces, dist), false},
		{env("BETA_LISTEN", ":8082"), space.WebURL, openCode(a, space, panelURL), true},
	}
	results := make(chan error, len(listeners))
	for _, listener := range listeners {
		socket, err := net.Listen("tcp", listener.address)
		if err != nil {
			return err
		}
		server := &http.Server{Handler: originGuard(listener.origin, listener.handler, listener.proxy),
			ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, TLSConfig: tlsConfig}
		log.Printf("%s → %s", listener.origin, socket.Addr())
		go func() {
			if tlsConfig != nil {
				results <- server.ServeTLS(socket, "", "")
				return
			}
			results <- server.Serve(socket)
		}()
	}
	return <-results
}
