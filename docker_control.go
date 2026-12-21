package main

import (
	"encoding/json"
	"io"
	"net/http"
)

type dockerStatus struct {
	State   string `json:"state"`
	Action  string `json:"action,omitempty"`
	Failure string `json:"failure,omitempty"`
}

func (a *auth) handleDocker(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if r.Method == http.MethodPost && action != "restart" && action != "rebuild" {
		fail(w, http.StatusNotFound, "Действие Docker не найдено")
		return
	}
	if a.docker == nil {
		if r.Method == http.MethodGet {
			jsonResponse(w, http.StatusOK, dockerStatus{State: "disabled"})
		} else {
			fail(w, http.StatusServiceUnavailable, "Управление Docker не настроено")
		}
		return
	}
	if r.Method == http.MethodGet {
		action = "status"
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, "http://docker-control/"+action, nil)
	if err != nil {
		fail(w, http.StatusBadGateway, "Контроллер Docker недоступен")
		return
	}
	res, err := a.docker.Do(req)
	if err != nil {
		fail(w, http.StatusBadGateway, "Контроллер Docker не ответил")
		return
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusAccepted:
		var status dockerStatus
		if json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&status) == nil {
			jsonResponse(w, res.StatusCode, status)
			return
		}
	case http.StatusConflict:
		fail(w, http.StatusConflict, "Операция Docker уже выполняется")
		return
	}
	fail(w, http.StatusBadGateway, "Контроллер Docker вернул неожиданный ответ")
}
