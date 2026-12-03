(function () {
  'use strict';
  const bridge = window.sub2apiPluginBridge;
  const el = name => document.getElementById('warmup-' + name);
  const options = el('options'), list = el('accounts'), model = el('model'), count = el('count');
  const start = el('start'), stop = el('stop'), refresh = el('refresh'), message = el('message');
  let available = false, running = false, stopped = false;
  refresh.disabled = true;

  function selected() { return Array.from(list.querySelectorAll('input:checked:not(:disabled)')); }
  function update() {
    const total = selected().length * count.valueAsNumber;
    const valid = Number.isInteger(count.valueAsNumber) && count.valueAsNumber >= 1 && count.valueAsNumber <= 100 && /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(model.value.trim());
    start.disabled = !available || running || !total || !valid;
    el('estimate').textContent = !running && valid && total ? `将发送 ${total} 次 low 档 hi 请求，消耗所选账号额度。` : '';
  }
  window.configureBPSWarmup = enabled => {
    available = enabled;
    refresh.disabled = !enabled;
    if (!enabled) message.textContent = '请更新 Sub2API 宿主以使用账号预热。';
    update();
  };
  options.addEventListener('input', update);
  refresh.addEventListener('click', async () => {
    refresh.disabled = true;
    start.disabled = true;
    options.hidden = true;
    const chosen = new Set(selected().map(input => input.value));
    list.replaceChildren();
    try {
      const { accounts } = await bridge.request('plugin.bps.warmup.accounts');
      for (const account of accounts) {
        const label = document.createElement('label'), input = document.createElement('input');
        input.type = 'checkbox'; input.value = String(account.id); input.disabled = !account.schedulable;
        input.checked = account.schedulable && chosen.has(input.value);
        input.dataset.label = `${account.name || '账号'} (#${account.id})`;
        label.className = 'checkbox'; label.append(input, input.dataset.label + (input.disabled ? ' · 暂不可用' : '')); list.append(label);
      }
      options.hidden = !accounts.length;
      message.textContent = accounts.length ? '' : '没有可选账号，请先在插件管理中绑定账号。';
    } catch (error) { message.textContent = error.message; }
    finally { refresh.disabled = !available; update(); }
  });
  function cancel() { stopped = true; stop.disabled = true; }
  stop.addEventListener('click', cancel);
  window.addEventListener('pagehide', cancel);
  start.addEventListener('click', async () => {
    if (start.disabled || running) return;
    const accounts = selected(), n = count.valueAsNumber, target = model.value.trim();
    running = true; stopped = false; options.disabled = true; refresh.disabled = true; stop.hidden = false; stop.disabled = false; update();
    message.textContent = '预热中。请保持配置页打开。';
    const progress = el('progress'); progress.replaceChildren();
    const rows = accounts.map(input => { const row = document.createElement('li'); row.textContent = `${input.dataset.label} · 等待中`; progress.append(row); return row; });
    let sent = false, completed = 0, failed = 0;
    try {
      for (const [index, input] of accounts.entries()) {
        let done = 0, failure = '';
        while (done < n && !stopped) {
          if (sent) await new Promise(resolve => setTimeout(resolve, 3000));
          if (stopped) break;
          rows[index].textContent = `${input.dataset.label} · ${done}/${n}，请求中`;
          sent = true;
          try {
            const { result } = await bridge.request('plugin.bps.warmup.run', { account_id: Number(input.value), model: target });
            if (!result || !result.completed) throw new Error('请求未完成');
            done++; completed++;
          } catch (error) {
            if (error.cancelled) cancel();
            else { failure = error.message; failed++; }
            break;
          }
          rows[index].textContent = `${input.dataset.label} · ${done}/${n}`;
        }
        rows[index].textContent = `${input.dataset.label} · ${done}/${n}` + (failure ? `，失败：${failure}` : done === n ? '，完成' : '，已停止');
      }
      message.textContent = `${stopped ? '已停止' : '预热结束'}。完成 ${completed}/${accounts.length * n} 次请求，失败 ${failed} 次。`;
    } finally { running = false; options.disabled = false; refresh.disabled = !available; stop.hidden = true; update(); }
  });
})();
