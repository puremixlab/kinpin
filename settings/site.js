import { bindCharCounter, bindTabGroup, formatSavedTime, graphemeCount, hasControlChars, setFieldError, validateSourceValue } from './form-kit.js';
import { formatBytes, formatExactBytes, isStorageErrorCode, storageErrorMessages, storageSummaryMetrics } from './quota-kit.js';

const states = {
  pending: '等待同步',
  syncing: '正在检查',
  ready: '已核验',
  degraded: '旧版可访问',
  error: '同步失败',
};
const dateFormat = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' });
const settingsErrors = {
  invalid_display_name: '显示名称最多 80 个字符，请去除换行和其他控制字符。',
  invalid_source: '请输入有效的 ENS 或 IPNS 发布来源。',
  gateway_in_use: '该 ENS 名称已在另一个站点启用公共网关。',
  gateway_unavailable: '公共网关仅支持可用的单级 ENS 名称。',
};
const siteTokenErrors = {
  site_token_not_configured: '该站点尚未配置令牌。',
  site_token_not_saved: '旧令牌尚未保存。用当前令牌在 Kinpage 查询一次站点状态，再回来查看。',
  site_token_unavailable: '暂时无法读取站点令牌，请稍后再试。',
};

export function showStatus(element, status) {
  element.dataset.state = status;
  element.textContent = states[status] ?? '状态未知';
}

export function showTime(element, value) {
  element.dateTime = value;
  element.textContent = dateFormat.format(new Date(value));
}

function showLink(link, url, label = url.replace(/^https?:\/\//, '').replace(/\/$/, '')) {
  link.href = url;
  link.textContent = label;
}

export function showSiteLink(link, site) {
  showLink(link, site.gateway?.url ?? site.url, site.gateway ? site.source : undefined);
  link.title = link.href;
}

export function siteDisplayName(site) {
  return site.displayName || site.slug;
}

function readiness(site) {
  if (isStorageErrorCode(site.lastErrorCode)) {
    const reason = storageErrorMessages[site.lastErrorCode];
    return site.current
      ? ['同步受限 · 上一可用版本可访问', `${reason}，已保留上一可用版本的访问入口。`]
      : ['同步受限', `${reason}，请处理容量限制或联系管理员后重试。`];
  }
  if (site.status === 'degraded') {
    return ['旧版快照可访问', '最近一次检查未通过，可查看详情并重试。'];
  }
  if (site.status === 'syncing') {
    return ['正在检查发布来源', site.current ? '检查期间继续提供当前版本。' : '首次核验完成前请保持源节点在线。'];
  }
  if (site.current) {
    return ['已核验并可访问', '下方版本核对无误后，发布节点可离线。'];
  }
  if (site.status === 'error') {
    return ['首次固定未完成', '请查看同步详情并保持源节点在线后重试。'];
  }
  return ['等待首次核验', '正在解析发布来源并核验整站内容。'];
}

function setupSiteToken(panel, endpoint, { api, message, copySecret }, initialToken = '') {
  const toggle = panel.querySelector('[data-site-token-toggle]');
  const row = panel.querySelector('[data-site-token-row]');
  const field = panel.querySelector('[data-site-token-value]');
  const copy = panel.querySelector('[data-site-token-copy]');
  const feedback = panel.querySelector('[data-site-token-feedback]');

  function show(value) {
    field.value = value;
    row.hidden = !value;
    toggle.textContent = value ? '隐藏令牌' : '查看令牌';
    toggle.setAttribute('aria-expanded', String(Boolean(value)));
    message(feedback, '');
  }

  toggle.addEventListener('click', async () => {
    if (field.value) {
      show('');
      return;
    }
    toggle.disabled = true;
    message(feedback, '正在读取令牌…');
    try {
      const { payload } = await api(endpoint + '/access');
      if (panel.isConnected) show(payload.token);
    } catch (error) {
      if (panel.isConnected) message(feedback, siteTokenErrors[error.code] ?? error.message, true);
    } finally {
      toggle.disabled = false;
    }
  });
  copy.addEventListener('click', () => copySecret(field, feedback, copy));
  show(initialToken);
  panel.hidden = false;
}

function setupSiteTabs(card, site) {
  const { activate } = bindTabGroup({
    container: card,
    tabAttr: 'data-site-tab',
    panelAttr: 'data-site-panel',
    defaultTab: 'snapshots',
    onSelect(next, options) {
      if (options.user && location.pathname === '/console/sites') {
        const params = new URLSearchParams(location.search);
        if (params.get('site') === site.slug) {
          if (next === 'snapshots') params.delete('tab');
          else params.set('tab', next);
          const query = params.toString();
          history.replaceState(history.state, '', location.pathname + (query ? '?' + query : ''));
        }
      }
      card.dispatchEvent(new CustomEvent('site:tab', { detail: { tab: next } }));
    },
  });

  const initial = new URLSearchParams(location.search).get('tab');
  activate(initial, { user: false });
}

export function renderSite(site, {
  api, message, copySecret, onUpdate, onDelete, canViewToken, initialToken, isAdmin = false,
}) {
  const card = document.getElementById('site-template').content.firstElementChild.cloneNode(true);
  const snapshotTemplate = document.getElementById('snapshot-template');
  const part = name => card.querySelector(`[data-${name}]`);
  const endpoint = '/api/v1/sites/' + encodeURIComponent(site.slug);
  setupSiteTabs(card, site);
  if (canViewToken) setupSiteToken(part('site-token-panel'), endpoint, { api, message, copySecret }, initialToken);
  const sync = part('sync');
  const syncFeedback = part('sync-feedback');
  const form = part('settings');
  const checkbox = part('enabled');
  const gatewayState = part('gateway-state');
  const save = form.querySelector('button');
  const feedback = part('message');
  const infoForm = part('site-info');
  const nameInput = part('display-name');
  const nameCounter = part('name-counter');
  const nameError = part('name-error');
  const sourceInput = part('edit-source');
  const sourceError = part('source-error');
  const sourceWarning = part('source-warning');
  const infoDirty = part('info-dirty');
  const infoReset = part('info-reset');
  const infoSave = part('info-save');
  const infoFeedback = part('info-message');
  const deleteButton = part('delete-site');
  const deleteFeedback = part('delete-message');
  let current = site;
  let renderedVersions;
  let infoRevision = 0;
  let siteStorage = null;
  let accountData = null;
  let storageSequence = 0;

  const updateNameCounter = bindCharCounter(nameInput, nameCounter, 80);

  function validateName() {
    const value = nameInput.value.trim();
    const err = (graphemeCount(value) > 80 || hasControlChars(value))
      ? '显示名称最多 80 个字符，请去除控制字符。'
      : '';
    return setFieldError(nameInput, nameError, err);
  }

  function validateSource() {
    return setFieldError(sourceInput, sourceError, validateSourceValue(sourceInput.value));
  }

  function syncInfoState() {
    const nameChanged = nameInput.value.trim() !== (current.displayName ?? '');
    const sourceChanged = sourceInput.value.trim() !== current.source;
    const dirty = nameChanged || sourceChanged;
    if (infoDirty) infoDirty.hidden = !dirty;
    if (infoReset) infoReset.hidden = !dirty;
    if (sourceWarning) sourceWarning.hidden = !sourceChanged || Boolean(sourceError.textContent);
  }

  part('identifier').textContent = site.slug;
  nameInput.value = site.displayName ?? '';
  nameInput.placeholder = site.slug;
  sourceInput.value = site.source;
  checkbox.checked = Boolean(site.gateway?.enabled);
  updateNameCounter();
  syncInfoState();

  function renderStoragePanel() {
    const panel = part('site-storage-panel');
    if (!panel) return;
    const accountId = accountData?.accountId || current.quotaAccountId || '';
    if (!accountId && !siteStorage) {
      panel.hidden = true;
      return;
    }
    panel.hidden = false;
    part('site-account-id').textContent = accountId || '未归属账号';
    const acctStorage = accountData?.activation?.storage;
    const metrics = acctStorage ? storageSummaryMetrics(acctStorage) : null;
    const usedEl = part('account-used');
    const reservedEl = part('account-reserved');
    const remainingEl = part('account-remaining');
    const siteUsedEl = part('site-used');
    const accountingBadge = part('site-accounting-badge');

    if (metrics) {
      usedEl.textContent = metrics.usedText;
      usedEl.title = formatExactBytes(metrics.used);
      reservedEl.textContent = metrics.reservedText;
      reservedEl.title = formatExactBytes(metrics.reserved);
      remainingEl.textContent = metrics.remainingText;
      remainingEl.title = metrics.remaining !== null ? formatExactBytes(metrics.remaining) : '';
    } else {
      usedEl.textContent = '—';
      reservedEl.textContent = '—';
      remainingEl.textContent = '—';
    }
    if (siteStorage) {
      siteUsedEl.textContent = formatBytes(siteStorage.usedBytes);
      siteUsedEl.title = formatExactBytes(siteStorage.usedBytes);
    } else {
      siteUsedEl.textContent = '—';
    }
    const pending = Boolean(siteStorage?.accountingPending) || Boolean(metrics?.pending);
    accountingBadge.hidden = !pending;
  }

  async function loadStorageDetails() {
    const seq = ++storageSequence;
    try {
      const [storageRes, accountRes] = await Promise.all([
        api(endpoint + '/storage').catch(() => null),
        !isAdmin ? api('/api/v1/account').catch(() => null) : Promise.resolve(null),
      ]);
      if (seq !== storageSequence || !card.isConnected) return;
      if (storageRes?.payload) siteStorage = storageRes.payload;
      if (accountRes?.payload) accountData = accountRes.payload;
      renderStoragePanel();
      renderedVersions = undefined;
      renderSnapshots(current);
    } catch {}
  }

  function renderSnapshots(entry) {
    const versions = entry.snapshots;
    const storageKey = siteStorage?.snapshots?.map(s => `${s.id}:${s.bytes ?? 'p'}`).join(',') ?? '';
    const key = [entry.current?.id, ...versions.map(version => version.id), storageKey].join('/');
    if (key === renderedVersions) return;
    renderedVersions = key;
    part('snapshot-count').textContent = versions.length ? `${versions.length} 个版本` : '';
    part('no-snapshots').hidden = versions.length > 0;
    const sizeMap = new Map((siteStorage?.snapshots ?? []).map(item => [item.id, item.bytes]));
    part('snapshots').replaceChildren(...versions.slice().reverse().map(version => {
      const row = snapshotTemplate.content.firstElementChild.cloneNode(true);
      const code = row.querySelector('[data-version]');
      code.textContent = version.cid;
      code.title = version.path;
      row.querySelector('[data-active]').hidden = version.id !== entry.current?.id;
      const bytesEl = row.querySelector('[data-snapshot-bytes]');
      if (bytesEl) {
        if (sizeMap.has(version.id)) {
          const bytes = sizeMap.get(version.id);
          bytesEl.hidden = false;
          if (bytes === null || bytes === undefined) {
            bytesEl.textContent = '用量核算中';
            bytesEl.dataset.pending = 'true';
            bytesEl.title = '';
          } else {
            bytesEl.textContent = formatBytes(bytes);
            bytesEl.title = formatExactBytes(bytes);
            delete bytesEl.dataset.pending;
          }
        } else {
          bytesEl.hidden = true;
        }
      }
      showTime(row.querySelector('time'), version.verifiedAt);
      row.querySelector('[data-version-link]').href = version.url;
      return row;
    }));
  }

  function show(entry) {
    if (nameInput.value === (current.displayName ?? '')) nameInput.value = entry.displayName ?? '';
    if (sourceInput.value === current.source) sourceInput.value = entry.source;
    if (entry.gateway?.url !== current.gateway?.url || entry.gateway?.enabled !== current.gateway?.enabled) {
      checkbox.checked = Boolean(entry.gateway?.enabled);
    }
    current = entry;
    part('name').textContent = siteDisplayName(entry);
    part('source').textContent = entry.source;
    part('source-type').textContent = entry.source.endsWith('.eth') ? 'ENS 发布来源' : 'IPNS 发布来源';
    form.hidden = !entry.gateway;
    part('gateway-unavailable').hidden = Boolean(entry.gateway);
    if (entry.gateway) {
      showLink(part('gateway'), entry.gateway.url);
      if (gatewayState) {
        gatewayState.textContent = entry.gateway.enabled ? '已开启' : '未开启';
        gatewayState.dataset.state = entry.gateway.enabled ? 'ready' : '';
      }
    }
    updateNameCounter();
    syncInfoState();
    showStatus(part('status'), entry.status);
    const [title, description] = readiness(entry);
    part('readiness-title').textContent = title;
    part('readiness-text').textContent = description;
    const storageAlert = part('storage-alert');
    if (storageAlert) {
      const showStorageAlert = isStorageErrorCode(entry.lastErrorCode);
      storageAlert.hidden = !showStorageAlert;
      if (showStorageAlert) {
        part('storage-alert-title').textContent = storageErrorMessages[entry.lastErrorCode];
        part('storage-alert-desc').textContent = entry.current
          ? '新版本暂未生效，当前仍可访问上一可用版本。'
          : '首次核验因容量或传输限制未完成，请处理后重试同步。';
        const fallbackLink = part('storage-fallback-link');
        fallbackLink.hidden = !entry.current;
        if (entry.current) fallbackLink.href = entry.gateway?.url ?? entry.url;
      }
    }
    part('sync-error').hidden = !entry.lastError;
    part('last-error').textContent = entry.lastError ?? '';
    const open = part('open');
    const hosted = part('hosted');
    open.hidden = hosted.hidden = part('copy-link').hidden = !entry.current;
    showSiteLink(hosted, entry);
    open.href = hosted.href;
    part('hosted-pending').textContent = entry.current ? '' : '等待首次核验';
    const kinpinHostedRow = part('kinpin-hosted-row');
    kinpinHostedRow.hidden = !entry.current || !entry.gateway;
    if (!kinpinHostedRow.hidden) showLink(part('kinpin-hosted'), entry.url);
    part('last-checked').hidden = !entry.lastChecked;
    part('check-pending').textContent = entry.lastChecked ? '' : '尚未检查';
    if (entry.lastChecked) showTime(part('last-checked'), entry.lastChecked);
    part('current-path').textContent = entry.current?.path ?? '暂无';
    part('observed-row').hidden = !entry.observed || entry.observed === entry.current?.path;
    part('observed').textContent = entry.observed ?? '';
    part('tab-snapshots-count').textContent = String(entry.snapshots.length);
    const pendingComments = entry.commentCounts?.pending ?? 0;
    const commentBadge = part('tab-comments-count');
    commentBadge.textContent = String(pendingComments);
    commentBadge.hidden = pendingComments <= 0;
    renderStoragePanel();
    renderSnapshots(entry);
  }

  function update(entry) {
    if (!card.isConnected) return;
    show(entry);
    loadStorageDetails();
    onUpdate(entry);
  }

  async function check(shouldQueue) {
    if (sync.disabled || !card.isConnected) return;
    sync.disabled = true;
    const checkedAt = current.lastChecked;
    message(syncFeedback, shouldQueue ? '正在请求检查…' : '正在等待核验结果…');
    try {
      if (shouldQueue && current.status !== 'syncing') {
        const requestRevision = infoRevision;
        const { payload } = await api(endpoint + '/sync', { method: 'POST' });
        if (requestRevision === infoRevision) update(payload);
      }
      for (let attempt = 0; attempt < 12 && card.isConnected; attempt++) {
        await new Promise(resolve => setTimeout(resolve, 1800));
        if (!card.isConnected) return;
        const requestRevision = infoRevision;
        const { payload } = await api(endpoint);
        if (requestRevision !== infoRevision) continue;
        update(payload);
        if (payload.lastChecked !== checkedAt && payload.status !== 'syncing') {
          message(syncFeedback, '已取得本次检查结果。');
          return;
        }
      }
      message(syncFeedback, '后台仍在处理，可稍后刷新。');
    } catch (error) {
      message(syncFeedback, error.message, true);
    } finally {
      sync.disabled = false;
    }
  }

  sync.addEventListener('click', () => check(true));
  nameInput.addEventListener('input', () => {
    if (nameError.textContent) validateName();
    message(infoFeedback, '');
    syncInfoState();
  });
  nameInput.addEventListener('blur', validateName);
  sourceInput.addEventListener('input', () => {
    if (sourceError.textContent) validateSource();
    message(infoFeedback, '');
    syncInfoState();
  });
  sourceInput.addEventListener('blur', () => {
    validateSource();
    syncInfoState();
  });
  infoReset?.addEventListener('click', () => {
    nameInput.value = current.displayName ?? '';
    sourceInput.value = current.source;
    setFieldError(nameInput, nameError, '');
    setFieldError(sourceInput, sourceError, '');
    updateNameCounter();
    syncInfoState();
    message(infoFeedback, '已恢复当前保存的站点信息。');
  });
  infoForm.addEventListener('submit', async event => {
    event.preventDefault();
    const nameOk = validateName();
    const sourceOk = validateSource();
    if (!nameOk || !sourceOk) {
      (!nameOk ? nameInput : sourceInput).focus();
      message(infoFeedback, '请先修正标红字段。', true);
      return;
    }
    const name = nameInput.value.trim();
    const source = sourceInput.value.trim();
    const changes = {};
    if (name !== (current.displayName ?? '')) changes.displayName = name;
    if (source !== current.source) changes.source = source;
    if (!Object.keys(changes).length) {
      message(infoFeedback, '站点信息已是最新。');
      return;
    }
    const previousSource = current.source;
    const controls = [...infoForm.elements];
    for (const control of controls) control.disabled = true;
    infoSave.textContent = '保存中…';
    message(infoFeedback, '正在保存…');
    try {
      const { payload } = await api(endpoint + '/settings', { method: 'PUT', data: changes });
      if (!card.isConnected) return;
      infoRevision++;
      nameInput.value = payload.displayName ?? '';
      sourceInput.value = payload.source;
      update(payload);
      if (payload.source !== previousSource) {
        message(infoFeedback, payload.commentsEnabled
          ? `${formatSavedTime()} · 正在核验新来源，请同步更新评论嵌入代码。`
          : `${formatSavedTime()} · 已保存，正在核验新来源。`);
        check(false);
      } else {
        message(infoFeedback, `${formatSavedTime()} · 站点信息已更新。`);
      }
    } catch (error) {
      message(infoFeedback, settingsErrors[error.code] ?? error.message, true);
    } finally {
      for (const control of controls) control.disabled = false;
      infoSave.textContent = '保存站点信息';
    }
  });
  deleteButton.addEventListener('click', async () => {
    if (!window.confirm(`删除站点「${site.slug}」？站点登记、历史快照记录、评论和绑定会一并移除。Kubo 已固定的内容会保留。`)) return;
    deleteButton.disabled = true;
    message(deleteFeedback, '正在删除…');
    try {
      const query = new URLSearchParams({ revision: current.revision ?? '' });
      await api(endpoint + '?' + query, { method: 'DELETE' });
      if (card.isConnected) onDelete(site.slug);
    } catch (error) {
      message(deleteFeedback, error.message, true);
    } finally {
      deleteButton.disabled = false;
    }
  });
  card.addEventListener('click', async event => {
    const button = event.target.closest('[data-copy-link]');
    if (!button) return;
    const link = button.previousElementSibling;
    const feedback = link === part('hosted') ? syncFeedback : part('copy-feedback');
    try {
      await navigator.clipboard.writeText(link.href);
      const original = button.dataset.copyLabel ?? button.textContent;
      button.dataset.copyLabel = original;
      button.textContent = '已复制';
      button.dataset.copied = 'true';
      clearTimeout(Number(button.dataset.copyTimer));
      button.dataset.copyTimer = String(setTimeout(() => {
        button.textContent = original;
        delete button.dataset.copied;
      }, 1800));
      message(feedback, '网址已复制。');
    } catch {
      link.focus();
      message(feedback, '无法访问剪贴板，请用浏览器的复制链接功能。', true);
    }
  });
  checkbox.addEventListener('change', () => message(feedback, ''));
  form.addEventListener('submit', async event => {
    event.preventDefault();
    save.disabled = checkbox.disabled = true;
    message(feedback, '正在保存…');
    try {
      const { payload } = await api(endpoint + '/settings', {
        method: 'PUT', data: { gatewayEnabled: checkbox.checked },
      });
      update(payload);
      checkbox.checked = Boolean(payload.gateway?.enabled);
      message(feedback, checkbox.checked ? '已开启网关快照托管。' : '已关闭网关快照托管。');
    } catch (error) {
      message(feedback, settingsErrors[error.code] ?? error.message, true);
    } finally {
      save.disabled = checkbox.disabled = false;
    }
  });

  show(site);
  loadStorageDetails();
  if (site.status === 'pending' || site.status === 'syncing') queueMicrotask(() => check(false));
  return card;
}
