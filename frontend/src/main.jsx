import React, { useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import Settings from './settings.jsx';
import './style.css';

const statuses = {
  running: 'Выполняется',
  stopping: 'Останавливается',
  succeeded: 'Завершена',
  failed: 'Ошибка',
  stopped: 'Остановлена',
  interrupted: 'Прервана',
  pending: 'Ждёт подтверждения',
  rejected: 'Отклонена',
};
const active = new Set(['running', 'stopping']);
const dateFormat = new Intl.DateTimeFormat('ru', { dateStyle: 'short', timeStyle: 'short' });

async function api(path, method = 'GET', body) {
  const response = await fetch('/api' + path, {
    method,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    cache: 'no-store',
  });
  const result = await response.json().catch(() => null);
  if (!response.ok) {
    if (response.status === 401 && path !== '/login' && path !== '/me') {
      window.dispatchEvent(new Event('conti:expired'));
    }
    throw new Error(result?.error || 'Сервис недоступен');
  }
  return result;
}

function Brand() {
  return <div className="brand"><span className="mark" aria-hidden="true">&gt;_</span> Conti Driver</div>;
}

function Login({ onLogin }) {
  const [problem, setProblem] = useState('');
  const [busy, setBusy] = useState(false);
  async function submit(event) {
    event.preventDefault();
    setBusy(true);
    setProblem('');
    const form = new FormData(event.currentTarget);
    try {
      onLogin(await api('/login', 'POST', Object.fromEntries(form)));
    } catch (error) {
      setProblem(error.message);
    } finally {
      setBusy(false);
    }
  }
  return <main className="login-layout">
    <section className="panel login-panel">
      <Brand />
      <h1>Вход в панель</h1>
      <form className="form" onSubmit={submit}>
        <label>Логин<input name="login" autoComplete="username" required autoFocus /></label>
        <label>Пароль<input name="password" type="password" autoComplete="current-password" required /></label>
        {problem && <p role="alert" className="error">{problem}</p>}
        <button className="primary" disabled={busy}>{busy ? 'Вход…' : 'Войти'}</button>
      </form>
    </section>
  </main>;
}

function Status({ ok, children }) {
  return <span className="service"><span className={ok ? 'dot up' : 'dot'} />{children}</span>;
}

function Console({ base, id, update, report }) {
  const [details, setDetails] = useState(null);
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const box = useRef(null);
  const follow = useRef(true);
  useEffect(() => {
    let alive = true;
    let timer;
    let offset = 0;
    let output = '';
    const decoder = new TextDecoder();
    async function read() {
      try {
        const data = await api(base + '/runs/' + encodeURIComponent(id) + '/log?offset=' + offset);
        if (!alive) return;
        const chunk = Uint8Array.from(atob(data.output), character => character.charCodeAt(0));
        offset = data.next;
        const drained = chunk.length < 65536 && !active.has(data.run.status);
        output += decoder.decode(chunk, { stream: !drained });
        if (output.length > 500000) {
          output = '… предыдущий вывод сохранён в журнале контейнера …\n' + output.slice(-480000);
        }
        setDetails(data.run);
        setText(output);
        // Pending push requests may later be approved elsewhere.
        if (!drained || data.run.status === 'pending') {
          timer = setTimeout(read, chunk.length === 65536 ? 0 : 650);
        }
      } catch (error) {
        if (alive) {
          report(error.message);
          timer = setTimeout(read, 2500);
        }
      }
    }
    read();
    return () => { alive = false; clearTimeout(timer); };
  }, [base, id, report]);
  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [text]);
  async function stop() {
    setBusy(true);
    try {
      await api(base + '/runs/' + id + '/stop', 'POST');
      update();
    } catch (error) {
      report(error.message);
    } finally {
      setBusy(false);
    }
  }
  return <section className="panel console">
    <div className="section-head">
      <h2>Вывод команды</h2>
      <div className="actions">
        {details && <span className={'run-status ' + details.status}>{statuses[details.status]}</span>}
        {details?.exitCode != null && <span className="exit">Код {details.exitCode}</span>}
        {details?.status === 'running' && <button className="danger small" onClick={stop} disabled={busy}>Остановить</button>}
      </div>
    </div>
    {details?.command && <p className="command-caption"><code>{details.user || 'root'} · {details.dir}</code><code>{details.command}</code></p>}
    <pre ref={box} tabIndex={0} aria-label="Вывод команды"
      onScroll={event => {
        const element = event.currentTarget;
        follow.current = element.scrollHeight - element.scrollTop - element.clientHeight < 24;
      }}>{text || (details ? 'Вывод пока пуст.' : 'Загружаем вывод…')}</pre>
  </section>;
}

function SessionCleanup({ base, report }) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState('');
  const [sessions, setSessions] = useState(null);
  const [busy, setBusy] = useState('');
  useEffect(() => {
    if (!open) return;
    let active = true;
    const timer = setTimeout(async () => {
      try {
        const results = await api(base + '/sessions?search=' + encodeURIComponent(search));
        if (active) setSessions(results);
      } catch (error) {
        if (active) report(error.message);
      }
    }, 250);
    return () => { active = false; clearTimeout(timer); };
  }, [base, open, search, report]);

  async function remove(session) {
    if (!window.confirm('Удалить сессию «' + session.title + '»? История этой сессии будет удалена.')) return;
    setBusy(session.id);
    try {
      await api(base + '/sessions/' + encodeURIComponent(session.id), 'DELETE');
      setSessions(previous => previous?.filter(item => item.id !== session.id));
    } catch (error) {
      report(error.message);
    } finally {
      setBusy('');
    }
  }

  return <details className="panel block session-cleanup" onToggle={event => {
    setOpen(event.currentTarget.open);
    setSessions(null);
  }}>
    <summary>Удаление сессий OpenCode</summary>
    <div className="form"><label>Поиск по заголовку
      <input value={search} onChange={event => { setSearch(event.target.value); setSessions(null); }} />
    </label></div>
    {sessions === null && <p className="muted">Загружаем сессии…</p>}
    {sessions?.length === 0 && <p className="muted">Сессии не найдены.</p>}
    <ul className="records">
      {sessions?.map(session => <li className="session-row" key={session.id}>
        <div><strong>{session.title}</strong><code>{session.directory}</code></div>
        <button className="small danger" disabled={!!busy} onClick={() => remove(session)}>Удалить</button>
      </li>)}
    </ul>
  </details>;
}

const openCodeLabels = {
  ready: 'доступен',
  disabled: 'выключен',
  starting: 'запускается',
  stopping: 'останавливается',
  restarting: 'перезагружается',
  failed: 'завершился с ошибкой',
  unavailable: 'недоступен',
  unknown: 'недоступен',
};

function OpenCodeControls({ space, base, onChange, report }) {
  const [busy, setBusy] = useState(false);
  const state = space?.openCodeState;
  const [detailsOpen, setDetailsOpen] = useState(() => location.hash === '#opencode-details');

  const locked = busy || !state || ['unknown', 'stopping', 'restarting'].includes(state);

  async function change(path, method, body) {
    setBusy(true);
    report('');
    try {
      onChange(await api(base + path, method, body));
    } catch (error) {
      report(error.message);
    } finally {
      setBusy(false);
    }
  }

  return <>
    <div className="services">
      <Status ok={space?.openCode}>OpenCode {openCodeLabels[state] || 'проверяется'}</Status>
      <label className="service-switch">
        <input type="checkbox" role="switch" aria-label="Включить OpenCode"
          checked={!!space?.openCodeEnabled}
          disabled={locked}
          onChange={event => change('/opencode', 'PUT', { enabled: event.target.checked })} />
        Включён
      </label>
      <button type="button" className="small" disabled={locked || !space?.openCodeEnabled}
        onClick={() => change('/opencode/restart', 'POST')}>Перезагрузить OpenCode</button>
      <Status ok={space?.runner}>Исполнитель {space ? space.runner ? 'доступен' : 'недоступен' : 'проверяется'}</Status>
    </div>
    {space?.openCodeDetail && <details id="opencode-details" className="service-details" open={detailsOpen}
      onToggle={event => setDetailsOpen(event.currentTarget.open)}>
      <summary>Посмотреть причину</summary>
      <p>{space.openCodeDetail}</p>
    </details>}
  </>;
}

const dockerActions = {
  restart: 'Перезапустить Docker-контейнер',
  rebuild: 'Пересобрать Docker-контейнер',
};

const dockerProgress = {
  building: 'Собирается новый образ…',
  restarting: 'Контейнер перезапускается…',
  recreating: 'Контейнер пересоздаётся. Проверяем готовность…',
  checking: 'Проверяем готовность контейнера…',
};

const dockerFailures = {
  building: 'Сборка образа завершилась ошибкой. Текущий контейнер продолжает работать.',
  restarting: 'Не удалось перезапустить контейнер.',
  recreating: 'Не удалось пересоздать контейнер или дождаться его готовности.',
  checking: 'Контейнер не прошёл проверку готовности после перезапуска.',
  interrupted: 'Контроллер остановился во время операции Docker.',
};

function DockerControls() {
  const [status, setStatus] = useState(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useEffect(() => {
    if (busy) return;
    let alive = true;
    let timer;
    async function read() {
      try {
        const current = await api('/docker');
        if (alive) setStatus(current);
        if (current.state === 'disabled') return;
      } catch {
        if (alive) setStatus(previous => previous?.state in dockerProgress ? previous : null);
      }
      if (alive) timer = setTimeout(read, 2000);
    }
    read();
    return () => { alive = false; clearTimeout(timer); };
  }, [busy]);

  async function perform(action) {
    if (action === 'rebuild' && !window.confirm(
      'Docker-контейнер будет пересоздан. Текущие задачи прервутся, установленные вручную системные пакеты могут исчезнуть. После пересборки потребуется снова войти в панель. Продолжить?'
    )) return;
    setBusy(true);
    setError('');
    try {
      setStatus(await api('/docker/' + action, 'POST'));
    } catch (problem) {
      setError(problem.message);
    } finally {
      setBusy(false);
    }
  }

  const progress = dockerProgress[status?.state];
  const result = status?.state === 'succeeded' ?
    status.action === 'rebuild' ? 'Контейнер пересобран и готов.' : 'Контейнер перезапущен и готов.' :
    status?.state === 'failed' ? dockerFailures[status.failure] || 'Операция Docker завершилась ошибкой.' : '';
  return <section className="panel block">
    <h2>Docker-контейнер</h2>
    <div className="actions">
      {Object.entries(dockerActions).map(([action, label]) => <button key={action} type="button"
        disabled={busy || !status || status.state === 'disabled' || !!progress}
        onClick={() => perform(action)}>{label}</button>)}
    </div>
    <p role="status">{progress || result || (status?.state === 'disabled' ? 'Управление Docker не настроено.' :
      !status ? 'Проверяем доступность контроллера Docker…' : '')}</p>
    {error && <p role="alert" className="error">{error}</p>}
  </section>;
}

function OpenAIStatus({ result }) {
  const labels = {
    reachable: 'API OpenAI доступен (HTTP 401)',
    network_error: 'API OpenAI · ошибка соединения',
    api_error: `API OpenAI · ответ HTTP ${result?.httpStatus}`,
  };
  return <Status ok={result?.state === 'reachable'}>{labels[result?.state] || 'API OpenAI · ждём первой проверки'}</Status>;
}

function Dashboard({ user, onLogout }) {
  const [settingsOpen, setSettingsOpen] = useState(() => new URLSearchParams(location.search).get('view') === 'settings');
  const [commandUser, setCommandUser] = useState('conti');
  const [spaces, setSpaces] = useState([]);
  const [id, setID] = useState(() => {
    const run = new URLSearchParams(location.search).get('run') || '';
    return /^[a-f0-9]{32}$/.test(run) ? run : '';
  });
  const [runs, setRuns] = useState([]);
  const [pushes, setPushes] = useState([]);
  const [problem, setProblem] = useState('');
  const [busy, setBusy] = useState('');
  const [refresh, setRefresh] = useState(0);
  const [spaceRefresh, setSpaceRefresh] = useState(0);
  const base = '/workspaces/beta';
  const space = spaces[0];
  const pending = pushes.filter(item => item.status === 'pending');

  function update() { setRefresh(value => value + 1); }
  function showSettings(open) {
    const next = new URL(location.href);
    if (open) next.searchParams.set('view', 'settings');
    else next.searchParams.delete('view');
    history.replaceState(null, '', next);
    setSettingsOpen(open);
  }
  useEffect(() => {
    const next = new URL(location.href);
    next.searchParams.delete('workspace');
    if (id) next.searchParams.set('run', id);
    else next.searchParams.delete('run');
    history.replaceState(null, '', next);
  }, [id]);
  useEffect(() => {
    let alive = true;
    let timer;
    async function read() {
      try {
        const values = await api('/workspaces');
        if (alive) setSpaces(values);
      } catch (error) {
        if (alive) setProblem(error.message);
      } finally {
        if (alive) timer = setTimeout(read, 5000);
      }
    }
    read();
    return () => { alive = false; clearTimeout(timer); };
  }, [spaceRefresh]);
  useEffect(() => {
    let alive = true;
    let timer;
    async function read() {
      try {
        const [commands, approvals] = await Promise.all([api(base + '/runs'), api(base + '/pushes')]);
        if (alive) { setRuns(commands); setPushes(approvals); }
      } catch (error) {
        if (alive) setProblem(error.message);
      } finally {
        if (alive) timer = setTimeout(read, 2000);
      }
    }
    read();
    return () => { alive = false; clearTimeout(timer); };
  }, [base, refresh]);

  async function start(event) {
    event.preventDefault();
    setBusy('command');
    setProblem('');
    try {
      const form = new FormData(event.currentTarget);
      const result = await api(base + '/runs', 'POST', Object.fromEntries(form));
      setID(result.id);
      update();
    } catch (error) {
      setProblem(error.message);
    } finally {
      setBusy('');
    }
  }

  async function decide(record, action) {
    if (action === 'approve' && !window.confirm(
      'Отправить коммит ' + record.push.commit + '\nв ' + record.push.remote + '\nветка ' + record.push.branch + '?'
    )) return;
    setBusy(record.id);
    setProblem('');
    try {
      await api(base + '/pushes/' + record.id + '/' + action, 'POST');
      setID(record.id);
      update();
    } catch (error) {
      setProblem(error.message);
    } finally {
      setBusy('');
    }
  }

  async function logout() {
    try {
      await api('/logout', 'POST');
      onLogout();
    } catch (error) {
      setProblem(error.message);
    }
  }
  return <>
    <header className="top"><div className="top-inner"><Brand /><div className="actions">
      <span className="username">{user.login}</span>
      <button className="small" aria-pressed={settingsOpen} onClick={() => showSettings(!settingsOpen)}>
        {settingsOpen ? 'В панель' : 'Настройки'}
      </button>
      <button className="small" onClick={logout}>Выйти</button>
    </div></div></header>
    {settingsOpen ? <Settings api={api} /> : <main className="dashboard">
      <section className="panel workspace">
        <div>
          <h1>Рабочее пространство</h1>
          <OpenCodeControls space={space} base={base} report={setProblem} onChange={status => {
            setSpaces(previous => previous.map(item => item.id === space.id ? { ...item, ...status } : item));
            setSpaceRefresh(value => value + 1);
          }} />
          <div className="services"><OpenAIStatus result={space?.openAI} /></div>
        </div>
        {space?.openCode && <a className="primary link-button" href={space.webUrl} target="_blank" rel="noopener noreferrer">Открыть OpenCode <span aria-hidden="true">↗</span></a>}
      </section>
      {problem && <div role="alert" className="error notice"><span>{problem}</span><button className="small" onClick={() => setProblem('')}>Закрыть</button></div>}
      <div className="grid">
        <div className="stack">
          <section className="panel block">
            <h2>Ручная команда</h2>
            <form className="form" onSubmit={start}>
              <label>Запустить от имени<select name="user" value={commandUser}
                onChange={event => setCommandUser(event.target.value)}>
                <option value="conti">conti</option>
                <option value="root">root · администратор</option>
              </select></label>
              <label>Рабочий каталог<input name="dir" defaultValue="/workspace" required spellCheck="false" className="mono" /></label>
              <label>Команда<textarea name="command" placeholder="git status" rows="3" required spellCheck="false" /></label>
              <button className="primary" disabled={!space?.runner || busy !== ''}>{busy === 'command' ? 'Запускаем…' : 'Запустить'}</button>
            </form>
          </section>
          {id && <Console key={id} base={base} id={id} update={update} report={setProblem} />}
          {space?.openCode && <SessionCleanup base={base} report={setProblem} />}
        </div>
        <div className="stack">
          <DockerControls />
          {pending.length > 0 && <section className="panel block">
            <h2>Согласования Git</h2>
            {pushes.length > 0 && <ul className="records">
              {pushes.map(record => <li className="record" key={record.id}>
                <button className="record-link" aria-pressed={record.id === id} onClick={() => setID(record.id)}>
                  <strong>{record.push.target} → {record.push.branch}</strong>
                  <span className={'run-status ' + record.status}>{statuses[record.status]}</span>
                </button>
                <code className="record-detail">{record.push.remote}</code>
                <code className="record-detail">{record.push.commit}</code>
                {record.status === 'pending' && <div className="actions push-actions">
                  <button className="small primary" disabled={!!busy} onClick={() => decide(record, 'approve')}>Подтвердить push</button>
                  <button className="small" disabled={!!busy} onClick={() => decide(record, 'reject')}>Отклонить</button>
                </div>}
              </li>)}
            </ul>}
          </section>}
          <section className="panel block">
            <h2>История запусков</h2>
            {!runs.length && <p className="muted">Команды ещё не запускались.</p>}
            <ul className="records history-list">
              {runs.map(record => <li key={record.id}>
                <button className="record-link" aria-pressed={record.id === id} onClick={() => setID(record.id)}>
                  <strong className="mono">{record.command}</strong>
                  <span className={'run-status ' + record.status}>{statuses[record.status]}</span>
                  <span className="record-date">{record.user || 'root'} · {dateFormat.format(new Date(record.created))}</span>
                </button>
              </li>)}
            </ul>
          </section>
        </div>
      </div>
    </main>}
  </>;
}

function App() {
  const [user, setUser] = useState(undefined);
  useEffect(() => {
    let alive = true;
    api('/me').then(value => alive && setUser(value), () => alive && setUser(null));
    const expire = () => setUser(null);
    window.addEventListener('conti:expired', expire);
    return () => { alive = false; window.removeEventListener('conti:expired', expire); };
  }, []);
  if (user === undefined) return <main className="login-layout"><p>Загружаем панель…</p></main>;
  return user ? <Dashboard user={user} onLogout={() => setUser(null)} /> : <Login onLogin={setUser} />;
}

createRoot(document.getElementById('root')).render(<App />);
