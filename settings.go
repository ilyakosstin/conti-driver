package main

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const settingsLimit = 256 << 10

var settingsID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
var modelSettingsID = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)

const routerAIProviderID = "routerai"

type modelSettings struct {
	ID       string          `json:"id"`
	ModelID  string          `json:"modelID"`
	Name     string          `json:"name"`
	Context  int             `json:"context"`
	Input    int             `json:"input,omitempty"`
	Output   int             `json:"output"`
	Tools    bool            `json:"tools"`
	Vision   bool            `json:"vision"`
	Advanced json.RawMessage `json:"advanced,omitempty"`
}

type providerSettings struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	BaseURL  string          `json:"baseURL"`
	APIKey   string          `json:"apiKey,omitempty"`
	HasKey   bool            `json:"hasKey,omitempty"`
	Protocol string          `json:"protocol"`
	Models   []modelSettings `json:"models"`
}

type agentInstructions struct {
	Personality string `json:"personality"`
	Data        string `json:"data"`
}

//go:embed defaults/conti-github.md
var defaultGitHubInstructions string

var contiGitHubInstructions = strings.TrimSpace(defaultGitHubInstructions)

type settingsSnapshot struct {
	Revision     int64              `json:"revision"`
	Agents       string             `json:"agents,omitempty"`
	Instructions *agentInstructions `json:"instructions,omitempty"`
	Providers    []providerSettings `json:"providers"`
}

func (s settingsSnapshot) agentInstructions() agentInstructions {
	if s.Instructions != nil {
		return *s.Instructions
	}
	return agentInstructions{Data: s.Agents}
}

func (s settingsSnapshot) agentsMarkdown() string {
	instructions := s.agentInstructions()
	return "# personality\n\n" + instructions.Personality +
		"\n\n# data\n\n" + instructions.Data +
		"\n\n# conti-github\n\n" + contiGitHubInstructions + "\n"
}

type workspaceSync struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Online   bool   `json:"online"`
}

type settingsStore struct {
	db      *sql.DB
	notify  chan struct{}
	mu      sync.Mutex
	workers []workspaceSync
}

func openSettings(path string) (*settingsStore, error) {
	db, err := openSQLite(path, `
		CREATE TABLE IF NOT EXISTS user_settings (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			revision INTEGER NOT NULL,
			document BLOB NOT NULL
		);
		INSERT OR IGNORE INTO user_settings VALUES (1, 0, '{"agents":"","providers":[]}');
		CREATE TABLE IF NOT EXISTS provider_bootstrap (
			id TEXT PRIMARY KEY
		);
		CREATE TABLE IF NOT EXISTS panel_password (
			login TEXT PRIMARY KEY,
			argon2id BLOB NOT NULL
		);
	`)
	if err != nil {
		return nil, err
	}
	return &settingsStore{db: db, notify: make(chan struct{}, 1)}, nil
}

func (s *settingsStore) seedRouterAI(ctx context.Context, path, key string) error {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	marker, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO provider_bootstrap VALUES (?)", routerAIProviderID)
	if err != nil {
		return err
	}
	added, err := marker.RowsAffected()
	if err != nil || added == 0 {
		return err
	}
	snapshot, err := readSettings(ctx, tx)
	if err != nil {
		return err
	}
	for _, current := range snapshot.Providers {
		if current.ID == routerAIProviderID {
			return tx.Commit()
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var provider providerSettings
	if err := json.Unmarshal(raw, &provider); err != nil {
		return err
	}
	if provider.ID != routerAIProviderID {
		return errors.New("invalid default RouterAI provider ID")
	}
	provider.APIKey = key
	snapshot.Providers = append(snapshot.Providers, provider)
	if err := validateSettings(&snapshot, settingsSnapshot{}); err != nil {
		return err
	}
	snapshot.Revision++
	document, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if len(document) > settingsLimit {
		return errors.New("settings exceed 256 KiB after importing RouterAI")
	}
	if _, err := tx.ExecContext(ctx, "UPDATE user_settings SET revision = ?, document = ? WHERE id = 1", snapshot.Revision, document); err != nil {
		return err
	}
	return tx.Commit()
}

func readSettings(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (settingsSnapshot, error) {
	var snapshot settingsSnapshot
	var revision int64
	var raw []byte
	err := db.QueryRowContext(ctx, "SELECT revision, document FROM user_settings WHERE id = 1").Scan(&revision, &raw)
	if err != nil {
		return snapshot, err
	}
	err = json.Unmarshal(raw, &snapshot)
	snapshot.Revision = revision
	return snapshot, err
}

func validateSettings(next *settingsSnapshot, previous settingsSnapshot) error {
	if next.Instructions == nil && previous.Instructions != nil {
		next.Instructions = &agentInstructions{Personality: previous.Instructions.Personality, Data: next.Agents}
	}
	instructions := next.agentInstructions()
	if len(instructions.Personality)+len(instructions.Data) > 64<<10 || len(next.Providers) > 32 {
		return errors.New("Допустимо до 32 провайдеров и до 64 КиБ текста AGENTS.md")
	}
	if next.Instructions != nil {
		next.Agents = ""
	}
	if next.Providers == nil {
		next.Providers = []providerSettings{}
	}
	old := make(map[string]providerSettings, len(previous.Providers))
	for _, p := range previous.Providers {
		old[p.ID] = p
	}
	seen := make(map[string]bool)
	for i := range next.Providers {
		p := &next.Providers[i]
		p.Name = strings.TrimSpace(p.Name)
		p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
		p.APIKey = strings.TrimSpace(p.APIKey)
		p.HasKey = false
		address, err := url.Parse(p.BaseURL)
		if !settingsID.MatchString(p.ID) || seen[p.ID] || p.Name == "" || len(p.Name) > 200 ||
			err != nil || address.Hostname() == "" || (address.Scheme != "https" && address.Scheme != "http") ||
			address.User != nil || address.RawQuery != "" || address.Fragment != "" {
			return fmt.Errorf("Проверьте ID, имя и базовый HTTP(S) URL провайдера %q", p.ID)
		}
		seen[p.ID] = true
		if p.Protocol != "chat" && p.Protocol != "responses" {
			return fmt.Errorf("Неизвестный протокол провайдера %s", p.Name)
		}
		if p.APIKey == "" && old[p.ID].BaseURL == p.BaseURL {
			p.APIKey = old[p.ID].APIKey
		}
		if p.APIKey == "" || len(p.APIKey) > 8192 || strings.ContainsAny(p.APIKey, "\r\n\x00") {
			return fmt.Errorf("Укажите API-ключ для %s. При смене URL введите ключ заново", p.Name)
		}
		if len(p.Models) == 0 || len(p.Models) > 100 {
			return fmt.Errorf("Добавьте от 1 до 100 моделей для %s", p.Name)
		}
		models := make(map[string]bool)
		for j := range p.Models {
			m := &p.Models[j]
			m.ModelID = strings.TrimSpace(m.ModelID)
			m.Name = strings.TrimSpace(m.Name)
			if !modelSettingsID.MatchString(m.ID) || models[m.ID] || m.ModelID == "" || len(m.ModelID) > 300 ||
				len(m.Name) > 200 || m.Context < 1 || m.Output < 1 || m.Output > m.Context ||
				m.Input < 0 || m.Input > m.Context {
				return fmt.Errorf("Проверьте ID и лимиты модели %q у %s", m.ID, p.Name)
			}
			models[m.ID] = true
			if len(m.Advanced) != 0 {
				var extra map[string]json.RawMessage
				if json.Unmarshal(m.Advanced, &extra) != nil || extra == nil {
					return fmt.Errorf("Дополнительные параметры модели %s должны быть объектом JSON", m.ID)
				}
			}
		}
	}
	return nil
}

func (s *settingsStore) public(w http.ResponseWriter, snapshot settingsSnapshot) {
	instructions := snapshot.agentInstructions()
	snapshot.Instructions = &instructions
	snapshot.Agents = instructions.Data
	for i := range snapshot.Providers {
		p := &snapshot.Providers[i]
		p.HasKey = p.APIKey != ""
		p.APIKey = ""
	}
	s.mu.Lock()
	workers := append([]workspaceSync(nil), s.workers...)
	s.mu.Unlock()
	jsonResponse(w, http.StatusOK, struct {
		settingsSnapshot
		ContiGitHub string          `json:"contiGitHub"`
		Sync        []workspaceSync `json:"sync"`
	}{snapshot, contiGitHubInstructions, workers})
}

func (s *settingsStore) handle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Method == http.MethodGet {
		snapshot, err := readSettings(ctx, s.db)
		if err != nil {
			fail(w, 500, "Не удалось прочитать настройки")
			return
		}
		s.public(w, snapshot)
		return
	}
	var input struct {
		settingsSnapshot
		LegacyAgents *string `json:"agents"`
	}
	if readJSON(w, r, &input, settingsLimit) != nil {
		fail(w, 400, "Некорректные данные настроек")
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		fail(w, 500, "Не удалось сохранить настройки")
		return
	}
	defer tx.Rollback()
	current, err := readSettings(ctx, tx)
	if err != nil {
		fail(w, 500, "Не удалось прочитать настройки")
		return
	}
	next := input.settingsSnapshot
	if input.LegacyAgents != nil {
		next.Agents = *input.LegacyAgents
	} else if next.Instructions == nil {
		next.Instructions, next.Agents = current.Instructions, current.Agents
	}
	if current.Revision != next.Revision {
		fail(w, 409, "Настройки изменились в другой вкладке. Откройте их заново")
		return
	}
	if err := validateSettings(&next, current); err != nil {
		fail(w, 400, err.Error())
		return
	}
	next.Revision++
	raw, err := json.Marshal(next)
	if err == nil && len(raw) > settingsLimit {
		fail(w, 400, "Размер настроек превышает 256 КиБ")
		return
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, "UPDATE user_settings SET revision = ?, document = ? WHERE id = 1", next.Revision, raw)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		fail(w, 500, "Не удалось сохранить настройки")
		return
	}
	select {
	case s.notify <- struct{}{}:
	default:
	}
	s.public(w, next)
}

func (s *settingsStore) sync(workspaces []workspace) {
	interval := time.NewTicker(5 * time.Second)
	defer interval.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
		snapshot, err := readSettings(ctx, s.db)
		if err == nil {
			raw, err := json.Marshal(snapshot)
			if err == nil {
				status := make([]workspaceSync, len(workspaces))
				var group sync.WaitGroup
				for i, space := range workspaces {
					group.Add(1)
					go func() {
						defer group.Done()
						status[i] = workspaceSync{ID: space.ID, Revision: -1}
						req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://runner/settings", bytes.NewReader(raw))
						if err != nil {
							return
						}
						res, err := space.runner.Do(req)
						if err != nil {
							return
						}
						defer res.Body.Close()
						status[i].Online = true
						if res.StatusCode == http.StatusNoContent {
							status[i].Revision = snapshot.Revision
						}
					}()
				}
				group.Wait()
				s.mu.Lock()
				s.workers = status
				s.mu.Unlock()
			}
		} else {
			log.Printf("read settings for synchronization: %v", err)
		}
		cancel()
		select {
		case <-s.notify:
		case <-interval.C:
		}
	}
}
