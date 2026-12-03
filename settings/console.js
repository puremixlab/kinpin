import { showSiteLink, showStatus, showTime, siteDisplayName } from './site.js';

export function siteHref(slug) {
  return '/console/sites?site=' + encodeURIComponent(slug);
}

const attentionOrder = { error: 0, degraded: 1, syncing: 2, pending: 3 };

function alertDetail(site) {
  if (site.lastError) return site.lastError;
  if (site.status === 'degraded') return '同步未通过，仍由旧版快照提供访问';
  if (site.status === 'syncing') return '正在核验发布内容与数据块';
  if (site.status === 'error') return '首次固定未完成，请检查源节点状态';
  return '等待首个完整快照核验';
}

export function renderOverview(entries) {
  document.getElementById('site-count').textContent = entries.length;
  document.getElementById('verified-count').textContent = entries.filter(site => site.current).length;
  document.getElementById('snapshot-count').textContent = entries.reduce((total, site) => total + site.snapshots.length, 0);

  const alerts = entries
    .filter(site => Object.hasOwn(attentionOrder, site.status))
    .sort((a, b) => attentionOrder[a.status] - attentionOrder[b.status] || a.slug.localeCompare(b.slug));
  const alertsPanel = document.getElementById('overview-alerts');
  if (alertsPanel) {
    alertsPanel.hidden = alerts.length === 0;
    document.getElementById('overview-alert-list').replaceChildren(...alerts.slice(0, 5).map(site => {
      const item = document.createElement('li');
      const badge = document.createElement('span');
      badge.className = 'status';
      showStatus(badge, site.status);
      const main = document.createElement('div');
      main.className = 'overview-alert-main';
      const link = document.createElement('a');
      link.className = 'overview-alert-site';
      link.href = siteHref(site.slug);
      link.dataset.consoleLink = '';
      link.textContent = siteDisplayName(site);
      const detail = document.createElement('p');
      detail.className = 'overview-alert-detail';
      detail.textContent = alertDetail(site);
      detail.title = detail.textContent;
      main.append(link, detail);
      const action = document.createElement('a');
      action.className = 'overview-alert-action';
      action.href = siteHref(site.slug);
      action.dataset.consoleLink = '';
      action.textContent = '查看详情 →';
      item.append(badge, main, action);
      return item;
    }));
  }

  const recent = entries.flatMap(site => site.snapshots.map(snapshot => ({ site, snapshot })))
    .sort((a, b) => Date.parse(b.snapshot.verifiedAt) - Date.parse(a.snapshot.verifiedAt))
    .slice(0, 6);
  document.getElementById('recent-table').hidden = !recent.length;
  document.getElementById('recent-empty').hidden = recent.length > 0;
  document.getElementById('recent-snapshots').replaceChildren(...recent.map(({ site, snapshot }) => {
    const row = document.createElement('tr');
    const name = document.createElement('th');
    name.scope = 'row';
    const link = document.createElement('a');
    link.href = siteHref(site.slug);
    link.dataset.consoleLink = '';
    link.textContent = siteDisplayName(site);
    name.append(link);
    const version = document.createElement('td');
    version.dataset.label = '内容版本';
    const cid = document.createElement('code');
    cid.textContent = snapshot.cid;
    cid.title = snapshot.path;
    version.append(cid);
    const checked = document.createElement('td');
    checked.dataset.label = '核验时间';
    const time = document.createElement('time');
    showTime(time, snapshot.verifiedAt);
    checked.append(time);
    row.append(name, version, checked);
    return row;
  }));
}

export function renderDirectory(entries) {
  const search = document.getElementById('site-filter').value.trim().toLowerCase();
  const status = document.getElementById('site-status-filter').value;
  const order = document.getElementById('site-sort').value;
  const matched = entries.filter(site => (!status || site.status === status) &&
    (site.slug.includes(search) || site.source.toLowerCase().includes(search) || siteDisplayName(site).toLowerCase().includes(search)));
  if (order === 'checked') {
    matched.sort((a, b) => (Date.parse(b.lastChecked) || 0) - (Date.parse(a.lastChecked) || 0));
  } else {
    matched.sort((a, b) => siteDisplayName(a).localeCompare(siteDisplayName(b)) || a.slug.localeCompare(b.slug));
  }

  const template = document.getElementById('site-row-template');
  const table = document.getElementById('site-table');
  const empty = document.getElementById('empty-workspace');
  table.hidden = !matched.length;
  empty.hidden = matched.length > 0;
  document.getElementById('empty-title').textContent = entries.length ? '没有匹配的站点' : '还没有站点';
  document.getElementById('empty-text').textContent = entries.length
    ? '试试其他关键词或切换托管状态。'
    : '登记一个已发布的 ENS 或 IPNS 名称，开始跟踪更新。';
  document.getElementById('empty-activate').hidden = entries.length > 0;
  document.getElementById('site-list-message').textContent = `${matched.length} 个站点`;
  document.getElementById('site-list').replaceChildren(...matched.map(site => {
    const row = template.content.firstElementChild.cloneNode(true);
    const part = name => row.querySelector('[data-row-' + name + ']');
    part('site').href = siteHref(site.slug);
    part('site').textContent = siteDisplayName(site);
    const source = part('source');
    source.textContent = site.source;
    source.title = site.source;
    showStatus(part('status'), site.status);
    const url = part('url');
    showSiteLink(url, site);
    url.hidden = !site.current;
    part('pending').hidden = Boolean(site.current);
    const check = part('check');
    if (site.lastChecked) showTime(check, site.lastChecked);
    else check.textContent = '尚未检查';
    return row;
  }));
}
