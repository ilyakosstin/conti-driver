package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const contiUID = 10002

type workerSettings struct {
	mu          sync.Mutex
	applied     int64
	needsReload bool
	dir         string
	base        string
	reload      func(context.Context) error
}

func (s *workerSettings) handle(w http.ResponseWriter, r *http.Request) {
	var snapshot settingsSnapshot
	if readJSON(w, r, &snapshot, settingsLimit) != nil || validateSettings(&snapshot, settingsSnapshot{}) != nil {
		fail(w, 400, "Некорректная конфигурация OpenCode")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if snapshot.Revision > s.applied {
		if err := s.apply(r.Context(), snapshot); err != nil {
			fail(w, 503, "Конфигурация OpenCode ещё не загружена")
			return
		}
		s.applied = snapshot.Revision
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *workerSettings) apply(ctx context.Context, snapshot settingsSnapshot) error {
	base, err := os.ReadFile(s.base)
	if err != nil {
		return err
	}
	var config map[string]any
	if err := json.Unmarshal(base, &config); err != nil {
		return err
	}
	providers, _ := config["providers"].(map[string]any)
	if providers == nil {
		providers = make(map[string]any, len(snapshot.Providers))
	}
	keys := make(map[string]bool, len(snapshot.Providers))
	for _, p := range snapshot.Providers {
		packageName := "@opencode/ai/providers/openai-compatible"
		if p.Protocol == "responses" {
			packageName += "/responses"
		}
		models := make(map[string]any, len(p.Models))
		for _, m := range p.Models {
			model, err := openCodeModel(m)
			if err != nil {
				return err
			}
			models[m.ID] = model
		}
		keyName := p.ID + ".key"
		keyPath := filepath.Join(s.dir, "keys", keyName)
		changed, err := writeManaged(keyPath, []byte(p.APIKey))
		if err != nil {
			return err
		}
		s.needsReload = s.needsReload || changed
		keys[keyName] = true
		id := "conti-" + p.ID
		if p.ID == routerAIProviderID {
			id = p.ID
		}
		providers[id] = map[string]any{
			"name": p.Name, "package": packageName, "models": models,
			"settings": map[string]string{"baseURL": p.BaseURL, "apiKey": "{file:" + keyPath + "}"},
		}
	}
	config["providers"] = providers
	config["instructions"] = []string{filepath.Join(s.dir, "AGENTS.md")}
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	changed, err := writeManaged(filepath.Join(s.dir, "AGENTS.md"), []byte(snapshot.agentsMarkdown()))
	if err != nil {
		return err
	}
	s.needsReload = s.needsReload || changed
	changed, err = writeManaged(filepath.Join(s.dir, "opencode.json"), raw)
	if err != nil {
		return err
	}
	s.needsReload = s.needsReload || changed
	if s.needsReload {
		if err := s.reload(ctx); err != nil {
			return err
		}
		s.needsReload = false
	}
	entries, err := os.ReadDir(filepath.Join(s.dir, "keys"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if name, ok := strings.CutSuffix(entry.Name(), ".key"); ok && settingsID.MatchString(name) && !keys[entry.Name()] {
			if err := os.Remove(filepath.Join(s.dir, "keys", entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func openCodeModel(m modelSettings) (map[string]any, error) {
	out := make(map[string]any)
	if len(m.Advanced) != 0 {
		if err := json.Unmarshal(m.Advanced, &out); err != nil {
			return nil, err
		}
	}
	caps, _ := out["capabilities"].(map[string]any)
	if caps == nil {
		caps = make(map[string]any)
	}
	if _, custom := caps["input"]; !custom {
		input := []string{"text"}
		if m.Vision {
			input = append(input, "image")
		}
		caps["input"] = input
	}
	caps["tools"] = m.Tools
	out["capabilities"] = caps
	limit, _ := out["limit"].(map[string]any)
	if limit == nil {
		limit = make(map[string]any)
	}
	limit["context"], limit["output"] = m.Context, m.Output
	if m.Input > 0 {
		limit["input"] = m.Input
	}
	out["limit"] = limit
	out["modelID"] = m.ModelID
	if m.Name != "" {
		out["name"] = m.Name
	}
	return out, nil
}

func writeManaged(path string, value []byte) (bool, error) {
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, value) {
		return false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(file.Name())
	err = file.Chown(0, contiUID)
	if err == nil {
		err = file.Chmod(0640)
	}
	if err == nil {
		_, err = file.Write(value)
	}
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return false, err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return false, err
	}
	return true, nil
}

func reloadOpenCode(ctx context.Context) error {
	client := &http.Client{Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openCodeInternal+"/api/location/reload", nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth("opencode", os.Getenv("OPENCODE_PASSWORD"))
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("OpenCode reload returned HTTP %d", res.StatusCode)
	}
	return nil
}
