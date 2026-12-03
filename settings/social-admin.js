export function setupSocialEditor({ api, message, copySecret, onSave }) {
  const byId = id => document.getElementById(id);
  const form = byId('social-settings-form');
  const fields = form.querySelector('fieldset');
  const retry = byId('social-load-retry');
  const loadMessage = byId('social-load-message');
  const saveMessage = byId('social-save-message');
  const providers = ['google', 'github'].map(name => ({
    name,
    status: byId(`social-${name}-status`),
    id: byId(`social-${name}-id`),
    secret: byId(`social-${name}-secret`),
    callback: byId(`social-${name}-callback`),
    clear: byId(`social-${name}-clear`),
    clearLabel: byId(`social-${name}-clear-label`),
  }));

  let loaded = false;
  let loading = false;
  let session = 0;

  function show(view) {
    const map = view?.providers ?? {};
    for (const item of providers) {
      const cfg = map[item.name] ?? {};
      item.id.value = cfg.clientId ?? '';
      item.secret.value = '';
      item.secret.placeholder = cfg.hasSecret ? '已设置（留空保持不变）' : '输入 Client Secret';
      item.callback.value = cfg.callbackUrl ?? `/auth/social/${item.name}/callback`;
      item.clear.checked = false;
      item.clearLabel.hidden = !cfg.configured;
      item.status.textContent = cfg.configured ? '已配置' : '未配置';
      item.status.dataset.configured = cfg.configured ? 'true' : 'false';
      item.id.disabled = false;
      item.secret.disabled = false;
    }
  }

  for (const item of providers) {
    item.clear.addEventListener('change', () => {
      const clearing = item.clear.checked;
      item.id.disabled = clearing;
      item.secret.disabled = clearing;
      message(saveMessage, '');
    });
    for (const input of [item.id, item.secret]) {
      input.addEventListener('input', () => {
        if (input.value.trim()) item.clear.checked = false;
        message(saveMessage, '');
      });
    }
  }

  for (const button of form.querySelectorAll('[data-copy-callback]')) {
    button.addEventListener('click', event => {
      const field = byId(`social-${button.dataset.copyCallback}-callback`);
      if (field) copySecret(field, saveMessage, event.currentTarget);
    });
  }

  async function load() {
    if (loading || loaded) return;
    loading = true;
    const startedIn = session;
    retry.hidden = true;
    message(loadMessage, '正在读取社交登录设置…');
    try {
      const { payload } = await api('/api/v1/admin/social');
      if (session !== startedIn) return;
      show(payload);
      loaded = true;
      fields.disabled = false;
      message(loadMessage, '');
    } catch (error) {
      if (session !== startedIn) return;
      message(loadMessage, error.message, true);
      retry.hidden = false;
    } finally {
      if (session === startedIn) loading = false;
    }
  }

  retry.addEventListener('click', load);

  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (fields.disabled) return;
    fields.disabled = true;
    const startedIn = session;
    const payload = {};
    for (const item of providers) {
      payload[item.name] = item.clear.checked
        ? { clear: true }
        : { clientId: item.id.value.trim(), clientSecret: item.secret.value.trim() };
    }
    message(saveMessage, '正在保存社交登录设置…');
    try {
      const { payload: updated } = await api('/api/v1/admin/social', {
        method: 'PUT',
        data: { providers: payload },
      });
      if (session !== startedIn) return;
      show(updated);
      message(saveMessage, '已保存，社交登录设置已生效。');
      onSave?.(updated);
    } catch (error) {
      if (session === startedIn) message(saveMessage, error.message, true);
    } finally {
      if (session === startedIn) fields.disabled = false;
    }
  });

  function reset() {
    session += 1;
    loaded = false;
    loading = false;
    form.reset();
    fields.disabled = true;
    retry.hidden = true;
    for (const item of providers) {
      item.status.textContent = '未配置';
      delete item.status.dataset.configured;
      item.clearLabel.hidden = true;
      item.id.disabled = false;
      item.secret.disabled = false;
      item.secret.placeholder = '输入 Client Secret';
    }
    for (const feedback of [loadMessage, saveMessage]) message(feedback, '');
  }

  return { load, reset };
}
