import { formatSavedTime, setFieldError } from './form-kit.js';

export function setupSocialEditor({ api, message, copySecret, onSave }) {
  const byId = id => document.getElementById(id);
  const form = byId('social-settings-form');
  const fields = form.querySelector('fieldset');
  const retry = byId('social-load-retry');
  const loadMessage = byId('social-load-message');
  const saveMessage = byId('social-save-message');
  const dirtyBadge = byId('social-dirty-badge');
  const discardBtn = byId('social-discard');
  const saveBtn = byId('social-save-btn');
  const previewGoogle = byId('social-preview-google');
  const previewGithub = byId('social-preview-github');
  const previewEmpty = byId('social-preview-empty');

  const providers = ['google', 'github'].map(name => ({
    name,
    status: byId(`social-${name}-status`),
    id: byId(`social-${name}-id`),
    secret: byId(`social-${name}-secret`),
    error: byId(`social-${name}-error`),
    reveal: form.querySelector(`[data-reveal-secret="${name}"]`),
    callback: byId(`social-${name}-callback`),
    clear: byId(`social-${name}-clear`),
    clearLabel: byId(`social-${name}-clear-label`),
    hasSecret: false,
    savedId: '',
    savedConfigured: false,
  }));

  let loaded = false;
  let loading = false;
  let session = 0;
  let savedView = null;

  function validateProvider(item) {
    if (item.clear.checked) {
      setFieldError(item.id, item.error, '');
      setFieldError(item.secret, item.error, '');
      return true;
    }
    const id = item.id.value.trim();
    const secret = item.secret.value.trim();
    if (!id && !secret) {
      setFieldError(item.id, item.error, '');
      setFieldError(item.secret, item.error, '');
      return true;
    }
    if (/[\x00-\x20\x7f]/.test(id) || /[\x00-\x20\x7f]/.test(secret)) {
      setFieldError(item.id, item.error, 'Client ID 与 Client Secret 不能包含空格或控制字符。');
      return false;
    }
    if (secret && !id) {
      setFieldError(item.id, item.error, '请填写 Client ID。');
      return false;
    }
    if (id && !secret && !item.hasSecret) {
      setFieldError(item.secret, item.error, '首次启用请同时填写 Client Secret。');
      return false;
    }
    setFieldError(item.id, item.error, '');
    setFieldError(item.secret, item.error, '');
    return true;
  }

  function syncPreviewAndDirty() {
    let dirty = false;
    const enabled = {};
    for (const item of providers) {
      const id = item.id.value.trim();
      const secret = item.secret.value.trim();
      const willEnable = !item.clear.checked && Boolean(id) && (Boolean(secret) || item.hasSecret);
      enabled[item.name] = willEnable;
      if (item.clear.checked) {
        item.status.textContent = '将清除';
        item.status.dataset.configured = 'false';
      } else if (willEnable) {
        item.status.textContent = '已配置';
        item.status.dataset.configured = 'true';
      } else if (id || secret) {
        item.status.textContent = '待完善';
        item.status.dataset.configured = 'false';
      } else {
        item.status.textContent = '未配置';
        item.status.dataset.configured = 'false';
      }
      if (savedView && (id !== item.savedId || secret !== '' || item.clear.checked)) {
        dirty = true;
      }
    }
    if (dirtyBadge) dirtyBadge.hidden = !dirty;
    if (discardBtn) discardBtn.hidden = !dirty;
    if (previewGoogle) previewGoogle.hidden = !enabled.google;
    if (previewGithub) previewGithub.hidden = !enabled.github;
    if (previewEmpty) previewEmpty.hidden = Boolean(enabled.google || enabled.github);
  }

  function setSecretVisible(item, visible) {
    item.secret.type = visible ? 'text' : 'password';
    if (item.reveal) item.reveal.textContent = visible ? '隐藏' : '显示';
  }

  function show(view) {
    savedView = view;
    const map = view?.providers ?? {};
    for (const item of providers) {
      const cfg = map[item.name] ?? {};
      item.hasSecret = Boolean(cfg.hasSecret);
      item.savedId = cfg.clientId ?? '';
      item.savedConfigured = Boolean(cfg.configured);
      item.id.value = item.savedId;
      item.secret.value = '';
      setSecretVisible(item, false);
      item.secret.placeholder = cfg.hasSecret ? '已设置（留空保持不变）' : '输入 Client Secret';
      item.callback.value = cfg.callbackUrl ?? `/auth/social/${item.name}/callback`;
      item.clear.checked = false;
      item.clearLabel.hidden = !cfg.configured;
      item.id.disabled = false;
      item.secret.disabled = false;
      setFieldError(item.id, item.error, '');
      setFieldError(item.secret, item.error, '');
    }
    syncPreviewAndDirty();
  }

  for (const item of providers) {
    item.clear.addEventListener('change', () => {
      const clearing = item.clear.checked;
      item.id.disabled = clearing;
      item.secret.disabled = clearing;
      validateProvider(item);
      message(saveMessage, '');
      syncPreviewAndDirty();
    });
    for (const input of [item.id, item.secret]) {
      input.addEventListener('input', () => {
        if (input.value.trim()) item.clear.checked = false;
        if (item.error.textContent) validateProvider(item);
        message(saveMessage, '');
        syncPreviewAndDirty();
      });
      input.addEventListener('blur', () => {
        validateProvider(item);
        syncPreviewAndDirty();
      });
    }
    item.reveal?.addEventListener('click', () => {
      setSecretVisible(item, item.secret.type === 'password');
    });
  }

  for (const button of form.querySelectorAll('[data-copy-callback]')) {
    button.addEventListener('click', event => {
      const field = byId(`social-${button.dataset.copyCallback}-callback`);
      if (field) copySecret(field, saveMessage, event.currentTarget);
    });
  }

  discardBtn?.addEventListener('click', () => {
    if (!savedView) return;
    show(savedView);
    message(saveMessage, '已还原上次保存的社交登录配置。');
  });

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
    for (const item of providers) {
      if (!validateProvider(item)) {
        (item.id.getAttribute('aria-invalid') ? item.id : item.secret).focus();
        message(saveMessage, '请先补全标红的 OAuth 凭据字段。', true);
        return;
      }
    }
    fields.disabled = true;
    saveBtn.textContent = '保存中…';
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
      message(saveMessage, `${formatSavedTime()} · 社交登录设置已生效。`);
      onSave?.(updated);
    } catch (error) {
      if (session === startedIn) message(saveMessage, error.message, true);
    } finally {
      if (session === startedIn) {
        fields.disabled = false;
        saveBtn.textContent = '保存社交登录设置';
      }
    }
  });

  function reset() {
    session += 1;
    loaded = false;
    loading = false;
    savedView = null;
    form.reset();
    fields.disabled = true;
    retry.hidden = true;
    if (dirtyBadge) dirtyBadge.hidden = true;
    if (discardBtn) discardBtn.hidden = true;
    for (const item of providers) {
      item.hasSecret = false;
      item.savedId = '';
      item.status.textContent = '未配置';
      delete item.status.dataset.configured;
      item.clearLabel.hidden = true;
      item.id.disabled = false;
      item.secret.disabled = false;
      setSecretVisible(item, false);
      setFieldError(item.id, item.error, '');
      setFieldError(item.secret, item.error, '');
      item.secret.placeholder = '输入 Client Secret';
    }
    if (previewGoogle) previewGoogle.hidden = true;
    if (previewGithub) previewGithub.hidden = true;
    if (previewEmpty) previewEmpty.hidden = false;
    for (const feedback of [loadMessage, saveMessage]) message(feedback, '');
  }

  return { load, reset };
}
