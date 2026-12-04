import { renderSite, siteDisplayName } from './site.js';
import { renderDirectory, renderOverview, siteHref } from './console.js';
import { applyBrand, setupBrandEditor } from './brand.js';
import { setupSocialEditor } from './social-admin.js';
import { setupCommentsPage } from './comments-page.js';
import { accountResult, setupAccountMethods, socialNames } from './account.js';
import { bindCharCounter, bindTabGroup, setFieldError, validateSlugValue, validateSourceValue } from './form-kit.js';
import { setupAdminActivation } from './admin-activation.js';
import { activationReasonText } from './quota-kit.js';

const THEME_KEY = 'kinpin-theme';
function normalizeTheme(value) {
  return value === 'dark' ? 'dark' : 'light';
}
function applyTheme(value) {
  const theme = normalizeTheme(value);
  const isDark = theme === 'dark';
  document.documentElement.dataset.theme = theme;
  const label = isDark ? '切换浅色主题' : '切换深色主题';
  for (const btn of document.querySelectorAll('[data-theme-toggle]')) {
    btn.setAttribute('aria-label', label);
    btn.setAttribute('title', label);
    btn.setAttribute('aria-pressed', String(isDark));
  }
}
try {
  applyTheme(localStorage.getItem(THEME_KEY));
} catch {
  applyTheme('light');
}
document.addEventListener('click', event => {
  const btn = event.target.closest?.('[data-theme-toggle]');
  if (!btn) return;
  const next = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark';
  applyTheme(next);
  try { localStorage.setItem(THEME_KEY, next); } catch {}
});
window.addEventListener('storage', event => {
  if (event.key === THEME_KEY) applyTheme(event.newValue);
});

const byId = id => document.getElementById(id);
const signOut = byId('sign-out');
const loginPanel = byId('login-panel');
const loginTitle = byId('login-title');
const walletLogin = byId('wallet-login');
const walletButton = byId('wallet-sign-in');
const walletMessage = byId('wallet-message');
const adminLoginForm = byId('admin-login-form');
const adminUsernameInput = byId('admin-username');
const adminPasswordInput = byId('admin-password');
const revealAdminPassword = byId('reveal-admin-password');
const adminSignInButton = byId('admin-sign-in');
const adminLoginMessage = byId('admin-login-message');
const socialButtons = [...document.querySelectorAll('[data-social-provider]')];
const socialMessage = byId('social-login-message');
const sessionMessage = byId('session-message');
const claimSite = byId('claim-site');
const claimMessage = byId('claim-message');
const pageTitle = byId('page-title');
const sites = byId('sites');
const workspace = byId('workspace');
const switchPage = byId('switch-page');
const activate = byId('activate');
const activationCode = byId('activation-code');
const activationMessage = byId('activation-message');
const operator = byId('operator');
const issueCode = byId('issue-code');
const issueResult = byId('issue-result');
const issuedActivationCode = byId('issued-activation-code');
const issueMessage = byId('issue-message');
const siteListMessage = byId('site-list-message');
const refreshSites = byId('refresh-sites');
const workspaceMessage = byId('workspace-message');

let token = '';
let socialProvider = '';
let socialRef = '';
let adminUser = '';
let adminRef = '';
let adminConfigured = true;
let enabledSocial = new Set();
let activationAttempt;
let walletAddress = '';
let siteEntries = [];
let sessionIsAdmin = false;
let restoringSession = true;
let activationAccount = null;
let activationAccountSeq = 0;

const serviceName = () => document.body.dataset.serviceName || 'Kinpin';
const activeCookieRef = () => (consolePage() === 'admin' ? (adminRef || socialRef) : (socialRef || adminRef));
const brandEditor = setupBrandEditor({ api, message, onSave: brand => {
  applyBrand(brand);
  showPage();
} });
const socialEditor = setupSocialEditor({
  api,
  message,
  copySecret,
  onSave: () => refreshAuthOptions(),
});
const commentsPage = setupCommentsPage({
  api,
  message,
  flashCopied,
  onSiteUpdate,
  siteHref,
});
const accountMethods = setupAccountMethods({
  api,
  message,
  copySecret,
  sessionIdentity: () => sessionIdentity(),
  enabledProviders: () => enabledSocial,
  linkWallet: feedback => getWalletSession(feedback, { link: true }),
  async onMerged() {
    const { payload } = await api('/api/v1/sites');
    siteEntries = payload;
    commentsPage.syncNavBadgeFromSites(payload);
  },
  signOut: signOutSession,
});
const adminActivation = setupAdminActivation({
  api,
  message,
  onPolicyChange(policy) {
    const legacyStatus = byId('legacy-issuance-status');
    if (legacyStatus) {
      legacyStatus.hidden = Boolean(policy.legacyCodeIssuanceEnabled);
      legacyStatus.textContent = policy.legacyCodeIssuanceEnabled
        ? ''
        : '旧版开通码签发已关闭；已签发且在有效期内的旧码仍可兑换。';
    }
    issueCode.disabled = !policy.legacyCodeIssuanceEnabled;
  },
});

const pageCopy = {
  activateSignIn: ['开通站点', '登录后查看自助开通资格，或使用有效开通码登记站点。'],
  activate: ['登记站点', ''],
  adminActivate: ['登记站点', ''],
  signIn: ['', '管理已固定站点与历史快照。'],
  adminSignIn: ['超级管理员登录', '使用管理员账号与密码登录。'],
  detail: ['站点详情', ''],
  overview: ['概览', ''],
  directory: ['站点', ''],
  comments: ['评论管理', '集中审核读者留言与配置评论开关。'],
  access: ['账号设置', ''],
  admin: ['超级管理员', ''],
};

const sessionIdentity = () => token || adminRef || socialRef;
const hasAccount = () => sessionIsAdmin || Boolean(walletAddress || socialProvider);

async function api(path, {
  method = 'GET',
  data,
  authorization = token ? `Bearer ${token}` : '',
  cookies = !authorization && Boolean(adminRef || socialProvider),
  sessionRef = cookies ? activeCookieRef() : '',
  walletReturn = false,
} = {}) {
  const requestSession = sessionIdentity();
  const headers = { Accept: 'application/json' };
  if (authorization) headers.Authorization = authorization;
  if (sessionRef) headers['X-Kinpin-Session'] = sessionRef;
  if (walletReturn) headers['X-Kinpin-Wallet-Return'] = '1';
  if (data !== undefined) headers['Content-Type'] = 'application/json';
  let response;
  try {
    response = await fetch(path, {
      method, headers, body: data === undefined ? undefined : JSON.stringify(data),
      cache: 'no-store', credentials: cookies ? 'same-origin' : 'omit', redirect: 'error',
    });
  } catch {
    throw new Error(`无法连接 ${serviceName()}，请稍后重试。`);
  }
  if (!response.ok) {
    const failure = await response.json().catch(() => ({}));
    if (cookies && response.status === 401 && sessionRef && sessionRef === activeCookieRef()) {
      const wasAdmin = sessionRef === adminRef;
      clearSession();
      message(wasAdmin ? adminLoginMessage : socialMessage, '登录已到期，请重新登录。', true);
    }
    const messages = {
      401: cookies ? '登录已到期，请重新登录。' : (failure?.error || '认证失败，请重试。'),
      403: '当前账号没有操作权限。',
      404: '当前登录无法管理这个站点。',
      409: '这个 ENS 名称已经在另一个托管站点开启了公共网关。',
    };
    const error = new Error(failure?.code ? (failure.error || messages[response.status]) : (messages[response.status] ?? failure?.error ?? '服务暂时无法处理请求，请稍后重试。'));
    throw Object.assign(error, { status: response.status, code: failure?.code });
  }
  const payload = response.status === 204 ? null : await response.json();
  if (requestSession !== sessionIdentity()) throw new Error('登录状态已变更，请重试。');
  return { payload, isAdmin: response.headers.get('X-Kinpin-Access') === 'administrator' };
}

function message(element, content, error = false) {
  element.textContent = content;
  element.toggleAttribute('data-error', error);
}

function showAdminPassword(visible) {
  adminPasswordInput.type = visible ? 'text' : 'password';
  revealAdminPassword.textContent = visible ? '隐藏密码' : '显示密码';
}

function setLoginBusy(busy, button, label) {
  for (const control of [walletButton, adminUsernameInput, adminPasswordInput, revealAdminPassword, adminSignInButton]) {
    control.disabled = busy;
  }
  updateSocialButtons();
  button.setAttribute('aria-busy', String(busy));
  button.firstElementChild.textContent = label;
}

function updateSocialButtons() {
  for (const button of socialButtons) {
    const enabled = enabledSocial.has(button.dataset.socialProvider);
    button.hidden = !enabled;
    button.disabled = walletButton.disabled || !enabled;
  }
  const adminSignIn = consolePage() === 'admin' && !sessionIdentity();
  byId('login-social').hidden = adminSignIn || (enabledSocial.size === 0 && !socialMessage.textContent);
}

for (const button of socialButtons) {
  button.addEventListener('click', () => {
    const provider = button.dataset.socialProvider;
    if (!enabledSocial.has(provider)) return;
    const next = new URLSearchParams({ next: location.pathname + location.search });
    location.assign(`/auth/social/${provider}/start?${next}`);
  });
}

revealAdminPassword.addEventListener('click', () => showAdminPassword(adminPasswordInput.type === 'password'));
adminUsernameInput.addEventListener('input', () => message(adminLoginMessage, ''));
adminPasswordInput.addEventListener('input', () => message(adminLoginMessage, ''));

function consolePage() {
  switch (location.pathname) {
    case '/activate': return 'activate';
    case '/admin': return 'admin';
    case '/console/comments': return 'comments';
    case '/console/sites':
    case '/settings': return 'directory';
    case '/console/access': return 'access';
    default: return 'overview';
  }
}

function showPage(focus = false, initialToken = '') {
  if (restoringSession) return;
  const destination = consolePage();
  const registration = destination === 'activate';
  const adminPage = destination === 'admin';
  const signedIn = Boolean(sessionIdentity()) && !registration;
  const canRegister = registration && hasAccount();
  const showLogin = !signedIn && !canRegister;
  const adminSignIn = adminPage && showLogin;
  const manage = adminPage && signedIn && sessionIsAdmin;
  const slug = new URLSearchParams(location.search).get('site');
  const site = signedIn && destination === 'directory'
    ? siteEntries.find(entry => entry.slug === slug) ??
      (location.pathname === '/settings' && slug === null ? siteEntries[0] : undefined)
    : undefined;

  let view = destination;
  if (registration && sessionIsAdmin) view = 'adminActivate';
  if (showLogin) view = adminSignIn ? 'adminSignIn' : registration ? 'activateSignIn' : 'signIn';
  if (site) view = 'detail';
  const [currentTitle, description] = pageCopy[view];
  const title = view === 'signIn' ? `登录 ${serviceName()}` : currentTitle;

  const activeHeading = showLogin ? loginTitle : pageTitle;
  const introEl = byId(showLogin ? 'login-intro' : 'page-intro');
  document.title = view === 'signIn' ? title : (site ? siteDisplayName(site) : title) + ' · ' + serviceName();
  activeHeading.textContent = title;
  introEl.textContent = description;
  introEl.hidden = !description;
  document.body.classList.toggle('has-login', showLogin);
  document.body.classList.toggle('admin-login', adminSignIn);
  document.body.classList.toggle('has-console', signedIn);
  byId('main').classList.toggle('is-console', signedIn);
  byId('workspace-path').hidden = !signedIn;
  byId('workspace-view').textContent = signedIn ? title : '';
  byId('console-navigation').hidden = !signedIn;
  byId('view-toolbar').hidden = !signedIn || destination === 'access' || destination === 'comments' || adminPage;
  refreshSites.hidden = Boolean(site);
  for (const link of document.querySelectorAll('[data-view]')) {
    if (link.dataset.view === destination) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }

  loginPanel.hidden = !showLogin;
  walletLogin.hidden = adminSignIn;
  adminLoginForm.hidden = !adminSignIn;
  updateSocialButtons();
  if (adminSignIn && !adminConfigured) {
    message(adminLoginMessage, '未配置管理员密码（KINPIN_ADMIN_PASSWORD）。', true);
  }
  byId('page-heading').hidden = showLogin;
  byId('access-panel').hidden = !canRegister;
  activate.hidden = !canRegister;
  if (canRegister && !sessionIsAdmin) loadActivationAccount();
  syncActivationCodeMode();
  const identity = walletAddress || (socialProvider ? socialNames[socialProvider] + ' 账号'
    : sessionIsAdmin ? `管理员（${adminUser || 'admin'}）` : '');
  byId('activation-wallet').textContent = sessionIsAdmin ? '管理员登记' : identity;
  signOut.hidden = !sessionIdentity();
  const sessionLabel = byId('session-label');
  sessionLabel.hidden = !sessionIdentity();
  sessionLabel.textContent = walletAddress ? walletAddress.slice(0, 6) + '…' + walletAddress.slice(-4) : identity;
  sessionLabel.title = walletAddress;
  switchPage.hidden = signedIn;
  switchPage.href = registration || adminSignIn ? '/console' : '/activate';
  switchPage.textContent = registration || adminSignIn ? '进入工作台' : '开通站点';

  workspace.hidden = !signedIn;
  byId('overview-panel').hidden = !signedIn || destination !== 'overview';
  byId('directory-panel').hidden = !signedIn || destination !== 'directory' || Boolean(site);
  byId('detail-panel').hidden = !site;
  byId('comments-panel').hidden = !signedIn || destination !== 'comments';
  byId('account-panel').hidden = !signedIn || destination !== 'access';
  byId('account-identity').textContent = sessionIsAdmin ? identity : '';
  byId('account-identity').hidden = !sessionIsAdmin;
  byId('account-methods').hidden = !signedIn || sessionIsAdmin;
  byId('site-claim-panel').hidden = !signedIn || sessionIsAdmin;
  byId('admin-navigation').hidden = !sessionIsAdmin;
  byId('manage-activation-link').hidden = !sessionIsAdmin;
  byId('admin-panel').hidden = !manage;
  byId('admin-required').hidden = !adminPage || !signedIn || sessionIsAdmin;
  operator.hidden = !manage;
  if (manage) {
    byId('admin-site-count').textContent = siteEntries.length;
    byId('admin-ready-count').textContent = siteEntries.filter(site => site.current).length;
    const requestedTab = new URLSearchParams(location.search).get('tab');
    adminTabs.activate(requestedTab, { user: false });
    adminActivation.load();
    brandEditor.load();
    socialEditor.load();
  }
  syncActivationPreview?.();
  if (signedIn) commentsPage.syncNavBadgeFromSites(siteEntries);
  sites.replaceChildren();
  if (site) {
    const card = renderSite(site, {
      api, message, copySecret,
      canViewToken: hasAccount(), initialToken, isAdmin: sessionIsAdmin,
      onUpdate(entry) {
        onSiteUpdate(entry);
        showCommentEmbed(card, entry);
        document.title = siteDisplayName(entry) + ' · ' + serviceName();
      },
      onDelete: onSiteDelete,
    });
    bindComments(card, site);
    sites.append(card);
  } else if (signedIn && destination === 'overview') {
    renderOverview(siteEntries, { flashCopied });
  } else if (signedIn && destination === 'directory') {
    renderDirectory(siteEntries);
  } else if (signedIn && destination === 'comments') {
    commentsPage.syncSites(siteEntries);
    commentsPage.load();
  } else if (signedIn && destination === 'access' && !sessionIsAdmin) {
    accountMethods.load();
  }
  message(workspaceMessage, signedIn && !site && destination === 'directory' && slug ? '当前账户无法访问这个站点。' : '');
  if (focus) activeHeading.focus();
}

function onSiteUpdate(site) {
  const index = siteEntries.findIndex(entry => entry.slug === site.slug);
  if (index >= 0) siteEntries[index] = site;
}

function onSiteDelete(slug) {
  siteEntries = siteEntries.filter(entry => entry.slug !== slug);
  history.replaceState(null, '', '/console/sites');
  showPage(true);
  message(workspaceMessage, '站点已删除。');
}

function enterSettings(entries, isAdmin, initialToken = '') {
  siteEntries = entries;
  sessionIsAdmin = isAdmin;
  showPage(true, initialToken);
}

byId('site-filter').addEventListener('input', () => renderDirectory(siteEntries));
for (const control of [byId('site-status-filter'), byId('site-sort')]) {
  control.addEventListener('change', () => renderDirectory(siteEntries));
}
refreshSites.addEventListener('click', async () => {
  refreshSites.disabled = true;
  message(workspaceMessage, '正在读取站点…');
  try {
    const { payload, isAdmin } = await api('/api/v1/sites');
    if (workspace.hidden) return;
    siteEntries = payload;
    sessionIsAdmin = isAdmin;
    showPage();
    message(workspaceMessage, '已刷新。');
  } catch (error) {
    message(workspaceMessage, error.message, true);
  } finally {
    refreshSites.disabled = false;
  }
});

async function getWalletSession(feedback, { link = false } = {}) {
  const provider = window.ethereum;
  if (!provider?.request) {
    throw new Error(`请在已连接钱包扩展的浏览器或 MetaMask 内置浏览器中打开 ${serviceName()}。`);
  }
  const identity = sessionIdentity();
  const endpoint = link ? '/api/v1/account/wallet' : '/api/v1/sites/wallet';
  const options = link ? {} : { authorization: '', cookies: false };
  try {
    message(feedback, '请在钱包中确认连接。');
    const [address] = await provider.request({ method: 'eth_requestAccounts' });
    if (!address) throw new Error('请选择一个以太坊钱包账户。');
    const chainId = BigInt(await provider.request({ method: 'eth_chainId' })).toString();
    if (link && identity !== sessionIdentity()) throw new Error('登录状态已变更，请重试。');
    const { payload: challenge } = await api(endpoint + '/challenge', {
      ...options, method: 'POST', data: link ? { address, chainId, merge: true } : { address, chainId },
    });
    const messageHex = '0x' + Array.from(new TextEncoder().encode(challenge.message),
      byte => byte.toString(16).padStart(2, '0')).join('');
    message(feedback, link ? '请在钱包中确认关联签名。' : `请在钱包中确认 ${serviceName()} 登录签名。`);
    const signature = await provider.request({ method: 'personal_sign', params: [messageHex, address] });
    const checkWallet = async () => {
      const [current] = await provider.request({ method: 'eth_accounts' });
      if (current?.toLowerCase() !== address.toLowerCase()) throw new Error('钱包账户已切换，请重试。');
    };
    if (link) {
      await checkWallet();
      if (identity !== sessionIdentity()) throw new Error('登录状态已变更，请重试。');
    }
    const { payload: session } = await api(link ? endpoint : endpoint + '/verify', {
      ...options, method: 'POST', data: { ticket: challenge.ticket, signature },
    });
    if (!link) await checkWallet();
    return session;
  } catch (error) {
    if (error.code === 4001) throw new Error('已取消钱包连接或签名。');
    if (error.status === 401) throw new Error('钱包签名无效或已过期，请重新签名。');
    throw error;
  }
}

function newSiteToken() {
  const bytes = crypto.getRandomValues(new Uint8Array(32));
  return 'kp_' + btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function flashCopied(button) {
  if (!button) return;
  const original = button.dataset.copyLabel ?? button.textContent;
  button.dataset.copyLabel = original;
  button.textContent = '已复制';
  button.dataset.copied = 'true';
  clearTimeout(Number(button.dataset.copyTimer));
  button.dataset.copyTimer = String(setTimeout(() => {
    button.textContent = original;
    delete button.dataset.copied;
  }, 1800));
}

async function copySecret(field, feedback, button) {
  try {
    await navigator.clipboard.writeText(field.value);
    flashCopied(button);
    message(feedback, '已复制。');
  } catch {
    field.focus();
    field.select();
    message(feedback, '已选中，可用系统的复制命令保存。');
  }
}

function showCommentEmbed(card, site) {
  card.querySelector('[data-comment-code]').value = '<script defer src="' + window.location.origin + '/comments.js" data-slug="' + site.slug
    + '" data-site="' + site.source + '"></script>';
}

function bindComments(card, site) {
  const section = card.querySelector('[data-comments]');
  const part = name => section.querySelector('[data-comment-' + name + ']');
  const endpoint = '/api/v1/sites/' + encodeURIComponent(site.slug) + '/comments';
  const form = part('toggle');
  const checkbox = form.querySelector('input');
  const save = form.querySelector('button');
  const code = part('code');
  const list = part('list');
  const filter = part('filter');
  const refresh = part('refresh');
  const more = part('more');
  const feedback = part('feedback');
  let next = '';
  let busy = false;

  function showEnabled(enabled) {
    checkbox.checked = enabled;
    part('embed').hidden = !enabled;
  }

  function rowFor(comment) {
    const row = document.createElement('li');
    const title = document.createElement('strong');
    title.textContent = comment.name || '读者';
    const article = document.createElement('p');
    article.className = 'hint';
    article.textContent = comment.articleId + ' · ' + new Date(comment.createdAt).toLocaleString();
    const text = document.createElement('p');
    text.className = 'comment-text';
    text.textContent = comment.body;
    const action = document.createElement('button');
    action.type = 'button';
    action.className = 'secondary';
    const shouldApprove = comment.status !== 'approved';
    action.textContent = shouldApprove ? '批准公开' : '隐藏';
    action.addEventListener('click', () => review(comment, shouldApprove ? 'approved' : 'hidden'));
    row.append(title, article, text, action);
    if (comment.status === 'pending') {
      const hide = document.createElement('button');
      hide.type = 'button';
      hide.className = 'secondary';
      hide.textContent = '隐藏';
      hide.addEventListener('click', () => review(comment, 'hidden'));
      row.append(hide);
    }
    return row;
  }

  function setBusy(value) {
    busy = filter.disabled = refresh.disabled = more.disabled = value;
    for (const button of list.querySelectorAll('button')) button.disabled = value;
  }

  async function load(before = '') {
    if (busy) return;
    setBusy(true);
    message(feedback, '正在读取…');
    try {
      const query = new URLSearchParams({ status: filter.value });
      if (before) query.set('before', before);
      const { payload: page } = await api(endpoint + '?' + query);
      if (!before) list.replaceChildren();
      list.append(...page.comments.map(rowFor));
      next = page.before || '';
      more.hidden = !next;
      message(feedback, list.childElementCount ? '' : '暂无留言。');
    } catch (error) {
      message(feedback, error.message, true);
    } finally {
      setBusy(false);
    }
  }

  async function review(comment, status) {
    if (busy) return;
    setBusy(true);
    try {
      await api(endpoint + '/' + encodeURIComponent(comment.id), {
        method: 'PUT', data: { status, expectedStatus: comment.status },
      });
      setBusy(false);
      await load();
    } catch (error) {
      if (error.code === 'comment_status_changed') {
        setBusy(false);
        await load();
      }
      message(feedback, error.message, true);
    } finally {
      setBusy(false);
    }
  }

  showCommentEmbed(card, site);
  showEnabled(Boolean(site.commentsEnabled));
  const commentsJump = card.querySelector('[data-console-comments]');
  if (commentsJump) {
    commentsJump.href = '/console/comments?site=' + encodeURIComponent(site.slug);
    commentsJump.dataset.consoleLink = '';
    commentsJump.addEventListener('click', event => event.stopPropagation());
  }
  const commentCopy = part('copy');
  commentCopy.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(code.value);
      flashCopied(commentCopy);
      message(part('state'), '已复制嵌入代码。');
    } catch {
      code.focus();
      code.select();
    }
  });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    save.disabled = checkbox.disabled = true;
    try {
      const { payload: updated } = await api(endpoint + '/settings', {
        method: 'PUT', data: { enabled: checkbox.checked },
      });
      showEnabled(Boolean(updated.commentsEnabled));
      onSiteUpdate(updated);
      message(part('state'), '已保存评论设置。');
    } catch (error) {
      message(part('state'), error.message, true);
    } finally {
      save.disabled = checkbox.disabled = false;
    }
  });
  refresh.addEventListener('click', () => load());
  filter.addEventListener('change', () => load());
  more.addEventListener('click', () => load(next));
  card.addEventListener('site:tab', event => {
    if (event.detail.tab === 'comments' && checkbox.checked && !list.childElementCount) load();
  });
  if (card.dataset.activeTab === 'comments' && checkbox.checked) load();
  if (site.telegramReviewAvailable) bindTelegramReview(card, section, endpoint + '/telegram');
}

function bindTelegramReview(card, section, endpoint) {
  const panel = section.querySelector('[data-comment-telegram]');
  const part = name => panel.querySelector('[data-telegram-' + name + ']');
  const feedback = part('feedback');
  const command = part('command');
  const ids = part('ids');
  const botToken = part('bot-token');
  const publicChannel = part('public-channel');
  const buttons = Array.from(panel.querySelectorAll('button'));
  let loaded = false;
  let busy = false;
  panel.hidden = false;
  section.classList.add('has-telegram');

  function render(view) {
    part('bot-form').hidden = !view.canConfigureBot;
    part('remove-bot').hidden = !view.botUsername;
    part('channel-settings').hidden = !(view.sharedBot || (view.botUsername && view.canConfigureBot));
    if (view.botUsername) {
      part('bot-state').textContent = '本站 Bot · @' + view.botUsername + (view.canConfigureBot ? '' : ' · 暂不可用');
    } else if (view.sharedBot) {
      part('bot-state').textContent = '本站正在使用平台共享 Bot。';
    } else {
      part('bot-state').textContent = view.canConfigureBot
        ? '保存本站专用的 Bot 令牌后即可绑定频道。'
        : '当前实例暂时无法接入站点 Bot。';
    }
    part('channel').textContent = view.channel ? '已绑定 · ' + (view.channel.title || '私密频道') : '尚未绑定频道。';
    part('generate').textContent = view.channel || view.pairing ? '生成新绑定命令' : '生成绑定命令';
    part('unbind').hidden = !view.channel && !view.pairing;
    part('unbind').textContent = view.channel ? '解除绑定' : '取消绑定';
    part('reviewers').hidden = !view.channel;
    ids.value = view.channel?.reviewerIds.join('\n') ?? '';
    part('pairing').hidden = !view.pairing;
    command.value = view.pairing?.command ?? '';
    if (view.pairing) {
      const expires = new Date(view.pairing.expiresAt).toLocaleTimeString();
      const destination = view.pairing.publicChannel || '私密频道';
      if (view.pairing.publicChannel) publicChannel.value = view.pairing.publicChannel;
      part('instruction').textContent = view.pairing.error || (view.pairing.confirm
        ? '请在频道点击「确认绑定」，然后刷新状态。'
        : '将 Bot 加为 ' + destination + ' 的管理员并开启发帖权限，然后在该频道发出这条命令。有效时间至 ' + expires + '。');
    }
    part('delivery').hidden = !view.failedDeliveries;
    part('failed').textContent = view.failedDeliveries ? view.failedDeliveries + ' 项通知发送或更新失败。' : '';
  }

  async function update(suffix = '', options, success = '') {
    if (busy) return;
    busy = true;
    for (const button of buttons) button.disabled = true;
    botToken.disabled = true;
    message(feedback, '正在处理…');
    try {
      const { payload } = await api(endpoint + suffix, options);
      render(payload);
      loaded = true;
      message(feedback, success);
      return true;
    } catch (error) {
      message(feedback, error.message, true);
    } finally {
      busy = false;
      for (const button of buttons) button.disabled = false;
      botToken.disabled = false;
    }
  }

  part('bot-form').addEventListener('submit', async event => {
    event.preventDefault();
    const token = botToken.value.trim();
    if (await update('/bot', { method: 'PUT', data: { token } }, '已保存本站 Bot。')) {
      botToken.value = '';
    }
  });
  part('remove-bot').addEventListener('click', () => {
    if (window.confirm('移除本站 Bot 会解除频道绑定。确定移除？')) {
      update('/bot', { method: 'DELETE' }, '已移除本站 Bot。');
    }
  });
  part('generate').addEventListener('click', () => {
    const channel = publicChannel.value.trim();
    update('/pair', { method: 'POST', data: channel ? { publicChannel: channel } : undefined });
  });
  part('refresh').addEventListener('click', () => update());
  part('copy').addEventListener('click', () => copySecret(command, feedback, part('copy')));
  part('reviewers').addEventListener('submit', event => {
    event.preventDefault();
    const reviewerIds = ids.value.split(/[\s,，]+/).filter(Boolean);
    update('/reviewers', { method: 'PUT', data: { reviewerIds } }, '已保存审核人。');
  });
  part('retry').addEventListener('click', () => update('/retry', { method: 'POST' }, '已重新加入投递队列。'));
  part('unbind').addEventListener('click', () => {
    if (window.confirm('确定取消当前 Telegram 绑定？频道中的旧审核按钮将失效。')) {
      update('', { method: 'DELETE' }, '已清除绑定。');
    }
  });
  card.addEventListener('site:tab', event => {
    if (event.detail.tab === 'comments' && !loaded) update();
  });
  if (card.dataset.activeTab === 'comments') update();
}

walletButton.addEventListener('click', async () => {
  setLoginBusy(true, walletButton, '正在连接钱包…');
  try {
    const session = await getWalletSession(walletMessage);
    message(walletMessage, `签名已验证，正在进入 ${serviceName()}…`);
    const { payload: entries } = await api('/api/v1/sites', { authorization: 'Bearer ' + session.token });
    token = session.token;
    walletAddress = session.address;
    enterSettings(entries, false);
    if (consolePage() === 'activate') activationCode.focus();
    message(walletMessage, '');
  } catch (error) {
    message(walletMessage, error.message, true);
  } finally {
    setLoginBusy(false, walletButton, '连接钱包并签名');
  }
});

adminLoginForm.addEventListener('submit', async event => {
  event.preventDefault();
  if (adminSignInButton.disabled || loginPanel.hidden || adminLoginForm.hidden) return;
  const username = adminUsernameInput.value.trim();
  const password = adminPasswordInput.value;
  if (!username || !password) {
    message(adminLoginMessage, '请输入管理员账号与密码。', true);
    (username ? adminPasswordInput : adminUsernameInput).focus();
    return;
  }
  setLoginBusy(true, adminSignInButton, '正在验证登录…');
  message(adminLoginMessage, '');
  try {
    const { payload: loginData } = await api('/api/v1/admin/login', {
      method: 'POST',
      authorization: '',
      cookies: true,
      sessionRef: '',
      data: { username, password },
    });
    const session = loginData?.session;
    if (!session?.ref) throw new Error('登录状态无效，请重试。');
    const { payload: entries, isAdmin } = await api('/api/v1/sites', {
      authorization: '',
      cookies: true,
      sessionRef: session.ref,
    });
    adminUser = session.username;
    adminRef = session.ref;
    adminLoginForm.reset();
    showAdminPassword(false);
    enterSettings(entries, isAdmin);
  } catch (error) {
    message(adminLoginMessage, error.message, true);
  } finally {
    setLoginBusy(false, adminSignInButton, '登录管理后台');
  }
});

const adminTabs = bindTabGroup({
  container: byId('admin-panel'),
  tabAttr: 'data-admin-tab',
  panelAttr: 'data-admin-panel',
  defaultTab: 'overview',
  onSelect(next, options) {
    if (options.user && location.pathname === '/admin') {
      const params = new URLSearchParams(location.search);
      if (next === 'overview') params.delete('tab');
      else params.set('tab', next);
      const query = params.toString();
      history.replaceState(history.state, '', location.pathname + (query ? '?' + query : ''));
    }
    if (next === 'activation') adminActivation.load();
    if (next === 'brand') brandEditor.load();
    if (next === 'social') socialEditor.load();
  },
});

const activationSource = byId('activation-source');
const activationSlug = byId('activation-slug');
const activationCodeError = byId('activation-code-error');
const activationSourceError = byId('activation-source-error');
const activationSlugError = byId('activation-slug-error');
const activationUrlPreview = byId('activation-url-preview');
const activationReadyBadge = byId('activate-ready-badge');
const activationChecklist = byId('activation-checklist');
const activationAccountSummary = byId('activation-account-summary');
const activationAccountIdEl = byId('activation-account-id');
const copyActivationAccountIdBtn = byId('copy-activation-account-id');
const activationEligibilityBadge = byId('activation-eligibility-badge');
const activationUsedSitesEl = byId('activation-used-sites');
const activationRemainingSitesEl = byId('activation-remaining-sites');
const activationSiteLimitEl = byId('activation-site-limit');
const activationEligibilityNote = byId('activation-eligibility-note');
const legacyCodeToggleRow = byId('legacy-code-toggle-row');
const useLegacyCode = byId('use-legacy-code');
const updateSlugCounter = bindCharCounter(activationSlug, byId('activation-slug-counter'), 40);

function needsActivationCode() {
  if (sessionIsAdmin) return false;
  if (useLegacyCode?.checked) return true;
  if (!activationAccount?.activation) return true;
  return !activationAccount.activation.canRegister;
}

function syncActivationCodeMode() {
  const summaryEl = activationAccountSummary;
  const codeField = byId('activation-code-field');
  if (sessionIsAdmin) {
    if (summaryEl) summaryEl.hidden = true;
    if (legacyCodeToggleRow) legacyCodeToggleRow.hidden = true;
    if (codeField) codeField.hidden = true;
    activationCode.required = false;
    return;
  }
  if (summaryEl) summaryEl.hidden = false;
  const canSelfService = Boolean(activationAccount?.activation?.canRegister);
  if (legacyCodeToggleRow) legacyCodeToggleRow.hidden = !canSelfService;
  const showCode = needsActivationCode();
  if (codeField) codeField.hidden = !showCode;
  activationCode.required = showCode;
  if (!showCode) setFieldError(activationCode, activationCodeError, '');
  syncActivationPreview();
}

function renderActivationAccountSummary() {
  if (!activationAccountSummary) return;
  if (!activationAccount) {
    activationAccountIdEl.textContent = '—';
    activationEligibilityBadge.textContent = '正在检查…';
    activationEligibilityBadge.dataset.state = '';
    activationUsedSitesEl.textContent = '0';
    activationRemainingSitesEl.textContent = '0';
    activationSiteLimitEl.textContent = '0';
    activationEligibilityNote.hidden = true;
    syncActivationCodeMode();
    return;
  }
  activationAccountIdEl.textContent = activationAccount.accountId || '—';
  const act = activationAccount.activation;
  if (act) {
    activationUsedSitesEl.textContent = String(act.usedSites ?? 0);
    activationRemainingSitesEl.textContent = String(act.remainingSites ?? 0);
    activationSiteLimitEl.textContent = String(act.siteLimit ?? 0);
    if (act.canRegister) {
      activationEligibilityBadge.textContent = '自助开通可用';
      activationEligibilityBadge.dataset.state = 'ready';
      activationEligibilityNote.hidden = true;
      activationEligibilityNote.textContent = '';
    } else {
      activationEligibilityBadge.textContent = act.eligible
        ? (act.reason === 'site_quota_exceeded' ? '名额已满' : '自助已暂停')
        : '未获试点资格';
      activationEligibilityBadge.dataset.state = 'degraded';
      activationEligibilityNote.hidden = false;
      activationEligibilityNote.textContent = activationReasonText(act.reason);
    }
  }
  syncActivationCodeMode();
}

async function loadActivationAccount({ force = false } = {}) {
  if (sessionIsAdmin || !hasAccount()) return;
  if (activationAccount && !force) {
    renderActivationAccountSummary();
    return;
  }
  const seq = ++activationAccountSeq;
  const activeSession = sessionIdentity();
  renderActivationAccountSummary();
  try {
    const { payload } = await api('/api/v1/account');
    if (seq !== activationAccountSeq || activeSession !== sessionIdentity()) return;
    activationAccount = payload;
    renderActivationAccountSummary();
  } catch (error) {
    if (seq !== activationAccountSeq || activeSession !== sessionIdentity()) return;
    activationEligibilityBadge.textContent = '读取失败';
    activationEligibilityBadge.dataset.state = 'error';
    activationEligibilityNote.hidden = false;
    activationEligibilityNote.textContent = error.message || '无法读取账号开通资格，可使用旧版开通码或刷新重试。';
    syncActivationCodeMode();
  }
}

copyActivationAccountIdBtn?.addEventListener('click', () => {
  if (!activationAccount?.accountId) return;
  copySecret({ value: activationAccount.accountId }, activationMessage, copyActivationAccountIdBtn);
});
useLegacyCode?.addEventListener('change', () => {
  syncActivationCodeMode();
});

function validateActivationCode() {
  if (!needsActivationCode()) return setFieldError(activationCode, activationCodeError, '');
  const code = activationCode.value.trim();
  return setFieldError(activationCode, activationCodeError, code ? '' : '请输入管理员签发的开通码。');
}

function validateActivationSource() {
  return setFieldError(activationSource, activationSourceError, validateSourceValue(activationSource.value));
}

function validateActivationSlug() {
  return setFieldError(activationSlug, activationSlugError, validateSlugValue(activationSlug.value));
}

function syncActivationPreview() {
  if (!activationUrlPreview || !activationChecklist) return;
  const slugVal = activationSlug.value.trim().toLowerCase();
  const sourceVal = activationSource.value.trim();
  const codeVal = activationCode.value.trim();
  const hostSuffix = location.host ? '.' + location.host : '.localhost';
  activationUrlPreview.textContent = `${location.protocol}//${slugVal || 'my-site'}${hostSuffix}`;

  const showCode = needsActivationCode();
  const codeValid = !showCode || Boolean(codeVal);
  const sourceValid = !validateSourceValue(sourceVal);
  const slugValid = !validateSlugValue(slugVal);

  const states = {
    code: { show: showCode, ok: codeValid, text: codeVal ? '已填写' : '待填写' },
    source: { show: true, ok: sourceValid, text: sourceVal || '待填写' },
    slug: { show: true, ok: slugValid, text: slugVal || '待填写' },
  };
  for (const li of activationChecklist.querySelectorAll('li[data-check]')) {
    const item = states[li.dataset.check];
    if (!item) continue;
    li.hidden = !item.show;
    li.dataset.valid = item.ok ? 'true' : 'false';
    li.querySelector('[data-check-value]').textContent = item.text;
  }
  if (activationReadyBadge) {
    const ready = codeValid && sourceValid && slugValid;
    activationReadyBadge.hidden = false;
    activationReadyBadge.textContent = ready ? '可登记' : '待完善';
    activationReadyBadge.dataset.state = ready ? 'ready' : '';
  }
}

activationCode.addEventListener('input', () => {
  if (activationCodeError.textContent) validateActivationCode();
  syncActivationPreview();
});
activationCode.addEventListener('blur', () => {
  validateActivationCode();
  syncActivationPreview();
});
activationSource.addEventListener('input', () => {
  if (activationSourceError.textContent) validateActivationSource();
  syncActivationPreview();
});
activationSource.addEventListener('blur', () => {
  validateActivationSource();
  syncActivationPreview();
});
activationSlug.addEventListener('input', () => {
  if (activationSlugError.textContent) validateActivationSlug();
  syncActivationPreview();
});
activationSlug.addEventListener('blur', () => {
  validateActivationSlug();
  syncActivationPreview();
});

activate.addEventListener('submit', async event => {
  event.preventDefault();
  if (!hasAccount()) return;
  const codeOk = validateActivationCode();
  const sourceOk = validateActivationSource();
  const slugOk = validateActivationSlug();
  if (!codeOk || !sourceOk || !slugOk) {
    (!codeOk ? activationCode : !sourceOk ? activationSource : activationSlug).focus();
    message(activationMessage, '请先修正标红字段。', true);
    return;
  }
  const signingSession = sessionIdentity();
  const adminRegistration = sessionIsAdmin;
  const source = activationSource.value.trim();
  const slug = activationSlug.value.trim().toLowerCase();
  const data = { slug, source };
  const controls = [...activate.elements];
  const submitBtn = byId('activate-submit');
  controls.forEach(control => { control.disabled = true; });
  if (submitBtn) submitBtn.textContent = '登记中…';
  message(activationMessage, '正在登记站点…');
  try {
    if (!adminRegistration) {
      const useCode = needsActivationCode();
      const code = useCode ? activationCode.value.trim() : '';
      if (!activationAttempt || activationAttempt.code !== code) {
        activationAttempt = { code, siteToken: newSiteToken() };
      }
      if (useCode) data.activationCode = code;
      data.token = activationAttempt.siteToken;
    }
    const { payload: site } = await api('/api/v1/sites', { method: 'POST', data });
    if (sessionIdentity() !== signingSession) return;
    activationAttempt = undefined;
    activationAccount = null;
    if (useLegacyCode) useLegacyCode.checked = false;
    activate.reset();
    setFieldError(activationCode, activationCodeError, '');
    setFieldError(activationSource, activationSourceError, '');
    setFieldError(activationSlug, activationSlugError, '');
    updateSlugCounter();
    syncActivationPreview();
    byId('site-filter').value = '';
    byId('site-status-filter').value = '';
    history.replaceState(null, '', siteHref(site.slug));
    enterSettings([...siteEntries.filter(entry => entry.slug !== site.slug), site], adminRegistration, data.token);
    if (!adminRegistration) sites.querySelector('[data-site-token-value]')?.focus();
    message(activationMessage, '');
  } catch (error) {
    const messages = {
      invalid_slug: '请按提示填写站点标识。',
      invalid_source: '请填写有效的 ENS 名称或原生 IPNS 名称。',
      invalid_activation: '开通码无效或已过期，请核对你收到的开通码。',
      slug_reserved: '这个站点标识是系统保留词，请换一个再登记。',
      slug_taken: '这个站点标识已被使用，请换一个再登记。',
      activation_used: '这个开通码已使用。可以用登记时的账号进入站点设置。',
      self_service_disabled: '自助开通已暂停，可使用有效旧码或联系管理员。',
      activation_not_eligible: '当前账号尚未获得自助开通资格，请将账号编号提供给管理员或使用有效旧码。',
      site_quota_exceeded: '当前账号的站点名额已用完。',
      site_token_storage_unavailable: '站点令牌存储服务暂不可用，请稍后再试。',
      token_taken: '生成的令牌发生冲突，请再次登记。',
    };
    if (error.code === 'token_taken') activationAttempt = undefined;
    const fallback = error.status === 401
      ? '登录已过期，请退出后重新进入。'
      : '登记暂时未完成，请保持页面打开，用相同的资料重试。';
    message(activationMessage, messages[error.code] ?? fallback, true);
  } finally {
    controls.forEach(control => { control.disabled = false; });
    if (submitBtn) submitBtn.textContent = '登记站点';
  }
});

claimSite.addEventListener('submit', async event => {
  event.preventDefault();
  if (!hasAccount() || sessionIsAdmin) return;
  const field = byId('claim-token');
  const siteToken = field.value.trim();
  if (!siteToken) {
    message(claimMessage, '请输入站点令牌。', true);
    return;
  }
  const submit = claimSite.querySelector('button');
  submit.disabled = field.disabled = true;
  message(claimMessage, '正在关联站点…');
  try {
    const { payload: site } = await api('/api/v1/sites/claim', { method: 'POST', data: { token: siteToken } });
    siteEntries = [...siteEntries.filter(entry => entry.slug !== site.slug), site];
    claimSite.reset();
    showPage();
    message(claimMessage, `已关联站点 ${site.slug}。可在站点列表中打开。`);
  } catch (error) {
    const errors = {
      invalid_site_token: '站点令牌无效，请使用登记该站点时取得的令牌。',
      social_already_bound: '这个站点已授权给另一位使用同种登录方式的账号。',
    };
    message(claimMessage, errors[error.code] ?? error.message, true);
  } finally {
    submit.disabled = field.disabled = false;
  }
});

issueCode.addEventListener('click', async () => {
  issueCode.disabled = true;
  message(issueMessage, '正在生成开通码…');
  try {
    const { payload } = await api('/api/v1/sites/activation-codes', { method: 'POST' });
    if (!sessionIdentity() || operator.hidden) return;
    const expiry = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(payload.expiresAt));
    document.getElementById('activation-expiry').textContent = `请在 ${expiry} 前使用。`;
    issuedActivationCode.value = payload.code;
    issueResult.hidden = false;
    message(issueMessage, '已生成。');
  } catch (error) {
    message(issueMessage, error.code === 'activation_code_issuance_disabled'
      ? '已关闭旧版开通码签发，请在「开通与额度」中调整。'
      : error.message, true);
  } finally {
    issueCode.disabled = false;
  }
});

document.getElementById('copy-activation-code').addEventListener('click', event => {
  copySecret(issuedActivationCode, issueMessage, event.currentTarget);
});

function clearSession() {
  token = walletAddress = socialProvider = socialRef = adminUser = adminRef = '';
  sessionIsAdmin = false;
  siteEntries = [];
  activationAttempt = undefined;
  activationAccount = null;
  ++activationAccountSeq;
  if (useLegacyCode) useLegacyCode.checked = false;
  activate.reset();
  setFieldError(activationCode, activationCodeError, '');
  setFieldError(activationSource, activationSourceError, '');
  setFieldError(activationSlug, activationSlugError, '');
  updateSlugCounter();
  syncActivationPreview();
  claimSite.reset();
  adminLoginForm.reset();
  showAdminPassword(false);
  adminActivation.reset();
  brandEditor.reset();
  socialEditor.reset();
  commentsPage.reset();
  accountMethods.reset();
  for (const id of ['sites', 'site-list', 'recent-snapshots']) byId(id).replaceChildren();
  byId('site-filter').value = '';
  byId('site-status-filter').value = '';
  issuedActivationCode.value = '';
  issueResult.hidden = true;
  for (const feedback of [walletMessage, adminLoginMessage, activationMessage, siteListMessage, issueMessage, socialMessage, claimMessage, sessionMessage]) {
    message(feedback, '');
  }
  showPage();
}

async function signOutSession() {
  if (socialProvider || adminRef) {
    signOut.disabled = true;
    try {
      await api('/api/v1/auth/logout', { method: 'POST', authorization: '', cookies: true });
    } catch (error) {
      if (socialProvider || adminRef) message(sessionMessage, '退出尚未完成，请重试。', true);
      return;
    } finally {
      signOut.disabled = false;
    }
  }
  clearSession();
  (consolePage() === 'admin' ? adminUsernameInput : walletButton).focus();
}
signOut.addEventListener('click', signOutSession);

document.addEventListener('click', event => {
  const link = event.target.closest?.('a[data-console-link]');
  if (!link || !sessionIdentity() || event.button || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
  const target = new URL(link.href);
  if (target.pathname === '/activate' && !hasAccount()) return;
  event.preventDefault();
  if (target.href !== location.href) history.pushState(null, '', target.href);
  showPage(true);
});
window.addEventListener('popstate', () => showPage());
window.ethereum?.on?.('accountsChanged', accounts => {
  const address = accounts[0]?.toLowerCase();
  // An empty account list can mean the wallet is locked.
  if (walletAddress && address && address !== walletAddress) {
    clearSession();
    message(walletMessage, '钱包账户已切换，请重新签名。');
  }
});

async function refreshAuthOptions(walletReturn = false) {
  const { payload: options } = await api('/api/v1/auth/session', { authorization: '', cookies: true, sessionRef: '', walletReturn });
  enabledSocial = new Set(options.providers);
  adminConfigured = options.adminConfigured !== false;
  updateSocialButtons();
  accountMethods.render();
  return options;
}

async function restoreSession() {
  const current = new URL(location.href);
  const loginStatus = current.searchParams.get('socialLogin');
  const walletReturn = current.pathname === '/console/access' && Boolean(loginStatus && loginStatus !== 'account_linked');
  if (loginStatus) {
    if (current.pathname === '/console/access') accountMethods.showResult(loginStatus);
    if (loginStatus !== 'account_linked') {
      message(socialMessage, accountResult(loginStatus), loginStatus !== 'cancelled');
    }
    current.searchParams.delete('socialLogin');
    history.replaceState(history.state, '', current.pathname + current.search + current.hash);
  }
  let options;
  try {
    options = await refreshAuthOptions(walletReturn);
  } catch {
    message(sessionMessage, '暂时无法读取登录状态，请刷新重试。', true);
    return;
  }
  if (sessionIdentity()) return;
  if (options.walletReturn?.token) {
    try {
      const returned = options.walletReturn;
      const connected = window.ethereum?.request
        ? await window.ethereum.request({ method: 'eth_accounts' }).catch(() => [])
        : [];
      if (connected[0] && connected[0].toLowerCase() !== returned.address) {
        message(walletMessage, '钱包账户已切换，请重新签名。', true);
        return;
      }
      const { payload: entries } = await api('/api/v1/sites', { authorization: 'Bearer ' + returned.token });
      if (sessionIdentity()) return;
      token = returned.token;
      walletAddress = returned.address;
      enterSettings(entries, false);
      return;
    } catch (error) {
      if (!sessionIdentity()) message(walletMessage, error.message, true);
      return;
    }
  }
  const adminSess = options.adminSession;
  const socialSess = options.session;
  const onAdmin = consolePage() === 'admin';
  if (onAdmin && adminSess?.ref) {
    try {
      const { payload: entries, isAdmin } = await api('/api/v1/sites', { authorization: '', cookies: true, sessionRef: adminSess.ref });
      adminUser = adminSess.username;
      adminRef = adminSess.ref;
      enterSettings(entries, isAdmin);
    } catch (error) {
      if (!sessionIdentity()) message(adminLoginMessage, error.message, true);
    }
    return;
  }
  if (!onAdmin && socialSess?.ref && Object.hasOwn(socialNames, socialSess.provider)) {
    try {
      const { payload: entries } = await api('/api/v1/sites', { authorization: '', cookies: true, sessionRef: socialSess.ref });
      socialProvider = socialSess.provider;
      socialRef = socialSess.ref;
      enterSettings(entries, false);
    } catch (error) {
      if (!sessionIdentity()) message(socialMessage, error.message, true);
    }
    return;
  }
  if (!onAdmin && adminSess?.ref) {
    try {
      const { payload: entries, isAdmin } = await api('/api/v1/sites', { authorization: '', cookies: true, sessionRef: adminSess.ref });
      adminUser = adminSess.username;
      adminRef = adminSess.ref;
      enterSettings(entries, isAdmin);
    } catch {}
  } else if (onAdmin && socialSess?.ref && Object.hasOwn(socialNames, socialSess.provider)) {
    try {
      const { payload: entries } = await api('/api/v1/sites', { authorization: '', cookies: true, sessionRef: socialSess.ref });
      socialProvider = socialSess.provider;
      socialRef = socialSess.ref;
      enterSettings(entries, false);
    } catch {}
  }
}

restoreSession().finally(() => {
  restoringSession = false;
  byId('session-loading').hidden = true;
  showPage(Boolean(sessionIdentity()));
});
