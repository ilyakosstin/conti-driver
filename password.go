package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	passwordSaltSize = 16
	passwordHashSize = 32
)

func passwordKey(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, passwordHashSize)
}

func (a *auth) loadPassword(ctx context.Context) error {
	err := a.settings.db.QueryRowContext(ctx, "SELECT argon2id FROM panel_password WHERE login = ?", a.login).Scan(&a.passwordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(a.passwordHash) != passwordSaltSize+passwordHashSize {
		return errors.New("invalid stored panel password hash")
	}
	a.password = ""
	return nil
}

// The caller holds a.mu when checking credentials or the shared attempt limit.
func (a *auth) matchesPassword(password string) int {
	if len(a.passwordHash) == 0 {
		return equalSecret(password, a.password)
	}
	key := passwordKey(password, a.passwordHash[:passwordSaltSize])
	return subtle.ConstantTimeCompare(key, a.passwordHash[passwordSaltSize:])
}

func (a *auth) allowPasswordAttempt(w http.ResponseWriter, now time.Time) bool {
	if now.After(a.reset) {
		a.attempts = 0
		a.reset = now.Add(time.Minute)
	}
	if a.attempts >= 10 {
		fail(w, http.StatusTooManyRequests, "Слишком много попыток. Попробуйте через минуту.")
		return false
	}
	return true
}

func (a *auth) changePassword(w http.ResponseWriter, r *http.Request) {
	claims, ok := a.authenticate(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "Войдите в панель")
		return
	}
	var input struct{ CurrentPassword, NewPassword string }
	if readJSON(w, r, &input, 12<<10) != nil || len(input.NewPassword) == 0 || len(input.NewPassword) > 512 {
		fail(w, http.StatusBadRequest, "Укажите текущий и новый пароль. Новый пароль должен занимать не более 512 байт.")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if a.sessions[claims.ID] != claims.Expires || claims.Expires <= now.Unix() {
		fail(w, http.StatusUnauthorized, "Войдите в панель")
		return
	}
	if !a.allowPasswordAttempt(w, now) {
		return
	}
	if a.matchesPassword(input.CurrentPassword) != 1 {
		a.attempts++
		fail(w, http.StatusForbidden, "Текущий пароль неверен")
		return
	}

	salt := make([]byte, passwordSaltSize, passwordSaltSize+passwordHashSize)
	_, err := rand.Read(salt)
	if err == nil {
		hash := append(salt, passwordKey(input.NewPassword, salt)...)
		_, err = a.settings.db.ExecContext(r.Context(), `
			INSERT INTO panel_password (login, argon2id) VALUES (?, ?)
			ON CONFLICT (login) DO UPDATE SET argon2id = excluded.argon2id
		`, a.login, hash)
		if err == nil {
			a.passwordHash = hash
			a.password = ""
			a.attempts = 0
			a.sessions = map[string]int64{claims.ID: claims.Expires}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	log.Printf("save panel password: %v", err)
	fail(w, http.StatusInternalServerError, "Не удалось сохранить новый пароль")
}
