package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const bundleLimit = 256 << 20
const maxPending = 8

var targetName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)
var commitHash = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)

type push struct {
	Target string `json:"target"`
	Remote string `json:"remote"`
	Branch string `json:"branch"`
	Commit string `json:"commit"`
}

func loadRemotes(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var remotes map[string]string
	if err := json.Unmarshal(data, &remotes); err != nil {
		return nil, err
	}
	for name, address := range remotes {
		parsed, err := url.Parse(address)
		if !targetName.MatchString(name) || err != nil || parsed.Hostname() == "" || parsed.Path == "" ||
			(parsed.Scheme != "https" && parsed.Scheme != "ssh") || parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, fmt.Errorf("invalid HTTPS/SSH push remote %q", name)
		}
		if parsed.User != nil {
			if _, password := parsed.User.Password(); password || parsed.Scheme == "https" {
				return nil, fmt.Errorf("credentials are not allowed in push remote %q", name)
			}
		}
	}
	return remotes, nil
}

func (j *journal) submit(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	payload := push{Target: query.Get("target"), Branch: query.Get("branch"), Commit: query.Get("commit")}
	payload.Remote = j.remotes[payload.Target]
	if payload.Remote == "" || !commitHash.MatchString(payload.Commit) || len(payload.Branch) > 250 ||
		exec.Command("/usr/bin/git", "check-ref-format", "refs/heads/"+payload.Branch).Run() != nil {
		fail(w, http.StatusBadRequest, "Неизвестная цель или некорректная ветка либо коммит")
		return
	}
	j.mu.Lock()
	pending := 0
	for _, record := range j.runs {
		if record.Status == "pending" || record.Status == "uploading" {
			pending++
		}
	}
	if j.closing || pending >= maxPending {
		j.mu.Unlock()
		fail(w, http.StatusServiceUnavailable, "Очередь согласований заполнена")
		return
	}
	record := run{ID: randomID(), Push: &payload, Created: time.Now().UTC(), Status: "uploading"}
	j.runs[record.ID] = record
	j.mu.Unlock()

	saved := false
	defer func() {
		if !saved {
			os.RemoveAll(j.path(record.ID, ""))
			j.mu.Lock()
			delete(j.runs, record.ID)
			j.mu.Unlock()
		}
	}()
	if err := os.Mkdir(j.path(record.ID, ""), 0700); err != nil {
		fail(w, http.StatusInternalServerError, "Ошибка журнала")
		return
	}
	file, err := os.OpenFile(j.path(record.ID, "push.bundle"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		fail(w, http.StatusInternalServerError, "Ошибка журнала")
		return
	}
	n, copyErr := io.Copy(file, http.MaxBytesReader(w, r.Body, bundleLimit))
	err = errors.Join(copyErr, file.Sync(), file.Close())
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		fail(w, http.StatusRequestEntityTooLarge, "Размер Git bundle превышает 256 МиБ")
		return
	}
	if err != nil || n == 0 {
		fail(w, http.StatusBadRequest, "Не удалось принять Git bundle")
		return
	}
	record.Status = "pending"
	if err := j.save(record); err != nil {
		fail(w, http.StatusInternalServerError, "Ошибка журнала")
		return
	}
	j.mu.Lock()
	j.runs[record.ID] = record
	j.mu.Unlock()
	saved = true
	jsonResponse(w, http.StatusAccepted, record)
}

func (j *journal) pending(w http.ResponseWriter, r *http.Request) (run, bool) {
	record, ok := j.runs[r.PathValue("id")]
	switch {
	case !ok || record.Push == nil:
		fail(w, http.StatusNotFound, "Запрос не найден")
	case record.Status != "pending":
		fail(w, http.StatusConflict, "Запрос уже обработан")
	default:
		return record, true
	}
	return run{}, false
}

const pushScript = `
bundle=$1
remote=$2
ref=$3
expected=$4
stage=$5
case ${#expected} in
  40) format=sha1 ;;
  64) format=sha256 ;;
  *) exit 1 ;;
esac
git init --quiet --bare --template= --object-format="$format" "$stage"
git -C "$stage" -c fetch.fsckObjects=true fetch --quiet --no-tags --no-recurse-submodules -- "$bundle" HEAD
actual=$(git -C "$stage" rev-parse --verify 'FETCH_HEAD^{commit}')
if [ "$actual" != "$expected" ]; then
  printf '%s\n' 'Commit in bundle differs from approved commit' >&2
  exit 1
fi
git -C "$stage" \
  -c core.hooksPath=/dev/null \
  -c http.followRedirects=false \
  -c credential.useHttpPath=true \
  -c 'credential.helper=!lookup() { if [ "$1" = get ]; then git credential-store --file=/root/.git-credentials get; fi; }; lookup' \
  push --no-verify --no-follow-tags -- "$remote" "$expected:$ref"
`

func (j *journal) approve(w http.ResponseWriter, r *http.Request) {
	j.mu.Lock()
	defer j.mu.Unlock()
	record, ok := j.pending(w, r)
	if !ok {
		return
	}
	info := record.Push
	if info.Remote != j.remotes[info.Target] {
		fail(w, http.StatusConflict, "Адрес цели изменился. Отклоните запрос и создайте новый.")
		return
	}
	cmd := exec.Command("/bin/bash", "-euc", pushScript, "conti-push", j.path(record.ID, "push.bundle"),
		info.Remote, "refs/heads/"+info.Branch, info.Commit, j.path(record.ID, "push-objects"))
	cmd.Dir = "/"
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "HOME=/root", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=yes",
	}
	if err := j.start(record, cmd); err != nil {
		fail(w, http.StatusServiceUnavailable, "Не удалось запустить git push")
		return
	}
	jsonResponse(w, http.StatusAccepted, j.runs[record.ID])
}

func (j *journal) reject(w http.ResponseWriter, r *http.Request) {
	j.mu.Lock()
	defer j.mu.Unlock()
	record, ok := j.pending(w, r)
	if !ok {
		return
	}
	record.Status = "rejected"
	if err := j.save(record); err != nil {
		fail(w, http.StatusInternalServerError, "Ошибка журнала")
		return
	}
	j.runs[record.ID] = record
	j.cleanPush(record.ID)
	jsonResponse(w, http.StatusOK, record)
}

func (j *journal) cleanPush(id string) {
	if err := os.Remove(j.path(id, "push.bundle")); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("remove push bundle %s: %v", id, err)
	}
	if err := os.RemoveAll(j.path(id, "push-objects")); err != nil {
		log.Printf("remove push staging %s: %v", id, err)
	}
}

func requestPush(target, branch string) error {
	commit, err := exec.Command("git", "rev-parse", "--verify", "HEAD^{commit}").Output()
	if err != nil {
		return err
	}
	file, err := os.CreateTemp("", "conti-push-*.bundle")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	cmd := exec.Command("git", "bundle", "create", "-", "HEAD")
	cmd.Stdout, cmd.Stderr = file, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	size, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if size > bundleLimit {
		return errors.New("Git bundle exceeds 256 MiB")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	query := url.Values{"target": {target}, "branch": {branch}, "commit": {strings.TrimSpace(string(commit))}}
	req, err := http.NewRequest(http.MethodPost, "http://runner/pushes?"+query.Encode(), file)
	if err != nil {
		return err
	}
	req.ContentLength = size
	client := unixClient(env("SUBMIT_SOCKET", "/run/conti-submit/push.sock"))
	client.Timeout = 3 * time.Minute
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("push request: %s %s", response.Status, body)
	}
	var record run
	if err := json.NewDecoder(response.Body).Decode(&record); err != nil {
		return err
	}
	fmt.Printf("Запрос %s ожидает подтверждения в панели\n", record.ID)
	return nil
}
