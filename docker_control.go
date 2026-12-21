package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
)

type dockerStatus struct {
	State   string `json:"state"`
	Action  string `json:"action,omitempty"`
	Failure string `json:"failure,omitempty"`
}

type dockerLimits struct {
	CPUMillis *int64 `json:"cpuMillis"`
	MemoryMiB *int64 `json:"memoryMiB"`
	SwapMiB   *int64 `json:"swapMiB"`
	PIDs      *int64 `json:"pids"`
}

type dockerSample struct {
	Time        int64   `json:"time"`
	CPUPercent  float64 `json:"cpuPercent"`
	MemoryBytes int64   `json:"memoryBytes"`
	PIDs        int64   `json:"pids"`
}

type dockerResources struct {
	Available bool           `json:"available"`
	Limits    *dockerLimits  `json:"limits"`
	Samples   []dockerSample `json:"samples"`
}

func (a *auth) handleDocker(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if r.Method == http.MethodPost && action != "restart" && action != "rebuild" {
		fail(w, http.StatusNotFound, "Действие Docker не найдено")
		return
	}
	if r.Method == http.MethodGet {
		action = "status"
		if r.URL.Path == "/api/docker/resources" {
			action = "resources"
		}
	}
	if a.docker == nil {
		if action == "status" {
			jsonResponse(w, http.StatusOK, dockerStatus{State: "disabled"})
		} else {
			fail(w, http.StatusServiceUnavailable, "Управление Docker не настроено")
		}
		return
	}
	var body io.Reader
	if r.Method == http.MethodPut {
		action = "limits"
		var limits dockerLimits
		if readJSON(w, r, &limits, 1024) != nil || limits.CPUMillis == nil ||
			limits.MemoryMiB == nil || limits.SwapMiB == nil || limits.PIDs == nil {
			fail(w, http.StatusBadRequest, "Укажите все четыре лимита целыми числами")
			return
		}
		data, _ := json.Marshal(limits)
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, "http://docker-control/"+action, body)
	if err != nil {
		fail(w, http.StatusBadGateway, "Контроллер Docker недоступен")
		return
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.docker.Do(req)
	if err != nil {
		fail(w, http.StatusBadGateway, "Контроллер Docker не ответил")
		return
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusAccepted:
		if action == "resources" {
			var resources dockerResources
			if json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&resources) == nil {
				jsonResponse(w, res.StatusCode, resources)
				return
			}
			break
		}
		var status dockerStatus
		if json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&status) == nil {
			jsonResponse(w, res.StatusCode, status)
			return
		}
	case http.StatusConflict:
		fail(w, http.StatusConflict, "Операция Docker уже выполняется")
		return
	case http.StatusBadRequest:
		if action == "limits" {
			var problem struct{ Error string }
			if json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&problem) == nil && problem.Error != "" {
				fail(w, http.StatusBadRequest, problem.Error)
				return
			}
		}
	}
	fail(w, http.StatusBadGateway, "Контроллер Docker вернул неожиданный ответ")
}
