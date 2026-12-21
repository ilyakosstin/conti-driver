import React, { useEffect, useRef, useState } from 'react';

const actions = {
  restart: 'Перезапустить',
  rebuild: 'Пересобрать',
};
const progress = {
  building: 'Собирается новый образ…',
  restarting: 'Контейнер перезапускается…',
  recreating: 'Контейнер пересоздаётся. Проверяем готовность…',
  checking: 'Проверяем готовность контейнера…',
  applying: 'Применяем лимиты и ждём запуска контейнера…',
  rolling_back: 'Восстанавливаем сохранённые лимиты…',
};
const success = {
  restart: 'Контейнер перезапущен и готов.',
  rebuild: 'Контейнер пересобран и готов.',
  limits: 'Лимиты сохранены. Контейнер пересоздан и готов.',
};
const failures = {
  building: 'Сборка образа завершилась ошибкой. Текущий контейнер продолжает работать.',
  restarting: 'Не удалось перезапустить контейнер.',
  recreating: 'Не удалось пересоздать контейнер или дождаться его готовности.',
  checking: 'Контейнер не прошёл проверку готовности после перезапуска.',
  interrupted: 'Контроллер остановился во время операции Docker.',
  limits_validation: 'Compose не принял новые лимиты. Проверьте конфигурацию.',
  limits_rolled_back: 'Не удалось применить новые лимиты. Контейнер запущен с сохранёнными лимитами.',
  limits_rollback_failed: 'Не удалось запустить контейнер с сохранёнными лимитами.',
};
const format = new Intl.NumberFormat('ru', { maximumFractionDigits: 2 });
const historyMs = 5 * 60 * 1000;
const mib = 1024 * 1024;

function Chart({ name, unit, field, samples, limit, color }) {
  const canvas = useRef(null);
  const latest = samples.at(-1)?.[field];
  useEffect(() => {
    const element = canvas.current;
    function draw() {
      const width = element.clientWidth;
      const height = element.clientHeight;
      if (!width || !height) return;
      const ratio = window.devicePixelRatio || 1;
      element.width = Math.round(width * ratio);
      element.height = Math.round(height * ratio);
      const ctx = element.getContext('2d');
      ctx.scale(ratio, ratio);
      const end = Math.max(Date.now(), samples.at(-1)?.time || 0);
      const scale = Math.max(limit, 1, ...samples.map(sample => sample[field]));
      const padding = 3;
      ctx.strokeStyle = '#333748';
      ctx.beginPath();
      for (const y of [padding, height / 2, height - padding]) {
        ctx.moveTo(0, y);
        ctx.lineTo(width, y);
      }
      ctx.stroke();
      ctx.strokeStyle = color;
      ctx.lineWidth = 2;
      ctx.lineJoin = 'round';
      ctx.lineCap = 'round';
      ctx.beginPath();
      let previous;
      for (const sample of samples) {
        const x = width * (1 - (end - sample.time) / historyMs);
        const y = height - padding - sample[field] / scale * (height - 2 * padding);
        if (!previous || sample.time - previous.time > 9000) {
          ctx.moveTo(x, y);
          ctx.lineTo(x + 0.1, y);
        } else {
          ctx.lineTo(x, y);
        }
        previous = sample;
      }
      ctx.stroke();
    }
    draw();
    const observer = new ResizeObserver(draw);
    observer.observe(element);
    return () => observer.disconnect();
  }, [samples, field, limit, color]);

  return <div className="docker-metric">
    <span className="muted">{name}</span>
    <strong>{latest === undefined ? '—' : format.format(latest)} {unit}</strong>
    <canvas ref={canvas} aria-hidden="true" />
  </div>;
}

function LimitsForm({ limits, disabled, save }) {
  const initial = {
    cpu: String(limits.cpuMillis / 1000),
    memory: String(limits.memoryMiB),
    swap: String(limits.swapMiB),
    pids: String(limits.pids),
  };
  const [values, setValues] = useState(initial);
  const changed = Object.keys(initial).some(key => values[key] === '' || Number(values[key]) !== Number(initial[key]));

  function submit(event) {
    event.preventDefault();
    save({
      cpuMillis: Math.round(Number(values.cpu) * 1000),
      memoryMiB: Number(values.memory),
      swapMiB: Number(values.swap),
      pids: Number(values.pids),
    });
  }

  return <form className="form docker-limits" onSubmit={submit}>
    <h3>Лимиты</h3>
    <fieldset disabled={disabled}>
      {[
        ['cpu', 'CPU, ядер', 0, '0.001'],
        ['memory', 'RAM, МиБ', 0, '1'],
        ['swap', 'RAM + swap, МиБ', -1, '1'],
        ['pids', 'Процессы', -1, '1'],
      ].map(([key, label, min, step]) => <label key={key}>{label}
        <input type="number" value={values[key]} min={min} step={step} required aria-describedby="docker-limit-help"
          onChange={event => setValues(previous => ({ ...previous, [key]: event.target.value }))} />
      </label>)}
    </fieldset>
    <p id="docker-limit-help" className="muted">Для CPU и RAM 0 снимает лимит. Для RAM + swap значение 0 использует настройку Docker, а −1 снимает лимит. Для процессов −1 снимает лимит.</p>
    <button className="primary small" disabled={disabled || !changed}>Применить и пересоздать</button>
  </form>;
}

function useDockerResources(api, enabled = true) {
  const [resources, setResources] = useState(null);
  const [resourcesError, setResourcesError] = useState('');
  useEffect(() => {
    if (!enabled) return;
    let alive = true;
    let timer;
    async function read() {
      try {
        const snapshot = await api('/docker/resources');
        if (alive) {
          setResources(snapshot);
          setResourcesError('');
        }
      } catch (problem) {
        if (alive) setResourcesError(problem.message);
      }
      if (alive) timer = setTimeout(read, 5000);
    }
    read();
    return () => { alive = false; clearTimeout(timer); };
  }, [api, enabled]);
  return { resources, resourcesError };
}

export function DockerStatistics({ api }) {
  const { resources, resourcesError } = useDockerResources(api);
  const limits = resources?.limits;
  const samples = (resources?.samples || []).map(sample => ({ ...sample, memoryMiB: sample.memoryBytes / mib }));

  return <main className="dashboard">
    <h1>Статистика</h1>
    <section className="panel block docker-panel docker-statistics">
      <h2>Docker-контейнер</h2>
      <div className="docker-metrics">
        <Chart name="CPU" unit="%" field="cpuPercent" color="#aebeff" samples={samples} limit={(limits?.cpuMillis || 0) / 10} />
        <Chart name="Память" unit="МиБ" field="memoryMiB" color="#94dfb2" samples={samples} limit={limits?.memoryMiB || 0} />
        <Chart name="Процессы" field="pids" color="#f1ce95" samples={samples} limit={limits?.pids || 0} />
      </div>
      <p className="muted docker-caption" role="status">
        {resourcesError || (resources?.available === false ? 'Нет свежих данных о ресурсах.' :
          resources ? 'Последние 5 минут · 100% CPU = 1 ядро' : 'Получаем данные о ресурсах…')}
      </p>
    </section>
  </main>;
}

export default function DockerControls({ api }) {
  const [status, setStatus] = useState(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const controllerDisabled = status?.state === 'disabled';
  const { resources, resourcesError } = useDockerResources(api, !!status && !controllerDisabled);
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
        if (alive) setStatus(previous => progress[previous?.state] ? previous : null);
      }
      if (alive) timer = setTimeout(read, 2000);
    }
    read();
    return () => { alive = false; clearTimeout(timer); };
  }, [api, busy]);

  async function perform(action, limits) {
    if ((action === 'limits' || action === 'rebuild') && !window.confirm(
      'Контейнер будет пересоздан. Текущие задачи прервутся, установленные вручную системные пакеты могут исчезнуть. После запуска потребуется снова войти в панель. Продолжить?'
    )) return;
    setBusy(true);
    setError('');
    try {
      setStatus(await api('/docker/' + action, limits ? 'PUT' : 'POST', limits));
    } catch (problem) {
      setError(problem.message);
    } finally {
      setBusy(false);
    }
  }

  const operation = progress[status?.state];
  const locked = busy || !status || controllerDisabled || !!operation;
  const result = status?.state === 'succeeded' ? success[status.action] :
    status?.state === 'failed' ? failures[status.failure] || 'Операция Docker завершилась ошибкой.' : '';
  const limits = resources?.limits;

  return <section className="panel block docker-panel">
    <h2>Docker-контейнер</h2>
    {!controllerDisabled && limits && <LimitsForm key={JSON.stringify(limits)} limits={limits}
      disabled={locked || !!resourcesError || !resources.available} save={values => perform('limits', values)} />}
    {!controllerDisabled && resourcesError && <p role="status">{resourcesError}</p>}
    <div className="actions">
      {Object.entries(actions).map(([action, label]) => <button key={action} type="button" className="small"
        disabled={locked} onClick={() => perform(action)}>{label}</button>)}
    </div>
    <p role="status">{operation || result || (controllerDisabled ? 'Управление Docker не настроено.' :
      !status ? 'Проверяем доступность контроллера Docker…' : '')}</p>
    {error && <p role="alert" className="error">{error}</p>}
  </section>;
}
