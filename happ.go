package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
)

type happStatus struct {
	Available bool   `json:"available"`
	Active    string `json:"active"`
	Connected bool   `json:"connected"`
	Switching bool   `json:"switching"`
}

func validHappSubscription(id string) bool {
	return id == "egor" || id == "v2"
}

func (a *auth) handleHapp(w http.ResponseWriter, r *http.Request) {
	if a.happ == nil {
		if r.Method == http.MethodGet {
			jsonResponse(w, http.StatusOK, happStatus{})
		} else {
			fail(w, http.StatusServiceUnavailable, "Управление Happ не настроено")
		}
		return
	}

	var body io.Reader
	if r.Method == http.MethodPut {
		var input struct {
			Subscription string `json:"subscription"`
		}
		if readJSON(w, r, &input, 256) != nil || !validHappSubscription(input.Subscription) {
			fail(w, http.StatusBadRequest, "Выберите подписку Egor или V2")
			return
		}
		data, _ := json.Marshal(input)
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, "http://happ/subscription", body)
	if err != nil {
		fail(w, http.StatusBadGateway, "Контроллер Happ недоступен")
		return
	}
	res, err := a.happ.Do(req)
	if err != nil {
		fail(w, http.StatusBadGateway, "Контроллер Happ не ответил. Обновите статус подписки.")
		return
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		var status happStatus
		if json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&status) == nil &&
			(status.Active == "" || validHappSubscription(status.Active)) {
			jsonResponse(w, http.StatusOK, status)
			return
		}
	case http.StatusConflict:
		fail(w, http.StatusConflict, "Happ уже переключает подписку")
		return
	case http.StatusUnprocessableEntity:
		fail(w, http.StatusUnprocessableEntity, "Провайдер вернул пустую подписку. Happ восстановил прежнее подключение.")
		return
	case http.StatusFailedDependency:
		fail(w, http.StatusBadGateway, "Новая подписка не подключилась. Happ восстановил прежнюю подписку.")
		return
	case http.StatusInternalServerError:
		fail(w, http.StatusBadGateway, "Happ не смог восстановить прежнюю подписку. Проверьте статус на VPS.")
		return
	case http.StatusServiceUnavailable:
		fail(w, http.StatusServiceUnavailable, "Проверьте файлы подписок и службу Happ на VPS")
		return
	}
	fail(w, http.StatusBadGateway, "Контроллер Happ вернул неожиданный ответ")
}
