package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const maxRunning = 8
const logChunk = 64 << 10

var idPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

type run struct {
	ID       string    `json:"id"`
	Command  string    `json:"command,omitempty"`
	User     string    `json:"user,omitempty"`
	Dir      string    `json:"dir,omitempty"`
	Status   string    `json:"status"`
	Created  time.Time `json:"created"`
	ExitCode *int      `json:"exitCode,omitempty"`
	Push     *push     `json:"push,omitempty"`
}

type activeRun struct {
	cmd  *exec.Cmd
	done chan struct{}
}

type journal struct {
	mu       sync.Mutex
	db       *sql.DB
	settings *workerSettings
	opencode *openCodeService
	root     string
	runs     map[string]run
	active   map[string]*activeRun
	closing  bool
	remotes  map[string]string
}

func loadJournal(root string, remotes map[string]string) (*journal, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	db, err := openSQLite(filepath.Join(root, "runs.sqlite"),
		"CREATE TABLE IF NOT EXISTS runs (id TEXT PRIMARY KEY, document BLOB NOT NULL)")
	if err != nil {
		return nil, err
	}
	j := &journal{db: db, root: root, runs: make(map[string]run), active: make(map[string]*activeRun), remotes: remotes}
	if err := j.loadRecords(); err != nil {
		db.Close()
		return nil, err
	}
	return j, nil
}

func (j *journal) path(id, name string) string {
	return filepath.Join(j.root, id, name)
}

func (j *journal) loadRecords() error {
	rows, err := j.db.Query("SELECT id, document FROM runs")
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var data []byte
		if err := rows.Scan(&id, &data); err != nil {
			rows.Close()
			return err
		}
		var record run
		if err := json.Unmarshal(data, &record); err != nil || record.ID != id || !idPattern.MatchString(id) {
			rows.Close()
			return fmt.Errorf("invalid SQLite run record %q", id)
		}
		j.runs[id] = record
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(j.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || !idPattern.MatchString(id) {
			continue
		}
		if _, exists := j.runs[id]; exists {
			continue
		}
		data, err := os.ReadFile(j.path(id, "run.json"))
		if errors.Is(err, os.ErrNotExist) {
			if err := os.RemoveAll(j.path(id, "")); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		var record run
		if err := json.Unmarshal(data, &record); err != nil || record.ID != id {
			return fmt.Errorf("invalid legacy run record %q", id)
		}
		j.runs[id] = record
		if err := j.save(record); err != nil {
			return err
		}
	}
	for id, record := range j.runs {
		if record.Status == "running" || record.Status == "stopping" {
			record.Status = "interrupted"
			if err := j.save(record); err != nil {
				return err
			}
			j.runs[id] = record
		}
		if record.Push != nil && record.Status != "pending" {
			j.cleanPush(id)
		}
	}
	return nil
}

func (j *journal) save(record run) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = j.db.Exec(`
		INSERT INTO runs (id, document) VALUES (?, ?)
		ON CONFLICT (id) DO UPDATE SET document = excluded.document
	`, record.ID, raw)
	return err
}

func (j *journal) start(record run, cmd *exec.Cmd) error {
	if j.closing || len(j.active) >= maxRunning {
		return errors.New("Исполнитель занят или останавливается")
	}
	output, err := os.OpenFile(j.path(record.ID, "output.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	record.Status = "running"
	if err := j.save(record); err != nil {
		output.Close()
		return err
	}
	j.runs[record.ID] = record
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = output, output
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(output, err)
		output.Close()
		record.Status = "failed"
		code := 127
		record.ExitCode = &code
		j.runs[record.ID] = record
		if err := j.save(record); err != nil {
			return err
		}
		if record.Push != nil {
			j.cleanPush(record.ID)
		}
		return nil
	}

	active := &activeRun{cmd: cmd, done: make(chan struct{})}
	j.active[record.ID] = active
	go func() {
		cmd.Wait()
		output.Sync()
		output.Close()
		j.mu.Lock()
		defer j.mu.Unlock()
		record := j.runs[record.ID]
		state := cmd.ProcessState.Sys().(syscall.WaitStatus)
		code := state.ExitStatus()
		if state.Signaled() {
			code = 128 + int(state.Signal())
		}
		switch {
		case j.closing:
			record.Status = "interrupted"
		case record.Status == "stopping":
			record.Status, record.ExitCode = "stopped", &code
		case code != 0:
			record.Status, record.ExitCode = "failed", &code
		default:
			record.Status, record.ExitCode = "succeeded", &code
		}
		if err := j.save(record); err != nil {
			log.Printf("persist %s: %v", record.ID, err)
		} else if record.Push != nil {
			j.cleanPush(record.ID)
		}
		j.runs[record.ID] = record
		delete(j.active, record.ID)
		close(active.done)
	}()
	return nil
}

func (j *journal) list(w http.ResponseWriter, includePushes bool) {
	j.mu.Lock()
	records := make([]run, 0)
	for _, record := range j.runs {
		if record.Status != "uploading" && (record.Push != nil) == includePushes {
			records = append(records, record)
		}
	}
	j.mu.Unlock()
	slices.SortFunc(records, func(a, b run) int { return b.Created.Compare(a.Created) })
	jsonResponse(w, http.StatusOK, records)
}

func (j *journal) startManual(w http.ResponseWriter, r *http.Request) {
	var input struct{ Command, Dir, User string }
	if readJSON(w, r, &input, 32<<10) != nil || input.Command == "" || !filepath.IsAbs(input.Dir) {
		fail(w, http.StatusBadRequest, "Укажите команду и абсолютный путь к рабочему каталогу")
		return
	}
	if input.User == "" {
		input.User = "root"
	}
	if input.User != "root" && input.User != "conti" {
		fail(w, http.StatusBadRequest, "Выберите root или conti")
		return
	}
	dir, err := os.Stat(input.Dir)
	if err != nil || !dir.IsDir() {
		fail(w, http.StatusBadRequest, "Рабочий каталог не найден")
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	record := run{ID: randomID(), Dir: input.Dir, Command: input.Command, User: input.User, Created: time.Now().UTC()}
	if err := os.Mkdir(j.path(record.ID, ""), 0700); err != nil {
		log.Print(err)
		fail(w, http.StatusInternalServerError, "Ошибка журнала")
		return
	}
	cmd := exec.Command("/bin/bash", "-c", input.Command)
	cmd.Dir = input.Dir
	if input.User == "conti" {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Credential: &syscall.Credential{Uid: contiUID, Gid: contiUID, Groups: []uint32{contiUID}},
		}
		cmd.Env = []string{
			"HOME=/home/conti", "USER=conti", "LOGNAME=conti", "SHELL=/bin/bash",
			"PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8",
			"OPENCODE_CONFIG=" + openCodeConfig,
		}
		for _, key := range networkEnv {
			if value, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
	}
	if err := j.start(record, cmd); err != nil {
		if _, saved := j.runs[record.ID]; !saved {
			os.RemoveAll(j.path(record.ID, ""))
		}
		fail(w, http.StatusServiceUnavailable, "Не удалось запустить команду")
		return
	}
	jsonResponse(w, http.StatusAccepted, j.runs[record.ID])
}

func (j *journal) logOutput(w http.ResponseWriter, r *http.Request) {
	offset := int64(0)
	if value := r.URL.Query().Get("offset"); value != "" {
		var err error
		offset, err = strconv.ParseInt(value, 10, 64)
		if err != nil || offset < 0 {
			fail(w, http.StatusBadRequest, "Некорректное смещение")
			return
		}
	}
	j.mu.Lock()
	record, ok := j.runs[r.PathValue("id")]
	j.mu.Unlock()
	if !ok {
		fail(w, http.StatusNotFound, "Запуск не найден")
		return
	}
	data := make([]byte, logChunk)
	var n int
	file, err := os.Open(j.path(record.ID, "output.log"))
	if err == nil {
		defer file.Close()
		n, err = file.ReadAt(data, offset)
	}
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrNotExist) {
		fail(w, http.StatusInternalServerError, "Ошибка чтения журнала")
		return
	}
	jsonResponse(w, http.StatusOK, struct {
		Run    run    `json:"run"`
		Output []byte `json:"output"`
		Next   int64  `json:"next"`
	}{record, data[:n], offset + int64(n)})
}

func (j *journal) stop(w http.ResponseWriter, r *http.Request) {
	j.mu.Lock()
	defer j.mu.Unlock()
	record, exists := j.runs[r.PathValue("id")]
	active := j.active[record.ID]
	if !exists {
		fail(w, http.StatusNotFound, "Запуск не найден")
		return
	}
	if record.Status != "running" || active == nil {
		fail(w, http.StatusConflict, "Запуск уже остановлен или завершён")
		return
	}
	record.Status = "stopping"
	if err := j.save(record); err != nil {
		fail(w, http.StatusInternalServerError, "Ошибка журнала")
		return
	}
	j.runs[record.ID] = record
	syscall.Kill(-active.cmd.Process.Pid, syscall.SIGTERM)
	go func() {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		// Kill remaining members even when the shell exits before its children.
		<-timer.C
		syscall.Kill(-active.cmd.Process.Pid, syscall.SIGKILL)
	}()
	jsonResponse(w, http.StatusAccepted, record)
}

func localListener(path string, dirMode, socketMode os.FileMode, group int) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, err
	}
	if group >= 0 {
		if err := os.Chown(dir, 0, group); err != nil {
			return nil, err
		}
	}
	if err := os.Chmod(dir, dirMode); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if group >= 0 {
		err = os.Chown(path, 0, group)
	}
	if err == nil {
		err = os.Chmod(path, socketMode)
	}
	if err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

func (j *journal) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	if j.opencode != nil {
		mux.HandleFunc("GET /opencode", j.opencode.handle)
		mux.HandleFunc("PUT /opencode", j.opencode.handle)
		mux.HandleFunc("POST /opencode/restart", j.opencode.handle)
	}
	mux.HandleFunc("GET /runs", func(w http.ResponseWriter, _ *http.Request) { j.list(w, false) })
	mux.HandleFunc("POST /runs", j.startManual)
	if j.settings != nil {
		mux.HandleFunc("PUT /settings", j.settings.handle)
	}
	mux.HandleFunc("GET /pushes", func(w http.ResponseWriter, _ *http.Request) { j.list(w, true) })
	mux.HandleFunc("GET /runs/{id}/log", j.logOutput)
	mux.HandleFunc("POST /runs/{id}/stop", j.stop)
	mux.HandleFunc("POST /pushes/{id}/approve", j.approve)
	mux.HandleFunc("POST /pushes/{id}/reject", j.reject)
	return mux
}

func runWorker() error {
	remotes, err := loadRemotes(env("PUSH_REMOTES", "/etc/conti/remotes.json"))
	if err != nil {
		return err
	}
	j, err := loadJournal(env("RUNS_DIR", "/var/lib/conti"), remotes)
	if err != nil {
		return err
	}
	defer j.db.Close()
	j.opencode, err = newOpenCodeService(j.root)
	if err != nil {
		return err
	}
	defer j.opencode.close()
	j.settings = &workerSettings{applied: -1, dir: "/var/lib/conti-opencode", base: "/etc/conti/opencode.json", reload: j.opencode.reload}
	admin, err := localListener(env("RUNNER_SOCKET", "/sockets/runner.sock"), 0750, 0660, 10001)
	if err != nil {
		return err
	}
	defer admin.Close()
	submit, err := localListener(env("SUBMIT_SOCKET", "/run/conti-submit/push.sock"), 0755, 0666, -1)
	if err != nil {
		return err
	}
	defer submit.Close()
	public := http.NewServeMux()
	public.HandleFunc("POST /pushes", j.submit)
	adminServer := &http.Server{Handler: j.handler(), ReadHeaderTimeout: 5 * time.Second}
	submitServer := &http.Server{Handler: public, ReadTimeout: 3 * time.Minute, ReadHeaderTimeout: 5 * time.Second}
	results := make(chan error, 2)
	go func() { results <- adminServer.Serve(admin) }()
	go func() { results <- submitServer.Serve(submit) }()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	j.opencode.mu.Lock()
	if j.opencode.enabled {
		j.opencode.startLocked()
	}
	j.opencode.mu.Unlock()
	select {
	case err := <-results:
		return err
	case <-ctx.Done():
		j.mu.Lock()
		j.closing = true
		var waiting []chan struct{}
		for _, active := range j.active {
			syscall.Kill(-active.cmd.Process.Pid, syscall.SIGKILL)
			waiting = append(waiting, active.done)
		}
		j.mu.Unlock()
		j.opencode.close()
		for _, done := range waiting {
			<-done
		}
		return nil
	}
}
