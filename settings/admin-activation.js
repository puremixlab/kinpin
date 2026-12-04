import { formatBytes, formatExactBytes, storageSummaryMetrics } from './quota-kit.js';

function parseNullableInt(raw, { max = Number.MAX_SAFE_INTEGER, label = '数值' } = {}) {
  const trimmed = String(raw ?? '').trim();
  if (!trimmed || trimmed.toLowerCase() === 'null') return { ok: true, value: null };
  if (!/^\d+$/.test(trimmed)) return { ok: false, error: `${label}必须为非负整数，或留空 / 填 null。` };
  const parsed = Number(trimmed);
  if (!Number.isSafeInteger(parsed) || parsed < 0 || parsed > max) {
    return { ok: false, error: `${label}超出有效范围（0–${max}）。` };
  }
  return { ok: true, value: parsed };
}

function updateBytePreview(input, previewEl, emptyText) {
  if (!input || !previewEl) return;
  const parsed = parseNullableInt(input.value);
  if (!parsed.ok) {
    previewEl.textContent = '格式无效';
    return;
  }
  if (parsed.value === null) {
    previewEl.textContent = emptyText;
    return;
  }
  previewEl.textContent = `≈ ${formatBytes(parsed.value)}`;
}

export function setupAdminActivation({ api, message, onPolicyChange }) {
  const enforcementBadge = document.getElementById('admin-storage-enforcement-badge');
  const enforcementHint = document.getElementById('admin-storage-enforcement-hint');
  const policyForm = document.getElementById('admin-activation-policy-form');
  const selfServiceInput = document.getElementById('policy-self-service');
  const legacyIssuanceInput = document.getElementById('policy-legacy-issuance');
  const defaultSitesInput = document.getElementById('policy-default-sites');
  const defaultStorageInput = document.getElementById('policy-default-storage');
  const defaultStoragePreview = document.getElementById('policy-default-storage-preview');
  const policySaveBtn = document.getElementById('policy-save-btn');
  const policyMessage = document.getElementById('admin-policy-message');

  const lookupForm = document.getElementById('admin-account-lookup-form');
  const lookupInput = document.getElementById('admin-lookup-account-id');
  const lookupBtn = document.getElementById('admin-lookup-btn');
  const lookupMessage = document.getElementById('admin-account-lookup-message');

  const accountEditor = document.getElementById('admin-account-editor');
  const sitesUsageEl = document.getElementById('admin-account-sites-usage');
  const storageUsedEl = document.getElementById('admin-account-storage-used');
  const storageReservedEl = document.getElementById('admin-account-storage-reserved');
  const storageRemainingEl = document.getElementById('admin-account-storage-remaining');
  const accountingBadge = document.getElementById('admin-account-accounting-badge');

  const overrideForm = document.getElementById('admin-account-override-form');
  const eligibleInput = document.getElementById('override-eligible');
  const siteLimitInput = document.getElementById('override-site-limit');
  const storageLimitInput = document.getElementById('override-storage-limit');
  const storageLimitPreview = document.getElementById('override-storage-preview');
  const overrideSaveBtn = document.getElementById('override-save-btn');
  const saveMessage = document.getElementById('admin-account-save-message');

  let loaded = false;
  let currentAccountId = '';

  function renderPolicy(policy) {
    if (!policy) return;
    selfServiceInput.checked = Boolean(policy.selfServiceEnabled);
    legacyIssuanceInput.checked = Boolean(policy.legacyCodeIssuanceEnabled);
    defaultSitesInput.value = String(policy.defaultSiteLimit ?? 1);
    defaultStorageInput.value = policy.defaultStorageLimitBytes === null || policy.defaultStorageLimitBytes === undefined
      ? ''
      : String(policy.defaultStorageLimitBytes);
    updateBytePreview(defaultStorageInput, defaultStoragePreview, '不限制');

    const configured = Boolean(policy.storageEnforcementConfigured);
    enforcementBadge.textContent = configured ? '已配置容量执行' : '未配置存储暂存节点';
    enforcementBadge.dataset.state = configured ? 'ready' : 'degraded';
    enforcementHint.textContent = configured
      ? '私有暂存节点与容量上限检查已就绪，同步时将按账号剩余额度校验。'
      : '尚未配置 KINPIN_STORAGE_STAGE_RPC；若为账号设置存储上限，同步将返回「限额同步暂不可用」。';
    onPolicyChange?.(policy);
  }

  function renderAccount(data) {
    if (!data) {
      accountEditor.hidden = true;
      return;
    }
    currentAccountId = data.accountId;
    accountEditor.hidden = false;
    const overrides = data.overrides ?? {};
    const act = data.activation ?? {};
    eligibleInput.checked = Boolean(overrides.eligible);
    siteLimitInput.value = overrides.siteLimit === null || overrides.siteLimit === undefined ? '' : String(overrides.siteLimit);
    storageLimitInput.value = overrides.storageLimitBytes === null || overrides.storageLimitBytes === undefined
      ? ''
      : String(overrides.storageLimitBytes);
    updateBytePreview(storageLimitInput, storageLimitPreview, '继承默认值');

    sitesUsageEl.textContent = `${act.usedSites ?? 0} / ${act.siteLimit ?? 0}`;
    const metrics = storageSummaryMetrics(act.storage);
    storageUsedEl.textContent = metrics.usedText;
    storageUsedEl.title = formatExactBytes(metrics.used);
    storageReservedEl.textContent = metrics.reservedText;
    storageReservedEl.title = formatExactBytes(metrics.reserved);
    storageRemainingEl.textContent = metrics.remainingText;
    storageRemainingEl.title = metrics.remaining !== null ? formatExactBytes(metrics.remaining) : '';
    accountingBadge.hidden = !metrics.pending;
  }

  async function load({ force = false } = {}) {
    if (loaded && !force) return;
    message(policyMessage, '正在读取策略…');
    try {
      const { payload } = await api('/api/v1/admin/activation');
      loaded = true;
      renderPolicy(payload);
      message(policyMessage, '');
    } catch (error) {
      message(policyMessage, error.message, true);
    }
  }

  defaultStorageInput?.addEventListener('input', () => {
    updateBytePreview(defaultStorageInput, defaultStoragePreview, '不限制');
  });
  storageLimitInput?.addEventListener('input', () => {
    updateBytePreview(storageLimitInput, storageLimitPreview, '继承默认值');
  });

  policyForm?.addEventListener('submit', async event => {
    event.preventDefault();
    const sitesVal = Number(defaultSitesInput.value);
    if (!Number.isInteger(sitesVal) || sitesVal < 0 || sitesVal > 10000) {
      message(policyMessage, '默认站点名额须为 0–10000 的整数。', true);
      defaultSitesInput.focus();
      return;
    }
    const storageParsed = parseNullableInt(defaultStorageInput.value, { label: '默认存储上限' });
    if (!storageParsed.ok) {
      message(policyMessage, storageParsed.error, true);
      defaultStorageInput.focus();
      return;
    }
    policySaveBtn.disabled = true;
    message(policyMessage, '正在保存全站策略…');
    try {
      const { payload } = await api('/api/v1/admin/activation', {
        method: 'PUT',
        data: {
          selfServiceEnabled: selfServiceInput.checked,
          legacyCodeIssuanceEnabled: legacyIssuanceInput.checked,
          defaultSiteLimit: sitesVal,
          defaultStorageLimitBytes: storageParsed.value,
        },
      });
      loaded = true;
      renderPolicy(payload);
      message(policyMessage, '已保存全站开通策略。');
    } catch (error) {
      message(policyMessage, error.message, true);
    } finally {
      policySaveBtn.disabled = false;
    }
  });

  lookupForm?.addEventListener('submit', async event => {
    event.preventDefault();
    const id = lookupInput.value.trim();
    if (!id) {
      message(lookupMessage, '请输入账号编号。', true);
      lookupInput.focus();
      return;
    }
    lookupBtn.disabled = true;
    message(lookupMessage, '正在查询账号…');
    message(saveMessage, '');
    try {
      const { payload } = await api('/api/v1/admin/activation/accounts/' + encodeURIComponent(id));
      renderAccount(payload);
      message(lookupMessage, `已载入账号 ${payload.accountId}。`);
    } catch (error) {
      accountEditor.hidden = true;
      currentAccountId = '';
      message(lookupMessage, error.code === 'account_not_found' ? '未找到该账号编号，请核对后重试。' : error.message, true);
    } finally {
      lookupBtn.disabled = false;
    }
  });

  overrideForm?.addEventListener('submit', async event => {
    event.preventDefault();
    if (!currentAccountId) return;
    const siteParsed = parseNullableInt(siteLimitInput.value, { max: 10000, label: '个别站点限额' });
    if (!siteParsed.ok) {
      message(saveMessage, siteParsed.error, true);
      siteLimitInput.focus();
      return;
    }
    const storageParsed = parseNullableInt(storageLimitInput.value, { label: '个别存储上限' });
    if (!storageParsed.ok) {
      message(saveMessage, storageParsed.error, true);
      storageLimitInput.focus();
      return;
    }
    overrideSaveBtn.disabled = true;
    message(saveMessage, '正在保存账号设置…');
    try {
      const { payload } = await api('/api/v1/admin/activation/accounts/' + encodeURIComponent(currentAccountId), {
        method: 'PUT',
        data: {
          eligible: eligibleInput.checked,
          siteLimit: siteParsed.value,
          storageLimitBytes: storageParsed.value,
        },
      });
      renderAccount(payload);
      message(saveMessage, '已保存账号资格与额度。');
    } catch (error) {
      message(saveMessage, error.code === 'account_not_found' ? '账号不存在。' : error.message, true);
    } finally {
      overrideSaveBtn.disabled = false;
    }
  });

  return {
    load,
    reset() {
      loaded = false;
      currentAccountId = '';
      accountEditor.hidden = true;
      lookupForm?.reset();
      overrideForm?.reset();
      message(policyMessage, '');
      message(lookupMessage, '');
      message(saveMessage, '');
    },
  };
}
