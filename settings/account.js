import { activationReasonText, formatExactBytes, storageSummaryMetrics } from './quota-kit.js';

export const socialNames = Object.freeze({ google: 'Google', github: 'GitHub' });

const providerNames = { wallet: '钱包', ...socialNames };
const accountErrors = {
  account_changed: '登录状态已变更，请重新发起关联。',
  account_merge_required: '请确认合并两个账号的站点权限后再试。',
  account_provider_conflict: '这两个账号已有同一种登录方式，请先检查各自的关联。',
  account_link_failed: '暂时无法保存登录方式，请重试。',
  last_login_method: '请保留至少一种登录方式。',
};

export function accountResult(code) {
  const results = {
    account_linked: '已关联登录方式。两种方式都可以进入此账号。',
    cancelled: '已取消社交账号授权。',
    expired: '这次登录请求已失效，请再试一次。',
    busy: '登录请求较多，请稍后重试。',
    ...accountErrors,
  };
  return Object.hasOwn(results, code) ? results[code] : '社交登录未完成，请重试。';
}

export function setupAccountMethods({ api, message, copySecret, sessionIdentity, enabledProviders, linkWallet, onMerged, signOut }) {
  const panel = document.getElementById('account-methods');
  const list = document.getElementById('account-method-list');
  const feedback = document.getElementById('account-method-message');
  const hint = document.getElementById('account-method-hint');
  const controls = [...panel.querySelectorAll('[data-link-identity]')];
  const quotaCard = document.getElementById('account-quota-card');
  const accountIdEl = document.getElementById('account-id-value');
  const copyAccountIdBtn = document.getElementById('copy-account-id');
  const copyAccountIdFeedback = document.getElementById('copy-account-id-feedback');
  const activationBadge = document.getElementById('account-activation-badge');
  const sitesQuotaEl = document.getElementById('account-sites-quota');
  const sitesRemainingEl = document.getElementById('account-sites-remaining');
  const accountingBadge = document.getElementById('account-accounting-badge');
  const storageUsedEl = document.getElementById('account-storage-used');
  const storageLimitEl = document.getElementById('account-storage-limit');
  const storageReservedEl = document.getElementById('account-storage-reserved');
  const storageRemainingEl = document.getElementById('account-storage-remaining');
  const storageRemainingNoteEl = document.getElementById('account-storage-remaining-note');
  const storageMeterEl = document.getElementById('account-storage-meter');
  const storageUsedBar = document.getElementById('account-storage-used-bar');
  const storageReservedBar = document.getElementById('account-storage-reserved-bar');
  const activationReasonEl = document.getElementById('account-activation-reason');
  let account = null;
  let busy = false;
  let loadSequence = 0;

  copyAccountIdBtn?.addEventListener('click', () => {
    if (!account?.accountId) return;
    copySecret?.({ value: account.accountId }, copyAccountIdFeedback, copyAccountIdBtn);
  });

  function renderQuota() {
    if (!quotaCard) return;
    if (!account?.accountId) {
      quotaCard.hidden = true;
      return;
    }
    quotaCard.hidden = false;
    accountIdEl.textContent = account.accountId;
    const act = account.activation;
    if (!act) return;
    if (activationBadge) {
      if (act.canRegister) {
        activationBadge.textContent = '自助开通可用';
        activationBadge.dataset.state = 'ready';
      } else if (act.eligible) {
        activationBadge.textContent = act.reason === 'site_quota_exceeded' ? '名额已满' : '自助已暂停';
        activationBadge.dataset.state = 'degraded';
      } else {
        activationBadge.textContent = '未在试点名单';
        activationBadge.dataset.state = '';
      }
    }
    sitesQuotaEl.textContent = `${act.usedSites ?? 0} / ${act.siteLimit ?? 0}`;
    sitesRemainingEl.textContent = `剩余 ${act.remainingSites ?? 0} 站`;

    const metrics = storageSummaryMetrics(act.storage);
    accountingBadge.hidden = !metrics.pending;
    storageUsedEl.textContent = metrics.usedText;
    storageUsedEl.title = formatExactBytes(metrics.used);
    storageLimitEl.textContent = metrics.hasLimit ? `上限 ${metrics.limitText}` : '上限 未限制';
    storageLimitEl.title = metrics.hasLimit ? formatExactBytes(metrics.limit) : '';
    storageReservedEl.textContent = metrics.reservedText;
    storageReservedEl.title = formatExactBytes(metrics.reserved);
    storageRemainingEl.textContent = metrics.remainingText;
    storageRemainingEl.title = metrics.remaining !== null ? formatExactBytes(metrics.remaining) : '';
    storageRemainingNoteEl.textContent = metrics.pending ? '部分快照用量核算中' : '按唯一块去重计量';

    if (metrics.hasLimit && metrics.limit > 0) {
      storageMeterEl.hidden = false;
      storageUsedBar.style.width = `${metrics.usedPct}%`;
      storageReservedBar.style.width = `${metrics.reservedPct}%`;
    } else {
      storageMeterEl.hidden = true;
    }

    if (!act.canRegister && act.reason) {
      activationReasonEl.hidden = false;
      activationReasonEl.textContent = activationReasonText(act.reason);
    } else {
      activationReasonEl.hidden = true;
      activationReasonEl.textContent = '';
    }
  }

  function render() {
    renderQuota();
    const providers = (account?.socialProviders ?? []).filter(provider => Object.hasOwn(socialNames, provider));
    const methods = account?.wallet ? ['wallet', ...providers] : providers;
    const lastMethod = methods.length === 1;
    hint.hidden = !lastMethod;
    const rows = methods.map(provider => {
      const row = document.createElement('li');
      const label = document.createElement('span');
      label.textContent = providerNames[provider];
      row.append(label);
      if (provider === 'wallet') {
        const address = document.createElement('span');
        address.className = 'wallet-address';
        address.textContent = account.wallet;
        row.append(address);
      }
      if (provider === account.currentProvider) {
        const current = document.createElement('span');
        current.className = 'hint';
        current.textContent = '当前登录';
        row.append(current);
      }
      const disconnect = document.createElement('button');
      disconnect.type = 'button';
      disconnect.className = 'secondary compact';
      disconnect.setAttribute('aria-label', '解除 ' + providerNames[provider] + ' 关联');
      disconnect.textContent = '解除关联';
      disconnect.disabled = busy || lastMethod;
      disconnect.addEventListener('click', () => unlink(provider));
      row.append(disconnect);
      return row;
    });
    list.replaceChildren(...rows);
    for (const button of controls) {
      const provider = button.dataset.linkIdentity;
      button.hidden = !account || methods.includes(provider) || (provider !== 'wallet' && !enabledProviders().has(provider));
      button.disabled = busy;
    }
  }

  async function load() {
    const sequence = ++loadSequence;
    const active = sessionIdentity();
    try {
      const { payload } = await api('/api/v1/account');
      if (sequence !== loadSequence || active !== sessionIdentity()) return;
      account = payload;
      render();
    } catch (error) {
      if (sequence === loadSequence && active === sessionIdentity()) message(feedback, error.message, true);
    }
  }

  async function update(operation) {
    if (busy || !account) return;
    const active = sessionIdentity();
    busy = true;
    ++loadSequence;
    render();
    try {
      await operation();
    } catch (error) {
      if (active === sessionIdentity()) message(feedback, accountErrors[error.code] ?? error.message, true);
    } finally {
      if (active === sessionIdentity()) {
        busy = false;
        render();
      }
    }
  }

  function unlink(provider) {
    const isCurrent = account.currentProvider === provider;
    const prompt = isCurrent
      ? '解除当前登录方式后，需要用另一种方式重新登录。继续吗？'
      : '解除关联后，这种登录方式将失去当前账号的站点权限。继续吗？';
    if (!window.confirm(prompt)) return;
    return update(async () => {
      await api('/api/v1/account/identities/' + provider, { method: 'DELETE' });
      if (isCurrent) {
        await signOut();
        return;
      }
      await load();
      message(feedback, '已解除 ' + providerNames[provider] + ' 关联。');
    });
  }

  for (const button of controls) {
    button.addEventListener('click', () => {
      if (!window.confirm('如果另一种登录方式已有 Kinpin 账号，关联后双方的登录方式都能管理两个账号原有的站点。继续吗？')) return;
      const provider = button.dataset.linkIdentity;
      update(async () => {
        if (provider === 'wallet') {
          account = await linkWallet(feedback);
          message(feedback, '已关联钱包。');
          await onMerged();
          return;
        }
        const { payload } = await api('/api/v1/account/social/' + provider, {
          method: 'POST', cookies: true, data: { merge: true },
        });
        location.assign(payload.url);
      });
    });
  }

  return {
    load,
    render,
    showResult(code) {
      message(feedback, accountResult(code), !['account_linked', 'cancelled'].includes(code));
    },
    reset() {
      ++loadSequence;
      account = null;
      busy = false;
      message(feedback, '');
      if (copyAccountIdFeedback) message(copyAccountIdFeedback, '');
      render();
    },
  };
}
