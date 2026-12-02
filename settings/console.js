import { showStatus, showTime } from './site.js';

export function siteHref(slug) {
  return '/console/sites?site=' + encodeURIComponent(slug);
}

export function renderOverview(entries) {
  document.getElementById('site-count').textContent = entries.length;
  document.getElementById('verified-count').textContent = entries.filter(site => site.current).length;
  document.getElementById('snapshot-count').textContent = entries.reduce((total, site) => total + site.snapshots.length, 0);
  const recent = entries.flatMap(site => site.snapshots.map(snapshot => ({ slug: site.slug, snapshot })))
    .sort((a, b) => Date.parse(b.snapshot.verifiedAt) - Date.parse(a.snapshot.verifiedAt))
    .slice(0, 6);
  document.getElementById('recent-table').hidden = !recent.length;
  document.getElementById('recent-empty').hidden = recent.length > 0;
  document.getElementById('recent-snapshots').replaceChildren(...recent.map(({ slug, snapshot }) => {
    const row = document.createElement('tr');
    const name = document.createElement('th');
    name.scope = 'row';
    const site = document.createElement('a');
    site.href = siteHref(slug);
    site.dataset.consoleLink = '';
    site.textContent = slug;
    name.append(site);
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
    (site.slug.includes(search) || site.source.toLowerCase().includes(search)));
  if (order === 'checked') {
    matched.sort((a, b) => (Date.parse(b.lastChecked) || 0) - (Date.parse(a.lastChecked) || 0));
  } else {
    matched.sort((a, b) => a.slug.localeCompare(b.slug));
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
    part('site').textContent = site.slug;
    part('source').textContent = site.source;
    showStatus(part('status'), site.status);
    const url = part('url');
    url.href = site.url;
    url.textContent = site.url.replace(/^https?:\/\//, '').replace(/\/$/, '');
    url.hidden = !site.current;
    part('pending').hidden = Boolean(site.current);
    const check = part('check');
    if (site.lastChecked) showTime(check, site.lastChecked);
    else check.textContent = '尚未检查';
    return row;
  }));
}
