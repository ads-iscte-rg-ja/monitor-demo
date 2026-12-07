'use strict';
(() => {
  const form = document.getElementById('rates-form');
  const inputs = [...form.querySelectorAll('input[type=number]')];
  const ratesStatus = document.getElementById('rates-status');
  const records = document.getElementById('records');
  const offline = document.getElementById('app-offline');
  const labels = {
    stored: 'Stored by the remote', queued: 'Waiting in the app', dropped: 'Dropped',
    refused: 'Refused', failed: 'Failed', sending: 'Sending',
  };
  const text = (id, value) => { document.getElementById(id).textContent = value; };
  const time = (value) => (value ? new Date(value).toLocaleTimeString() : '—');
  // While the rates are being edited, a refresh must not overwrite them.
  let editing = false;
  form.addEventListener('input', () => { editing = true; });

  function cell(content, className) {
    const td = document.createElement('td');
    if (className) td.className = className;
    td.append(content);
    return td;
  }

  function row(record) {
    const tr = document.createElement('tr');
    tr.className = `row-${record.status}`;
    const level = document.createElement('span');
    level.className = `level level-${record.level}`;
    level.textContent = record.level;
    const acknowledged = record.status === 'stored' ? time(record.stored_at) : (record.detail || '—');
    tr.append(cell(String(record.id), 'muted'), cell(time(record.created_at)), cell(level),
      cell(record.message, 'break-words'), cell(labels[record.status] || record.status), cell(acknowledged, 'muted text-sm'));
    return tr;
  }

  function render(state) {
    offline.hidden = true;
    text('queued', `${state.queued} / ${form.dataset.queueLimit}`);
    text('dropped', String(state.dropped));
    const remote = document.getElementById('remote-status');
    if (state.queued > 0) {
      remote.textContent = 'Unreachable: records wait in the app';
      remote.className = 'text-2xl font-bold mt-2 remote-down';
    } else if (state.rows.some((record) => record.status === 'stored')) {
      remote.textContent = 'Acknowledging records';
      remote.className = 'text-2xl font-bold mt-2 remote-ok';
    } else {
      remote.textContent = 'Waiting for the first record';
      remote.className = 'text-2xl font-bold mt-2';
    }
    text('last-error', state.last_error ? `${time(state.last_error.at)} · ${state.last_error.message}` : 'None');
    if (!editing) {
      for (const input of inputs) {
        if (input.name in state.rates) input.value = String(state.rates[input.name]);
      }
    }
    if (state.rows.length) {
      records.replaceChildren(...state.rows.map(row));
    } else {
      const empty = document.createElement('tr');
      const td = cell('No records yet.', 'muted');
      td.colSpan = 6;
      empty.append(td);
      records.replaceChildren(empty);
    }
  }

  async function refresh() {
    try {
      const response = await fetch('/api/state', {cache: 'no-store'});
      if (!response.ok) throw new Error(`status ${response.status}`);
      render(await response.json());
    } catch {
      offline.hidden = false;
    }
  }

  async function applyRates() {
    const rates = Object.fromEntries(inputs.map((input) => [input.name, Number(input.value)]));
    ratesStatus.textContent = 'Applying…';
    try {
      const response = await fetch('/api/rates', {
        method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({rates}),
      });
      const result = await response.json();
      if (!response.ok) {
        ratesStatus.textContent = result.error || 'The rates were refused.';
        return;
      }
      editing = false;
      ratesStatus.textContent = 'Rates applied.';
      render(result);
    } catch {
      ratesStatus.textContent = 'The demo app is not responding.';
    }
  }

  form.addEventListener('submit', (event) => { event.preventDefault(); applyRates(); });
  document.getElementById('stop-all').addEventListener('click', () => {
    for (const input of inputs) input.value = '0';
    applyRates();
  });
  document.getElementById('crash').addEventListener('click', async () => {
    if (!window.confirm('Crash the app now? The process dies with an unrecovered panic.')) return;
    try {
      const response = await fetch('/api/crash', {method: 'POST'});
      text('crash-status', (await response.json()).message);
    } catch {
      text('crash-status', 'The app is already down.');
    }
  });

  refresh();
  window.setInterval(() => { if (!document.hidden) refresh(); }, 1000);
})();
