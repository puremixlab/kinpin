import { renderSite, socialNames } from './site.js';
import { renderDirectory, renderOverview, siteHref } from './console.js';
import { applyBrand, setupBrandEditor } from './brand.js';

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
const signIn = byId('sign-in');
const signOut = byId('sign-out');
const key = byId('key');
const loginMessage = byId('login-message');
const loginPanel = byId('login-panel');
const loginTitle = byId('login-title');
const loginMethods = byId('login-methods');
const defaultKeyHelp = byId('key-help').textContent;
const methodButtons = [...loginMethods.querySelectorAll('button')];
const walletLogin = byId('wallet-login');
const walletButton = byId('wallet-sign-in');
const walletMessage = byId('wallet-message');
const tokenButton = byId('token-sign-in');
const revealKey = byId('reveal-key');
const socialButtons = [...document.querySelectorAll('[data-social-provider]')];
const socialHelp = byId('social-login-help');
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
const issuedSiteToken = byId('issued-site-token');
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
let enabledSocial = new Set();
let activationAttempt;
let issuedTokenSlug = '';
let walletAddress = '';
let siteEntries = [];
let sessionIsAdmin = false;

const serviceName = () => document.body.dataset.serviceName || 'Kinpin';
const brandEditor = setupBrandEditor({ api, message, onSave: brand => {
  applyBrand(brand);
  showPage();
} });

const pageCopy = {
  activateSignIn: ['开通站点', '登录后填写开通码和发布来源。'],
  activate: ['登记站点', ''],
  adminActivate: ['登记站点', ''],
  signIn: ['', '管理已固定站点与历史快照。'],
  adminSignIn: ['超级管理员登录', '使用部署时配置的管理员令牌进入。'],
  detail: ['站点详情', ''],
  overview: ['概览', ''],
  directory: ['站点', ''],
  access: ['访问与开通', ''],
  admin: ['超级管理员', ''],
};

const sessionIdentity = () => token || socialRef;
const hasAccount = () => sessionIsAdmin || Boolean(walletAddress || socialProvider);

async function api(path, {
  method = 'GET', data, authorization = token ? `Bearer ${token}` : '', cookies = !authorization && Boolean(socialProvider),
  sessionRef = cookies ? socialRef : '',
} = {}) {
  const requestSession = sessionIdentity();
  const headers = { Accept: 'application/json' };
  if (authorization) headers.Authorization = authorization;
  if (sessionRef) headers['X-Kinpin-Session'] = sessionRef;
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
    if (cookies && response.status === 401 && socialRef && requestSession === socialRef) {
      clearSession();
      message(socialMessage, '社交登录已到期，请重新登录。', true);
    }
    const messages = {
      401: cookies ? '登录已到期，请重新登录。' : '令牌无效或已撤销。',
      403: cookies ? '当前账号没有操作权限。' : '当前令牌没有操作权限。',
      404: '当前登录无法管理这个站点。',
      409: '这个 ENS 名称已经在另一个托管站点开启了公共网关。',
    };
    const error = new Error(messages[response.status] ?? '服务暂时无法处理请求，请稍后重试。');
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

function showTokenValue(visible) {
  key.type = visible ? 'text' : 'password';
  revealKey.textContent = visible ? '隐藏令牌' : '显示令牌';
}

function showLoginMethod(method) {
  const useToken = method === 'token';
  walletLogin.hidden = useToken;
  signIn.hidden = !useToken;
  for (const button of methodButtons) {
    button.setAttribute('aria-pressed', String(button.dataset.loginMethod === method));
  }
  if (useToken) {
    message(walletMessage, '');
  } else {
    signIn.reset();
    showTokenValue(false);
    message(loginMessage, '');
  }
}

function setLoginBusy(busy, button, label) {
  for (const control of [...methodButtons, walletButton, key, revealKey, tokenButton]) control.disabled = busy;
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

for (const button of methodButtons) {
  button.addEventListener('click', () => showLoginMethod(button.dataset.loginMethod));
}
revealKey.addEventListener('click', () => showTokenValue(key.type === 'password'));
key.addEventListener('input', () => message(loginMessage, ''));

function consolePage() {
  switch (location.pathname) {
    case '/activate': return 'activate';
    case '/admin': return 'admin';
    case '/console/sites':
    case '/settings': return 'directory';
    case '/console/access': return 'access';
    default: return 'overview';
  }
}

function showPage(focus = false) {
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
  document.title = view === 'signIn' ? title : (site?.slug ?? title) + ' · ' + serviceName();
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
  byId('view-toolbar').hidden = !signedIn || destination === 'access' || adminPage;
  refreshSites.hidden = Boolean(site);
  for (const link of document.querySelectorAll('[data-view]')) {
    if (link.dataset.view === destination) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }

  loginPanel.hidden = !showLogin;
  loginMethods.hidden = registration || adminSignIn;
  updateSocialButtons();
  byId('admin-login-link').hidden = registration || adminPage;
  byId('key-label').textContent = adminSignIn ? '管理员令牌' : '访问令牌';
  byId('key-help').textContent = adminSignIn ? '输入部署时配置的管理员令牌。' : defaultKeyHelp;
  tokenButton.firstElementChild.textContent = adminSignIn ? '进入管理后台' : '进入工作台';
  if (adminSignIn) showLoginMethod('token');
  else if (showLogin && registration) showLoginMethod('wallet');
  byId('page-heading').hidden = showLogin;
  byId('access-panel').hidden = !canRegister;
  activate.hidden = !canRegister;
  byId('activation-code-field').hidden = sessionIsAdmin;
  activationCode.required = !sessionIsAdmin;
  const identity = walletAddress || (socialProvider ? socialNames[socialProvider] + ' 账号'
    : sessionIsAdmin ? '管理员令牌' : '站点令牌');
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
  byId('account-panel').hidden = !signedIn || destination !== 'access';
  byId('account-identity').textContent = signedIn ? identity : '';
  byId('social-claim-panel').hidden = !socialProvider;
  byId('quick-account-label').textContent = socialProvider ? '关联已有站点' : '访问与开通';
  byId('quick-account-hint').textContent = socialProvider ? '用站点令牌关联到当前账号' : '账户与客户开通码';
  byId('admin-navigation').hidden = !sessionIsAdmin;
  byId('manage-activation-link').hidden = !sessionIsAdmin;
  byId('admin-panel').hidden = !manage;
  byId('admin-required').hidden = !adminPage || !signedIn || sessionIsAdmin;
  operator.hidden = !manage;
  if (manage) {
    byId('admin-site-count').textContent = siteEntries.length;
    byId('admin-ready-count').textContent = siteEntries.filter(site => site.current).length;
    brandEditor.load();
  }
  byId('activation-result').hidden = !site || site.slug !== issuedTokenSlug || !issuedSiteToken.value;

  sites.replaceChildren();
  if (site) {
    const card = renderSite(site, { api, message, getWalletSession, onUpdate: onSiteUpdate, canDisconnectSocial: !socialProvider });
    bindComments(card, site);
    sites.append(card);
  } else if (signedIn && destination === 'overview') {
    renderOverview(siteEntries);
  } else if (signedIn && destination === 'directory') {
    renderDirectory(siteEntries);
  }
  message(workspaceMessage, signedIn && !site && destination === 'directory' && slug ? '当前账户无法访问这个站点。' : '');
  if (focus) activeHeading.focus();
}

function onSiteUpdate(site) {
  const index = siteEntries.findIndex(entry => entry.slug === site.slug);
  if (index >= 0) siteEntries[index] = site;
}

function enterSettings(entries, isAdmin) {
  siteEntries = entries;
  sessionIsAdmin = isAdmin;
  showPage(true);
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

async function getWalletSession(feedback) {
  const provider = window.ethereum;
  if (!provider?.request) {
    throw new Error(`请在已连接钱包扩展的浏览器或 MetaMask 内置浏览器中打开 ${serviceName()}。`);
  }
  try {
    message(feedback, '请在钱包中确认连接。');
    const [address] = await provider.request({ method: 'eth_requestAccounts' });
    if (!address) throw new Error('请选择一个以太坊钱包账户。');
    const chainId = BigInt(await provider.request({ method: 'eth_chainId' })).toString();
    const { payload: challenge } = await api('/api/v1/sites/wallet/challenge', {
      method: 'POST', authorization: '', cookies: false, data: { address, chainId },
    });
    const messageHex = '0x' + Array.from(new TextEncoder().encode(challenge.message),
      byte => byte.toString(16).padStart(2, '0')).join('');
    message(feedback, `请在钱包中确认 ${serviceName()} 登录签名。`);
    const signature = await provider.request({ method: 'personal_sign', params: [messageHex, address] });
    const { payload: session } = await api('/api/v1/sites/wallet/verify', {
      method: 'POST', authorization: '', cookies: false, data: { ticket: challenge.ticket, signature },
    });
    const [current] = await provider.request({ method: 'eth_accounts' });
    if (current?.toLowerCase() !== session.address) throw new Error('钱包账户已切换，请重新登录。');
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
    action.addEventListener('click', () => review(comment.id, shouldApprove ? 'approved' : 'hidden'));
    row.append(title, article, text, action);
    if (comment.status === 'pending') {
      const hide = document.createElement('button');
      hide.type = 'button';
      hide.className = 'secondary';
      hide.textContent = '隐藏';
      hide.addEventListener('click', () => review(comment.id, 'hidden'));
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

  async function review(id, status) {
    if (busy) return;
    setBusy(true);
    try {
      await api(endpoint + '/' + encodeURIComponent(id), { method: 'PUT', data: { status } });
      setBusy(false);
      await load();
    } catch (error) {
      message(feedback, error.message, true);
    } finally {
      setBusy(false);
    }
  }

  code.value = '<script defer src="' + window.location.origin + '/comments.js" data-slug="' + site.slug
    + '" data-site="' + site.source + '"></script>';
  showEnabled(Boolean(site.commentsEnabled));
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
  section.addEventListener('toggle', () => {
    if (section.open && checkbox.checked && !list.childElementCount) load();
  });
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

signIn.addEventListener('submit', async event => {
  event.preventDefault();
  if (tokenButton.disabled || loginPanel.hidden || signIn.hidden) return;
  const suppliedToken = key.value.trim();
  const adminSignIn = consolePage() === 'admin';
  if (!suppliedToken) {
    message(loginMessage, '请输入访问令牌。', true);
    key.focus();
    return;
  }
  setLoginBusy(true, tokenButton, '正在验证令牌…');
  message(loginMessage, '');
  try {
    const { payload: entries, isAdmin } = await api('/api/v1/sites', { authorization: 'Bearer ' + suppliedToken });
    if (adminSignIn && !isAdmin) {
      message(loginMessage, '请输入部署时配置的管理员令牌。', true);
      return;
    }
    token = suppliedToken;
    showLoginMethod('wallet');
    enterSettings(entries, isAdmin);
  } catch (error) {
    message(loginMessage, error.message, true);
  } finally {
    setLoginBusy(false, tokenButton, adminSignIn ? '进入管理后台' : '进入工作台');
  }
});

activate.addEventListener('submit', async event => {
  event.preventDefault();
  if (!hasAccount()) return;
  const signingSession = sessionIdentity();
  const adminRegistration = sessionIsAdmin;
  const source = byId('activation-source').value.trim();
  const slug = byId('activation-slug').value.trim().toLowerCase();
  const data = { slug, source };
  const controls = [...activate.elements];
  controls.forEach(control => { control.disabled = true; });
  message(activationMessage, '正在登记站点…');
  try {
    if (!adminRegistration) {
      const code = activationCode.value.trim();
      if (activationAttempt?.code !== code) activationAttempt = { code, siteToken: newSiteToken() };
      data.activationCode = code;
      data.token = activationAttempt.siteToken;
    }
    const { payload: site } = await api('/api/v1/sites', { method: 'POST', data });
    if (sessionIdentity() !== signingSession) return;
    activationAttempt = undefined;
    activate.reset();
    byId('site-filter').value = '';
    byId('site-status-filter').value = '';
    if (!adminRegistration) {
      issuedSiteToken.value = data.token;
      issuedTokenSlug = site.slug;
    }
    history.replaceState(null, '', siteHref(site.slug));
    enterSettings([...siteEntries.filter(entry => entry.slug !== site.slug), site], adminRegistration);
    if (!adminRegistration) issuedSiteToken.focus();
    message(activationMessage, '');
  } catch (error) {
    const messages = {
      invalid_slug: '请按提示填写站点标识。',
      invalid_source: '请填写有效的 ENS 名称或原生 IPNS 名称。',
      invalid_activation: '开通码无效或已过期，请核对你收到的开通码。',
      slug_taken: '这个站点标识已被使用，请换一个再登记。',
      activation_used: '这个开通码已使用。可以用登记时的账号进入站点设置。',
      token_taken: '生成的令牌发生冲突，请再次登记。',
    };
    if (error.code === 'token_taken') activationAttempt = undefined;
    const fallback = error.status === 401
      ? '登录已过期，请退出后重新进入。'
      : '登记暂时未完成，请保持页面打开，用相同的资料重试。';
    message(activationMessage, messages[error.code] ?? fallback, true);
  } finally {
    controls.forEach(control => { control.disabled = false; });
  }
});

claimSite.addEventListener('submit', async event => {
  event.preventDefault();
  if (!socialProvider) return;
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
      social_already_bound: '这个站点已关联同一平台的另一个账号。可以用站点令牌登录，在站点设置里解除原有的关联。',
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
    if (!token || operator.hidden) return;
    const expiry = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(payload.expiresAt));
    document.getElementById('activation-expiry').textContent = `请在 ${expiry} 前使用。`;
    issuedActivationCode.value = payload.code;
    issueResult.hidden = false;
    message(issueMessage, '已生成。');
  } catch (error) {
    message(issueMessage, error.message, true);
  } finally {
    issueCode.disabled = false;
  }
});

document.getElementById('copy-site-token').addEventListener('click', event => {
  copySecret(issuedSiteToken, document.getElementById('token-message'), event.currentTarget);
});
document.getElementById('copy-activation-code').addEventListener('click', event => {
  copySecret(issuedActivationCode, issueMessage, event.currentTarget);
});

function clearSession() {
  token = walletAddress = issuedTokenSlug = socialProvider = socialRef = '';
  sessionIsAdmin = false;
  siteEntries = [];
  activationAttempt = undefined;
  activate.reset();
  claimSite.reset();
  brandEditor.reset();
  for (const id of ['sites', 'site-list', 'recent-snapshots']) byId(id).replaceChildren();
  byId('site-filter').value = '';
  byId('site-status-filter').value = '';
  issuedSiteToken.value = issuedActivationCode.value = '';
  issueResult.hidden = true;
  showLoginMethod('wallet');
  for (const feedback of [walletMessage, activationMessage, siteListMessage, issueMessage, socialMessage, claimMessage, sessionMessage]) {
    message(feedback, '');
  }
  showPage();
}

signOut.addEventListener('click', async () => {
  if (socialProvider) {
    signOut.disabled = true;
    try {
      await api('/api/v1/auth/logout', { method: 'POST' });
    } catch (error) {
      if (socialProvider) message(sessionMessage, '退出尚未完成，请重试。', true);
      return;
    } finally {
      signOut.disabled = false;
    }
  }
  clearSession();
  (consolePage() === 'admin' ? key : walletButton).focus();
});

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
  if (walletAddress && accounts[0]?.toLowerCase() !== walletAddress) {
    clearSession();
    message(walletMessage, '钱包账户已切换，请重新签名。');
  }
});

async function restoreSocialSession() {
  if (consolePage() === 'admin') return;
  const current = new URL(location.href);
  const loginStatus = current.searchParams.get('socialLogin');
  if (loginStatus) {
    const messages = new Map([
      ['cancelled', '已取消社交账号授权。'],
      ['expired', '这次登录请求已失效，请再试一次。'],
      ['busy', '登录请求较多，请稍后重试。'],
    ]);
    message(socialMessage, messages.get(loginStatus) ?? '社交登录未完成，请重试。', loginStatus !== 'cancelled');
    current.searchParams.delete('socialLogin');
    history.replaceState(history.state, '', current.pathname + current.search + current.hash);
  }
  let options;
  try {
    ({ payload: options } = await api('/api/v1/auth/session', { authorization: '', cookies: true }));
  } catch {
    message(socialHelp, '暂时无法获取社交登录状态。', true);
    return;
  }
  enabledSocial = new Set(options.providers);
  socialHelp.textContent = '';
  socialHelp.hidden = true;
  updateSocialButtons();
  const session = options.session;
  if (!session?.ref || !Object.hasOwn(socialNames, session.provider) || sessionIdentity()) return;
  try {
    const { payload: entries } = await api('/api/v1/sites', { authorization: '', cookies: true, sessionRef: session.ref });
    socialProvider = session.provider;
    socialRef = session.ref;
    enterSettings(entries, false);
  } catch (error) {
    if (!sessionIdentity()) message(socialMessage, error.message, true);
  }
}

showPage();
restoreSocialSession();
