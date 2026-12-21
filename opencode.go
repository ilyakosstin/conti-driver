package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const openCodeInternal = "http://127.0.0.1:4096"
const openCodeConfig = "/var/lib/conti-opencode/opencode.json"

type openCodeStatus struct {
	Enabled bool   `json:"openCodeEnabled"`
	Ready   bool   `json:"openCode"`
	State   string `json:"openCodeState"`
	Detail  string `json:"openCodeDetail,omitempty"`
}

type openCodeService struct {
	mu         sync.Mutex
	disabled   string
	enabled    bool
	closing    bool
	restarting bool
	process    *exec.Cmd
	done       chan struct{}
	stopping   time.Time
	started    time.Time
	detail     string
}

func newOpenCodeService(root string) (*openCodeService, error) {
	s := &openCodeService{disabled: filepath.Join(root, "opencode.disabled")}
	_, err := os.Stat(s.disabled)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s.enabled = errors.Is(err, os.ErrNotExist)
	return s, nil
}

// Keep only a diagnosis for the panel. Process output can contain provider credentials.
type openCodeStartupErrors struct {
	tail   string
	detail string
}

func (e *openCodeStartupErrors) Write(data []byte) (int, error) {
	out := e.tail + strings.ToLower(string(data))
	switch {
	case strings.Contains(out, "eaddrinuse"), strings.Contains(out, "address already in use"), strings.Contains(out, "port 4096 in use"):
		e.detail = "Порт OpenCode 4096 уже занят."
	case strings.Contains(out, "invalid config"), strings.Contains(out, "configinvalid"), strings.Contains(out, "failed to load config"):
		e.detail = "OpenCode не смог загрузить конфигурацию."
	case strings.Contains(out, "permission denied"), strings.Contains(out, "eacces"):
		e.detail = "OpenCode не получил доступ к файлу или каталогу."
	case strings.Contains(out, "enospc"), strings.Contains(out, "no space left on device"):
		e.detail = "На диске закончилось место."
	case strings.Contains(out, "out of memory"):
		e.detail = "Процессу OpenCode не хватило памяти."
	}
	e.tail = out[max(0, len(out)-128):]
	return len(data), nil
}

func (s *openCodeService) startLocked() {
	s.detail = ""
	cmd := exec.Command("setpriv", "--reuid=conti", "--regid=conti", "--init-groups", "--",
		"/usr/local/bin/conti-agent-instructions", "serve", "--hostname", "127.0.0.1", "--port", "4096", "--cors", os.Getenv("OPENCODE_ORIGIN"))
	cmd.Dir = "/home/conti/default"
	cmd.Env = append(os.Environ(), "HOME=/home/conti", "OPENCODE_CONFIG="+openCodeConfig, "OPENCODE_DISABLE_AUTOUPDATE=true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	startupErrors := &openCodeStartupErrors{}
	cmd.Stdout = os.Stdout
	cmd.Stderr = io.MultiWriter(os.Stderr, startupErrors)
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		log.Printf("start OpenCode: %v", err)
		s.detail = "Не удалось запустить процесс OpenCode. Подробности в журнале контейнера."
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			s.detail = "Не найдена программа запуска OpenCode или её рабочий каталог."
		}
		return
	}
	s.process, s.started, s.done = cmd, time.Now(), make(chan struct{})
	done := s.done
	go func() {
		err := cmd.Wait()
		s.mu.Lock()
		defer s.mu.Unlock()
		defer close(done)
		if s.stopping.IsZero() {
			s.detail = "Процесс OpenCode завершился."
			if err != nil {
				s.detail = fmt.Sprintf("Процесс OpenCode завершился (%s). Подробности в журнале контейнера.", cmd.ProcessState)
			}
			if startupErrors.detail != "" {
				s.detail = startupErrors.detail + " " + s.detail
			}
		}
		s.process, s.done, s.stopping = nil, nil, time.Time{}
	}()
}

func (s *openCodeService) stopLocked() chan struct{} {
	if s.process == nil || !s.stopping.IsZero() {
		return s.done
	}
	s.stopping = time.Now()
	cmd, done := s.process, s.done
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	go func() {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.process == cmd {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		}
	}()
	return done
}

func (s *openCodeService) close() {
	s.mu.Lock()
	s.closing = true
	done := s.stopLocked()
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *openCodeService) setEnabled(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.restarting || (enabled && !s.stopping.IsZero()) {
		return errors.New("OpenCode завершает работу. Повторите попытку через несколько секунд.")
	}
	if enabled != s.enabled {
		if enabled {
			if err := os.Remove(s.disabled); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		} else {
			if err := os.WriteFile(s.disabled, nil, 0600); err != nil {
				return err
			}
		}
		s.enabled = enabled
	}
	if enabled && s.process == nil {
		s.startLocked()
	}
	if !enabled {
		s.stopLocked()
	}
	return nil
}

func (s *openCodeService) restart() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled || s.closing || s.restarting || !s.stopping.IsZero() {
		return errors.New("OpenCode сейчас нельзя перезагрузить")
	}
	s.restarting = true
	done := s.stopLocked()
	go s.finishRestart(done)
	return nil
}

func (s *openCodeService) finishRestart(previous <-chan struct{}) {
	if previous != nil {
		<-previous
	}
	s.mu.Lock()
	if s.closing {
		s.restarting = false
		s.mu.Unlock()
		return
	}
	s.startLocked()
	done := s.done
	s.mu.Unlock()

	if done != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		probing := true
		for probing {
			if state, _ := probeOpenCode(ctx); state == "ready" {
				break
			}
			select {
			case <-done:
				probing = false
			case <-ctx.Done():
				probing = false
			case <-ticker.C:
			}
		}
	}
	s.mu.Lock()
	s.restarting = false
	s.mu.Unlock()
}

func (s *openCodeService) status(ctx context.Context) openCodeStatus {
	s.mu.Lock()
	status := openCodeStatus{Enabled: s.enabled}
	process, started, stopping, detail := s.process, s.started, s.stopping, s.detail
	restarting := s.restarting
	s.mu.Unlock()
	switch {
	case restarting:
		status.State = "restarting"
	case !stopping.IsZero():
		status.State = "stopping"
		if time.Since(stopping) >= 5*time.Second {
			status.Detail = "OpenCode не завершился за 5 секунд. Система ещё не остановила процесс."
		}
	case !status.Enabled:
		status.State = "disabled"
	case process == nil:
		status.State, status.Detail = "failed", detail
	default:
		status.State, status.Detail = probeOpenCode(ctx)
		if status.State == "unavailable" && time.Since(started) < 15*time.Second {
			status.State = "starting"
		}
	}
	status.Ready = status.State == "ready"
	return status
}

var openCodeProbeClient = &http.Client{
	Timeout: 4 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func probeOpenCode(ctx context.Context) (state, detail string) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, openCodeInternal+"/api/info", nil)
	req.SetBasicAuth("opencode", os.Getenv("OPENCODE_PASSWORD"))
	res, err := openCodeProbeClient.Do(req)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "unavailable", "OpenCode не ответил на /api/info за 4 секунды."
	case errors.Is(err, syscall.ECONNREFUSED):
		return "unavailable", "OpenCode ещё не принимает соединения на порту 4096."
	case err != nil:
		return "unavailable", "Не удалось соединиться с процессом OpenCode."
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return "ready", ""
	case http.StatusUnauthorized, http.StatusForbidden:
		return "unavailable", fmt.Sprintf("OpenCode отклонил внутреннюю авторизацию (HTTP %d).", res.StatusCode)
	default:
		return "unavailable", fmt.Sprintf("Проверка /api/info вернула HTTP %d.", res.StatusCode)
	}
}

func (s *openCodeService) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if err := s.restart(); err != nil {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		jsonResponse(w, http.StatusOK, openCodeStatus{Enabled: true, State: "restarting"})
		return
	}
	if r.Method == http.MethodPut {
		var input struct{ Enabled *bool }
		if readJSON(w, r, &input, 1024) != nil || input.Enabled == nil {
			fail(w, http.StatusBadRequest, "Укажите состояние OpenCode")
			return
		}
		if err := s.setEnabled(*input.Enabled); err != nil {
			log.Printf("change OpenCode state: %v", err)
			fail(w, http.StatusConflict, "Не удалось переключить OpenCode. Повторите попытку.")
			return
		}
	}
	jsonResponse(w, http.StatusOK, s.status(r.Context()))
}

func (s *openCodeService) reload(ctx context.Context) error {
	s.mu.Lock()
	enabled := s.enabled
	s.mu.Unlock()
	if !enabled {
		return nil
	}
	return reloadOpenCode(ctx)
}
