import React, { useEffect, useState } from 'react';

const labels = { beta: 'OpenCode' };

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
  const [instructions, setInstructions] = useState({ personality: '', data: '' });
  const [contiGitHub, setContiGitHub] = useState('');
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
          setInstructions(data.instructions || { personality: '', data: data.agents || '' });
          setContiGitHub(data.contiGitHub || '');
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

  function changeInstructions(field, value) {
    setInstructions(current => ({ ...current, [field]: value }));
    setSaved(false);
  }

  async function save(event) {
    event.preventDefault();
    setBusy(true);
    setError('');
    setSaved(false);
    try {
      const payload = providers.map(({ key, models, ...provider }) => ({ ...provider, models: models.map(modelPayload) }));
      const data = await api('/settings', 'PUT', { revision, instructions, providers: payload });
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
    {error && <p role="alert" className="error">{error}</p>}
    {revision === null ? <p>Загружаем настройки…</p> : <form onSubmit={save} className="settings-form">
      <fieldset disabled={busy}>
        <section className="panel block settings-instructions">
          <h2>AGENTS.md</h2>
          <label htmlFor="agents-personality">personality</label>
          <textarea id="agents-personality" rows="5" value={instructions.personality} spellCheck="false"
            placeholder="Характер агента и стиль общения"
            onChange={event => changeInstructions('personality', event.target.value)} />
          <label htmlFor="agents-data">data</label>
          <textarea id="agents-data" rows="5" value={instructions.data} spellCheck="false"
            placeholder="Ссылки на задачи и другие рабочие данные"
            onChange={event => changeInstructions('data', event.target.value)} />
          <label htmlFor="agents-github">conti-github</label>
          <textarea id="agents-github" rows="5" value={contiGitHub} readOnly />
        </section>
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
