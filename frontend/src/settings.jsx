import React, { useEffect, useState } from 'react';

const labels = { beta: 'OpenCode' };
const happSubscriptions = { egor: 'Egor', v2: 'V2' };

function PasswordSettings({ api }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [saved, setSaved] = useState(false);

  async function submit(event) {
    event.preventDefault();
    const form = event.currentTarget;
    const { currentPassword, newPassword, confirmPassword } = Object.fromEntries(new FormData(form));
    setError('');
    setSaved(false);
    if (newPassword !== confirmPassword) {
      setError('Новые пароли не совпадают');
      return;
    }
    setBusy(true);
    try {
      await api('/settings/password', 'PUT', { currentPassword, newPassword });
      form.reset();
      setSaved(true);
    } catch (problem) {
      setError(problem.message);
    } finally {
      setBusy(false);
    }
  }

  return <section className="panel block">
    <h2>Смена пароля</h2>
    <form className="settings-form" onSubmit={submit}>
      <fieldset disabled={busy}>
        <div className="settings-fields">
          <label>Текущий пароль<input name="currentPassword" type="password" autoComplete="current-password" required /></label>
          <label>Новый пароль<input name="newPassword" type="password" autoComplete="new-password" required /></label>
          <label>Повторите новый пароль<input name="confirmPassword" type="password" autoComplete="new-password" required /></label>
        </div>
        <div className="actions">
          <button type="submit" className="primary">{busy ? 'Сохраняем…' : 'Сменить пароль'}</button>
          {saved && <span role="status">Пароль изменён</span>}
        </div>
        {error && <p role="alert" className="error">{error}</p>}
      </fieldset>
    </form>
  </section>;
}

function AgentInstructions({ api }) {
  const [markdown, setMarkdown] = useState(null);
  const [error, setError] = useState('');
  useEffect(() => {
    let alive = true;
    api('/settings/agent-instructions').then(data => {
      if (alive) setMarkdown(data.markdown);
    }).catch(problem => {
      if (alive) setError(problem.message);
    });
    return () => { alive = false; };
  }, [api]);

  return <section className="panel block settings-instructions">
    <h2 id="agent-instructions-heading">Инструкции OpenCode</h2>
    {error ? <p role="alert" className="error">{error}</p> :
      markdown === null ? <p role="status">Загружаем инструкции…</p> :
      markdown === '' ? <p className="muted">Общие инструкции отсутствуют.</p> :
      <textarea aria-labelledby="agent-instructions-heading" value={markdown} rows={12} readOnly />}
  </section>;
}

function HappSettings({ api }) {
  const [status, setStatus] = useState(null);
  const [selection, setSelection] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const pending = status?.switching || status === null;

  useEffect(() => {
    if (!pending) return;
    let active = true;
    let timer;
    async function refresh() {
      try {
        const data = await api('/happ');
        if (!active) return;
        setStatus(data);
        setSelection(data.active);
        if (data.switching) timer = setTimeout(refresh, 2000);
      } catch (problem) {
        if (active) {
          setError(problem.message);
          timer = setTimeout(refresh, 5000);
        }
      }
    }
    refresh();
    return () => { active = false; clearTimeout(timer); };
  }, [api, pending]);

  async function switchSubscription(event) {
    event.preventDefault();
    setBusy(true);
    setError('');
    try {
      const data = await api('/happ', 'PUT', { subscription: selection });
      setStatus(data);
      setSelection(data.active);
    } catch (problem) {
      setError(problem.message);
      try {
        const data = await api('/happ');
        setStatus(data);
        if (data.switching) setSelection(data.active);
      } catch {
        // Keep the switching error and the last known status.
      }
    } finally {
      setBusy(false);
    }
  }

  if (status?.available === false) return null;

  const switching = busy || status?.switching;
  return <section className="panel block">
    <h2>Подписка Happ</h2>
    {error && <p role="alert" className="error">{error}</p>}
    {!status && !error && <p role="status">Проверяем состояние Happ…</p>}
    {status && <form onSubmit={switchSubscription}>
      <p role="status">{switching ? 'Переключаем подписку…' :
        `${happSubscriptions[status.active] || 'Подписка не определена'} · ${status.connected ? 'Прокси подключён' : 'Прокси отключён'}`}</p>
      <div className="actions">
        <label>Подписка <select value={selection} disabled={switching} onChange={event => setSelection(event.target.value)}>
          <option value="" disabled>Выберите подписку</option>
          {Object.entries(happSubscriptions).map(([id, name]) => <option value={id} key={id}>{name}</option>)}
        </select></label>
        <button type="submit" className="primary"
          disabled={switching || !selection || (selection === status.active && status.connected)}>Переключить</button>
      </div>
    </form>}
  </section>;
}

function newModel() {
  return {
    key: crypto.randomUUID(), id: '', modelID: '', name: '', context: 128000,
    input: '', output: 8192, tools: true, vision: false, advancedText: '',
  };
}

function newProvider() {
  return {
    key: crypto.randomUUID(), id: '', name: '', baseURL: '', apiKey: '',
    hasKey: false, protocol: 'chat', models: [newModel()],
  };
}

function editable(providers) {
  return providers.map(provider => ({
    ...provider,
    key: crypto.randomUUID(),
    apiKey: '',
    models: provider.models.map(model => ({
      ...model, key: crypto.randomUUID(), input: model.input || '',
      advancedText: model.advanced ? JSON.stringify(model.advanced, null, 2) : '',
    })),
  }));
}

function modelPayload(model) {
  const { key, advancedText, input, context, output, ...fields } = model;
  const advanced = advancedText.trim() ? JSON.parse(advancedText) : undefined;
  if (advanced !== undefined && (advanced === null || typeof advanced !== 'object' || Array.isArray(advanced))) {
    throw new Error('Дополнительные параметры модели должны быть объектом JSON.');
  }
  return {
    ...fields, context: Number(context), input: Number(input), output: Number(output), advanced,
  };
}

function ModelEditor({ model, change, remove, canRemove }) {
  return <section className="settings-model">
    <div className="settings-fields">
      <label>ID модели в OpenCode<input required pattern="[a-z0-9][a-z0-9_.\\-]{0,62}" value={model.id}
        onChange={event => change('id', event.target.value)} placeholder="coder" /></label>
      <label>ID модели в API<input required value={model.modelID}
        onChange={event => change('modelID', event.target.value)} placeholder="org/model" /></label>
      <label>Отображаемое имя<input value={model.name} onChange={event => change('name', event.target.value)} /></label>
      <label>Контекст, токенов<input type="number" min="1" step="1" required value={model.context}
        onChange={event => change('context', event.target.value)} /></label>
      <label>Вход, токенов<input type="number" min="1" step="1" value={model.input}
        onChange={event => change('input', event.target.value)} /></label>
      <label>Выход, токенов<input type="number" min="1" step="1" required value={model.output}
        onChange={event => change('output', event.target.value)} /></label>
    </div>
    <div className="settings-checks">
      <label><input type="checkbox" checked={model.tools} onChange={event => change('tools', event.target.checked)} /> Вызов инструментов</label>
      <label><input type="checkbox" checked={model.vision} onChange={event => change('vision', event.target.checked)} /> Изображения на входе</label>
    </div>
    <details className="advanced-settings">
      <summary>Дополнительные параметры OpenCode</summary>
      <label>JSON модели<textarea rows="4" value={model.advancedText} spellCheck="false"
        onChange={event => change('advancedText', event.target.value)}
        placeholder={'{ "settings": { "temperature": 0.3 } }'} /></label>
    </details>
    {canRemove && <button type="button" className="small" onClick={remove}>Убрать модель</button>}
  </section>;
}

function ProviderEditor({ provider, index, change, remove }) {
  function changeModel(key, field, value) {
    change('models', provider.models.map(model => model.key === key ? { ...model, [field]: value } : model));
  }
  return <section className="panel block">
    <div className="section-head settings-heading">
      <h2>{provider.name || 'Новый провайдер'}</h2>
      <button className="small" type="button" onClick={remove}>Убрать провайдера</button>
    </div>
    <div className="settings-fields">
      <label>Имя провайдера<input value={provider.name} required
        onChange={event => change('name', event.target.value)} placeholder="Мой API" /></label>
      <label>ID провайдера<input value={provider.id} required disabled={provider.hasKey}
        pattern="[a-z0-9][a-z0-9_\\-]{0,62}" onChange={event => change('id', event.target.value)} placeholder="my-api" /></label>
      <label>Базовый URL API<input type="url" required value={provider.baseURL} spellCheck="false"
        onChange={event => change('baseURL', event.target.value)} placeholder="https://api.example.com/v1" /></label>
      <label>API-ключ<input type="password" autoComplete="new-password" name={'provider-key-' + index}
        value={provider.apiKey} required={!provider.hasKey}
        placeholder={provider.hasKey ? 'Сохранён. Введите новый для замены' : ''}
        onChange={event => change('apiKey', event.target.value)} /></label>
      <label>Протокол<select value={provider.protocol} onChange={event => change('protocol', event.target.value)}>
        <option value="chat">Chat Completions</option>
        <option value="responses">Responses API</option>
      </select></label>
    </div>
    <div className="settings-models">
      {provider.models.map(model => <ModelEditor key={model.key} model={model}
        canRemove={provider.models.length > 1}
        change={(field, value) => changeModel(model.key, field, value)}
        remove={() => change('models', provider.models.filter(item => item.key !== model.key))} />)}
      <button type="button" className="small" onClick={() => change('models', [...provider.models, newModel()])}>Добавить модель</button>
    </div>
  </section>;
}

export default function Settings({ api }) {
  const [revision, setRevision] = useState(null);
  const [providers, setProviders] = useState([]);
  const [sync, setSync] = useState([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    let alive = true;
    let loaded = false;
    let timer;
    async function read() {
      try {
        const data = await api('/settings');
        if (!alive) return;
        setSync(data.sync || []);
        if (!loaded) {
          loaded = true;
          setRevision(data.revision);
          setProviders(editable(data.providers));
          setError('');
        }
      } catch (problem) {
        if (alive && !loaded) setError(problem.message);
      } finally {
        if (alive) timer = setTimeout(read, 3000);
      }
    }
    read();
    return () => { alive = false; clearTimeout(timer); };
  }, [api]);

  function changeProvider(key, field, value) {
    setSaved(false);
    setProviders(items => items.map(item => item.key === key ? { ...item, [field]: value } : item));
  }

  async function save(event) {
    event.preventDefault();
    setBusy(true);
    setError('');
    setSaved(false);
    try {
      const payload = providers.map(({ key, models, ...provider }) => ({ ...provider, models: models.map(modelPayload) }));
      const data = await api('/settings', 'PUT', { revision, providers: payload });
      setRevision(data.revision);
      setSync(data.sync || []);
      setProviders(editable(data.providers));
      setSaved(true);
    } catch (problem) {
      setError(problem.message);
    } finally {
      setBusy(false);
    }
  }

  return <main className="dashboard settings-page">
    <h1>Настройки пользователя</h1>
    <PasswordSettings api={api} />
    <AgentInstructions api={api} />
    <HappSettings api={api} />
    {error && <p role="alert" className="error">{error}</p>}
    {revision === null ? <p>Загружаем настройки…</p> : <form onSubmit={save} className="settings-form">
      <fieldset disabled={busy}>
        <div className="section-head settings-heading">
          <h2>Провайдеры OpenAI-совместимого API</h2>
          <button type="button" onClick={() => { setProviders(items => [...items, newProvider()]); setSaved(false); }}>
            Добавить провайдера
          </button>
        </div>
        {providers.map((provider, index) => <ProviderEditor key={provider.key} provider={provider} index={index}
          change={(field, value) => changeProvider(provider.key, field, value)}
          remove={() => {
            setProviders(items => items.filter(item => item.key !== provider.key));
            setSaved(false);
          }} />)}
        <section className="panel block settings-submit">
          <div className="actions">
            <button type="submit" className="primary">{busy ? 'Сохраняем…' : 'Сохранить настройки'}</button>
            {saved && <span role="status">Настройки сохранены</span>}
          </div>
          <div className="actions sync-status" aria-label="Синхронизация настроек">
            {Object.entries(labels).map(([id, name]) => {
              const worker = sync.find(item => item.id === id);
              return <span key={id}>{name} · {worker?.online
                ? worker.revision === revision ? 'Синхронизирован' : 'Ожидает применения'
                : 'Ожидает контейнер'}</span>;
            })}
          </div>
        </section>
      </fieldset>
    </form>}
  </main>;
}
