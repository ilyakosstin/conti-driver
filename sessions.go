package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var sessionID = regexp.MustCompile(`^ses_[a-zA-Z0-9]{1,80}$`)

type sessionSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Directory string `json:"directory"`
	Location  *struct {
		Directory string `json:"directory"`
	} `json:"location,omitempty"`
}

var sessionClient = &http.Client{
	Timeout:       8 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func handleSessions(w http.ResponseWriter, r *http.Request, space workspace) {
	path := r.PathValue("path")
	query := url.Values{}
	upstreamPath := "/api/session"
	switch {
	case path == "sessions" && r.Method == http.MethodGet:
		query.Set("parentID", "null")
		query.Set("limit", "30")
		query.Set("search", r.URL.Query().Get("search"))
	case strings.HasPrefix(path, "sessions/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(path, "sessions/")
		if !sessionID.MatchString(id) {
			fail(w, http.StatusBadRequest, "Некорректная сессия")
			return
		}
		upstreamPath += "/" + id
	default:
		fail(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
		return
	}

	endpoint := space.web.ResolveReference(&url.URL{Path: upstreamPath, RawQuery: query.Encode()})
	req, err := http.NewRequestWithContext(r.Context(), r.Method, endpoint.String(), nil)
	if err != nil {
		fail(w, http.StatusBadGateway, "Не удалось обратиться к OpenCode")
		return
	}
	req.SetBasicAuth("opencode", space.password)
	res, err := sessionClient.Do(req)
	if err != nil {
		fail(w, http.StatusBadGateway, "OpenCode недоступен")
		return
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && r.Method == http.MethodDelete {
		fail(w, http.StatusNotFound, "Сессия уже удалена или недоступна")
		return
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNoContent {
		fail(w, http.StatusBadGateway, "OpenCode не выполнил запрос")
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	page := struct {
		Data []sessionSummary `json:"data"`
	}{Data: []sessionSummary{}}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&page); err != nil {
		fail(w, http.StatusBadGateway, "Не удалось прочитать список сессий OpenCode")
		return
	}
	for i := range page.Data {
		entry := &page.Data[i]
		if entry.Location != nil {
			entry.Directory = entry.Location.Directory
			entry.Location = nil
		}
	}
	jsonResponse(w, http.StatusOK, page.Data)
}
