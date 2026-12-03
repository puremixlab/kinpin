import { showSiteLink, showStatus, showTime, siteDisplayName } from './site.js';

export function siteHref(slug) {
  return '/console/sites?site=' + encodeURIComponent(slug);
}

const CAPSULE_SLOTS = 9;
const ATTENTION_STATES = new Set(['error', 'degraded', 'syncing', 'pending']);
const HEALTH_PRIORITY = { error: 0, degraded: 1, syncing: 2, pending: 3, ready: 4 };
const FILTER_LABELS = {
  all: '显示全部',
  ready: '仅已核验',
  syncing: '仅检查中',
  attention: '需关注站点',
};
const SVG_NS = 'http://www.w3.org/2000/svg';
const shortTimeFormat = new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false });
const fullDayFormat = new Intl.DateTimeFormat('zh-CN', { month: 'numeric', day: 'numeric' });

const overviewState = {
  entries: [],
  statusFilter: 'all',
  focusedSlug: '',
  flashCopied: null,
  wired: false,
};

function isEnsSource(source) {
  return /\.eth$/i.test((source ?? '').trim());
}

function siteDetailText(site) {
  if (site.lastError) return site.lastError;
  if (site.status === 'degraded') return '最近同步未通过，仍由旧版快照提供访问';
  if (site.status === 'syncing') return '正在核验发布内容与数据块';
  if (site.status === 'error') return '首次固定未完成，请检查源节点状态';
  if (site.status === 'pending') return '等待首个完整快照核验';
  if (site.current?.cid) return `生效版本 ${site.current.cid.slice(0, 12)}…`;
  return '已就绪';
}

function matchesFilter(site, filter) {
  if (filter === 'ready') return site.status === 'ready';
  if (filter === 'syncing') return site.status === 'syncing';
  if (filter === 'attention') return ATTENTION_STATES.has(site.status);
  return true;
}

function animateMetricNumber(element, target, suffix = '') {
  if (!element) return;
  const end = Number(target) || 0;
  const previous = Number(element.dataset.metricValue);
  element.dataset.metricValue = String(end);
  const reduceMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
  if (reduceMotion || Number.isNaN(previous) && end === 0 || previous === end) {
    element.textContent = `${end}${suffix}`;
    return;
  }
  const start = Number.isNaN(previous) ? 0 : previous;
  const startedAt = performance.now();
  const duration = 380;
  function tick(now) {
    const progress = Math.min(1, (now - startedAt) / duration);
    const eased = 1 - Math.pow(1 - progress, 3);
    const current = Math.round(start + (end - start) * eased);
    element.textContent = `${current}${suffix}`;
    if (progress < 1) requestAnimationFrame(tick);
  }
  requestAnimationFrame(tick);
}

function dayKey(date) {
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, '0');
  const d = String(date.getDate()).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

function buildCadenceBuckets(entries) {
  const now = new Date();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const buckets = [];
  const indexByKey = new Map();
  for (let offset = 6; offset >= 0; offset -= 1) {
    const day = new Date(today);
    day.setDate(today.getDate() - offset);
    const key = dayKey(day);
    indexByKey.set(key, buckets.length);
    buckets.push({
      key,
      shortLabel: offset === 0 ? '今日' : `${day.getMonth() + 1}/${day.getDate()}`,
      fullLabel: offset === 0 ? '今日' : fullDayFormat.format(day),
      count: 0,
    });
  }
  for (const site of entries) {
    for (const snap of site.snapshots ?? []) {
      const parsed = new Date(snap.verifiedAt);
      if (Number.isNaN(parsed.getTime())) continue;
      const idx = indexByKey.get(dayKey(parsed));
      if (idx !== undefined) buckets[idx].count += 1;
    }
  }
  return buckets;
}

function renderCadenceChart(entries) {
  const svg = document.getElementById('overview-cadence-svg');
  const readout = document.getElementById('overview-cadence-readout');
  const deltaPill = document.getElementById('overview-snapshot-delta');
  if (!svg || !readout) return;

  const buckets = buildCadenceBuckets(entries);
  const weeklyTotal = buckets.reduce((sum, item) => sum + item.count, 0);
  const maxCount = Math.max(1, ...buckets.map(item => item.count));
  const summaryText = weeklyTotal > 0 ? `近 7 日共 ${weeklyTotal} 次` : '近 7 日暂无核验';
  svg.dataset.defaultReadout = summaryText;
  readout.textContent = summaryText;

  if (deltaPill) {
    deltaPill.textContent = weeklyTotal > 0 ? `近 7 日 +${weeklyTotal}` : '近 7 日 0 次';
    deltaPill.dataset.tone = weeklyTotal > 0 ? 'accent' : 'neutral';
  }

  const slotW = 34;
  const barW = 18;
  const topY = 8;
  const barAreaH = 50;
  const baseY = topY + barAreaH;
  const nodes = buckets.map((bucket, index) => {
    const group = document.createElementNS(SVG_NS, 'g');
    group.setAttribute('class', 'cadence-col');
    group.setAttribute('tabindex', '0');
    group.setAttribute('role', 'img');
    group.setAttribute('aria-label', `${bucket.fullLabel}：${bucket.count} 次核验`);
    group.dataset.readout = `${bucket.fullLabel} · ${bucket.count} 次`;
    group.dataset.hasData = bucket.count > 0 ? 'true' : 'false';

    const x = index * slotW + Math.round((slotW - barW) / 2);
    const rail = document.createElementNS(SVG_NS, 'rect');
    rail.setAttribute('class', 'cadence-rail');
    rail.setAttribute('x', String(x));
    rail.setAttribute('y', String(topY));
    rail.setAttribute('width', String(barW));
    rail.setAttribute('height', String(barAreaH));
    rail.setAttribute('rx', '6');

    const bar = document.createElementNS(SVG_NS, 'rect');
    bar.setAttribute('class', 'cadence-bar');
    bar.setAttribute('x', String(x));
    bar.setAttribute('width', String(barW));
    bar.setAttribute('rx', '6');
    if (bucket.count > 0) {
      const h = Math.max(7, Math.round((bucket.count / maxCount) * barAreaH));
      bar.setAttribute('y', String(baseY - h));
      bar.setAttribute('height', String(h));
    } else {
      bar.setAttribute('y', String(baseY - 3));
      bar.setAttribute('height', '3');
    }

    const label = document.createElementNS(SVG_NS, 'text');
    label.setAttribute('class', 'cadence-day-label');
    label.setAttribute('x', String(index * slotW + slotW / 2));
    label.setAttribute('y', '76');
    label.setAttribute('text-anchor', 'middle');
    label.textContent = bucket.shortLabel;

    group.append(rail, bar, label);
    return group;
  });
  svg.replaceChildren(...nodes);
}

function renderCapsules(entries) {
  const total = entries.length;
  const verified = entries.filter(site => site.current).length;
  const attentionCount = entries.filter(site => ATTENTION_STATES.has(site.status)).length;
  const pct = total > 0 ? Math.round((verified / total) * 100) : 0;
  const filled = total > 0 ? Math.round(Math.min(1, Math.max(0, verified / total)) * CAPSULE_SLOTS) : 0;

  animateMetricNumber(document.getElementById('overview-health-pct'), pct, '%');
  document.getElementById('site-count').textContent = String(total);
  document.getElementById('verified-count').textContent = String(verified);

  const badge = document.getElementById('overview-health-badge');
  if (badge) {
    if (!total) {
      badge.textContent = '暂未登记';
      badge.dataset.tone = 'neutral';
    } else if (attentionCount > 0) {
      badge.textContent = `需关注 ${attentionCount}`;
      badge.dataset.tone = 'warn';
    } else {
      badge.textContent = '全部就绪';
      badge.dataset.tone = 'ok';
    }
  }

  const track = document.getElementById('overview-capsule-track');
  if (track) {
    const slots = [...track.children];
    slots.forEach((slot, index) => {
      slot.dataset.filled = index < filled ? 'true' : 'false';
      slot.dataset.attention = index === filled && attentionCount > 0 && filled < CAPSULE_SLOTS ? 'true' : 'false';
    });
    track.setAttribute('aria-label', `站点可访问比例 ${pct}%，共 ${CAPSULE_SLOTS} 格点亮 ${filled} 格`);
  }

  const caption = document.getElementById('overview-capsule-caption');
  if (caption) caption.textContent = `${pct}% · 点亮 ${filled} / ${CAPSULE_SLOTS} 格`;

  const ensCount = entries.filter(site => isEnsSource(site.source)).length;
  const ipnsCount = total - ensCount;
  const latestChecked = entries
    .map(site => Date.parse(site.lastChecked))
    .filter(ms => !Number.isNaN(ms))
    .sort((a, b) => b - a)[0];
  const mixEl = document.getElementById('overview-source-mix');
  if (mixEl) {
    mixEl.textContent = latestChecked
      ? `ENS ${ensCount} · IPNS ${ipnsCount} · 最近检查 ${shortTimeFormat.format(new Date(latestChecked))}`
      : `ENS ${ensCount} · IPNS ${ipnsCount}`;
  }

  const filterCounts = {
    all: total,
    ready: entries.filter(site => site.status === 'ready').length,
    syncing: entries.filter(site => site.status === 'syncing').length,
    attention: attentionCount,
  };
  for (const button of document.querySelectorAll('#overview-status-pills [data-status-filter]')) {
    const key = button.dataset.statusFilter;
    button.setAttribute('aria-pressed', String(key === overviewState.statusFilter));
    const countSpan = button.querySelector('[data-filter-count]');
    if (countSpan) countSpan.textContent = String(filterCounts[key] ?? 0);
  }
}

function renderOpsCards(entries) {
  const totalSnapshots = entries.reduce((total, site) => total + (site.snapshots?.length ?? 0), 0);
  animateMetricNumber(document.getElementById('snapshot-count'), totalSnapshots);
  const verifiedSites = entries.filter(site => site.current).length;
  const snapshotMeta = document.getElementById('overview-snapshot-meta');
  if (snapshotMeta) snapshotMeta.textContent = totalSnapshots ? `来自 ${verifiedSites} 个可访问站点` : '等待首次核验';

  const ensCount = entries.filter(site => isEnsSource(site.source)).length;
  const gatewayCount = entries.filter(site => Boolean(site.gateway)).length;
  document.getElementById('overview-gateway-count').textContent = String(gatewayCount);
  document.getElementById('overview-ens-count').textContent = String(ensCount);
  const gatewayMeta = document.getElementById('overview-gateway-meta');
  if (gatewayMeta) {
    gatewayMeta.textContent = !ensCount ? '暂无 ENS 站点' : gatewayCount ? '已启用独立网关' : '可按站点开启';
  }
  const gatewayFill = document.getElementById('overview-gateway-fill');
  if (gatewayFill) {
    const pctWidth = ensCount > 0 ? Math.round((gatewayCount / ensCount) * 200) : 0;
    gatewayFill.setAttribute('width', String(pctWidth));
  }

  const pendingComments = entries.reduce((sum, site) => sum + (site.commentCounts?.pending ?? 0), 0);
  const enabledCommentSites = entries.filter(site => site.commentsEnabled).length;
  animateMetricNumber(document.getElementById('overview-comments-pending'), pendingComments);
  document.getElementById('overview-comments-sites').textContent = `${enabledCommentSites} 站已开启评论`;

  const commentBadge = document.getElementById('overview-comments-badge');
  const commentIcon = document.getElementById('overview-comments-icon');
  if (commentIcon) commentIcon.dataset.tone = pendingComments > 0 ? 'warn' : 'neutral';
  if (commentBadge) {
    if (pendingComments > 0) {
      commentBadge.textContent = `${pendingComments} 条待审`;
      commentBadge.dataset.tone = 'warn';
    } else if (enabledCommentSites > 0) {
      commentBadge.textContent = '队列清空';
      commentBadge.dataset.tone = 'ok';
    } else {
      commentBadge.textContent = '暂未开启';
      commentBadge.dataset.tone = 'neutral';
    }
  }
  const actionBadge = document.getElementById('overview-action-comments');
  if (actionBadge) {
    actionBadge.hidden = pendingComments <= 0;
    actionBadge.textContent = pendingComments > 99 ? '99+' : String(pendingComments);
  }
}

function renderLinkedLists() {
  const entries = overviewState.entries;
  if (overviewState.focusedSlug && !entries.some(site => site.slug === overviewState.focusedSlug)) {
    overviewState.focusedSlug = '';
  }

  const filteredSites = entries
    .filter(site => matchesFilter(site, overviewState.statusFilter))
    .sort((a, b) => (HEALTH_PRIORITY[a.status] ?? 9) - (HEALTH_PRIORITY[b.status] ?? 9) || a.slug.localeCompare(b.slug));

  const filterChip = document.getElementById('overview-health-filter-label');
  const resetBtn = document.getElementById('overview-filter-reset');
  const hasActiveFilter = overviewState.statusFilter !== 'all' || Boolean(overviewState.focusedSlug);
  if (filterChip) {
    const baseLabel = FILTER_LABELS[overviewState.statusFilter] ?? '显示全部';
    filterChip.textContent = `${baseLabel} · ${filteredSites.length} 站`;
  }
  if (resetBtn) resetBtn.hidden = !hasActiveFilter;

  const list = document.getElementById('overview-health-list');
  const emptyBox = document.getElementById('overview-health-empty');
  const emptyText = document.getElementById('overview-health-empty-text');
  const emptyReset = document.getElementById('overview-health-empty-reset');
  const emptyCta = document.getElementById('overview-health-empty-cta');

  list.hidden = filteredSites.length === 0;
  emptyBox.hidden = filteredSites.length > 0;
  if (!filteredSites.length) {
    emptyText.textContent = entries.length ? '当前筛选条件下暂无匹配站点。' : '还没有登记站点，先绑定一个 ENS 或 IPNS 发布来源吧。';
    emptyReset.hidden = entries.length === 0 || overviewState.statusFilter === 'all';
    emptyCta.hidden = entries.length > 0;
  }

  list.replaceChildren(...filteredSites.slice(0, 6).map(site => {
    const item = document.createElement('li');
    const focused = overviewState.focusedSlug === site.slug;
    item.dataset.focused = String(focused);
    item.dataset.attention = String(ATTENTION_STATES.has(site.status));

    const badge = document.createElement('span');
    badge.className = 'status';
    showStatus(badge, site.status);

    const main = document.createElement('div');
    main.className = 'overview-health-main';

    const titleLine = document.createElement('div');
    titleLine.className = 'overview-health-title-line';
    const link = document.createElement('a');
    link.className = 'overview-alert-site';
    link.href = siteHref(site.slug);
    link.dataset.consoleLink = '';
    link.textContent = siteDisplayName(site);
    const sourceCode = document.createElement('code');
    sourceCode.className = 'overview-health-source';
    sourceCode.textContent = site.source;
    sourceCode.title = site.source;
    titleLine.append(link, sourceCode);

    const detail = document.createElement('p');
    detail.className = 'overview-alert-detail';
    detail.textContent = siteDetailText(site);
    detail.title = detail.textContent;
    main.append(titleLine, detail);

    const metaFlags = document.createElement('div');
    metaFlags.className = 'overview-health-flags';
    if (site.gateway) {
      const gwTag = document.createElement('span');
      gwTag.className = 'mini-pill';
      gwTag.textContent = '网关';
      metaFlags.append(gwTag);
    }
    if (site.commentsEnabled) {
      const cmTag = document.createElement('span');
      cmTag.className = 'mini-pill';
      const pending = site.commentCounts?.pending ?? 0;
      cmTag.textContent = pending > 0 ? `评论 ${pending} 待审` : '评论';
      if (pending > 0) cmTag.dataset.tone = 'warn';
      metaFlags.append(cmTag);
    }

    const actions = document.createElement('div');
    actions.className = 'overview-health-actions';
    const focusBtn = document.createElement('button');
    focusBtn.type = 'button';
    focusBtn.className = 'secondary compact overview-focus-btn';
    focusBtn.dataset.focusSite = site.slug;
    focusBtn.setAttribute('aria-pressed', String(focused));
    focusBtn.textContent = focused ? '取消聚焦' : '聚焦';

    const action = document.createElement('a');
    action.className = 'overview-alert-action';
    action.href = siteHref(site.slug);
    action.dataset.consoleLink = '';
    action.textContent = '配置 →';
    actions.append(focusBtn, action);

    item.append(badge, main, metaFlags, actions);
    return item;
  }));

  const recentCandidates = entries.filter(site => {
    if (overviewState.focusedSlug) return site.slug === overviewState.focusedSlug;
    return matchesFilter(site, overviewState.statusFilter);
  });
  const recent = recentCandidates
    .flatMap(site => (site.snapshots ?? []).map(snapshot => ({ site, snapshot })))
    .sort((a, b) => Date.parse(b.snapshot.verifiedAt) - Date.parse(a.snapshot.verifiedAt))
    .slice(0, 8);

  const recentFilter = document.getElementById('overview-recent-filter');
  const recentClear = document.getElementById('overview-recent-clear');
  const focusedSite = entries.find(site => site.slug === overviewState.focusedSlug);
  if (recentFilter) {
    recentFilter.textContent = focusedSite
      ? `仅看：${siteDisplayName(focusedSite)}`
      : `${FILTER_LABELS[overviewState.statusFilter] ?? '全部站点'} · ${recent.length} 条`;
  }
  if (recentClear) recentClear.hidden = !hasActiveFilter;

  const recentEmpty = document.getElementById('recent-empty');
  document.getElementById('recent-table').hidden = !recent.length;
  recentEmpty.hidden = recent.length > 0;
  if (!recent.length) {
    recentEmpty.textContent = hasActiveFilter
      ? '当前筛选范围内还没有已核验的快照记录。'
      : '站点通过首次核验后，这里会显示最近的快照。';
  }

  document.getElementById('recent-snapshots').replaceChildren(...recent.map(({ site, snapshot }) => {
    const row = document.createElement('tr');
    const name = document.createElement('th');
    name.scope = 'row';
    const link = document.createElement('a');
    link.href = siteHref(site.slug);
    link.dataset.consoleLink = '';
    link.textContent = siteDisplayName(site);
    name.append(link);

    const stateCell = document.createElement('td');
    stateCell.dataset.label = '版本状态';
    const tag = document.createElement('span');
    const isLive = Boolean(site.current?.path && snapshot.path === site.current.path);
    tag.className = isLive ? 'current-tag' : 'mini-pill';
    tag.textContent = isLive ? '当前生效' : '历史快照';
    stateCell.append(tag);

    const version = document.createElement('td');
    version.dataset.label = '内容版本';
    const versionWrap = document.createElement('div');
    versionWrap.className = 'cid-copy-cell';
    const cid = document.createElement('code');
    cid.textContent = snapshot.cid;
    cid.title = snapshot.path;
    const copyBtn = document.createElement('button');
    copyBtn.type = 'button';
    copyBtn.className = 'secondary compact cid-copy-btn';
    copyBtn.dataset.copyCid = snapshot.cid;
    copyBtn.setAttribute('aria-label', `复制 ${siteDisplayName(site)} 快照 CID`);
    copyBtn.textContent = '复制';
    versionWrap.append(cid, copyBtn);
    version.append(versionWrap);

    const checked = document.createElement('td');
    checked.dataset.label = '核验时间';
    checked.className = 'num-col';
    const time = document.createElement('time');
    showTime(time, snapshot.verifiedAt);
    checked.append(time);

    row.append(name, stateCell, version, checked);
    return row;
  }));
}

function wireOverviewInteractions() {
  if (overviewState.wired) return;
  overviewState.wired = true;

  const resetAllFilters = () => {
    overviewState.statusFilter = 'all';
    overviewState.focusedSlug = '';
    renderCapsules(overviewState.entries);
    renderLinkedLists();
  };

  document.getElementById('overview-status-pills')?.addEventListener('click', event => {
    const btn = event.target.closest('[data-status-filter]');
    if (!btn) return;
    overviewState.statusFilter = btn.dataset.statusFilter || 'all';
    overviewState.focusedSlug = '';
    renderCapsules(overviewState.entries);
    renderLinkedLists();
  });

  document.getElementById('overview-health-list')?.addEventListener('click', event => {
    const focusBtn = event.target.closest('[data-focus-site]');
    if (!focusBtn) return;
    const slug = focusBtn.dataset.focusSite || '';
    overviewState.focusedSlug = overviewState.focusedSlug === slug ? '' : slug;
    renderLinkedLists();
  });

  document.getElementById('recent-snapshots')?.addEventListener('click', async event => {
    const copyBtn = event.target.closest('[data-copy-cid]');
    if (!copyBtn) return;
    const value = copyBtn.dataset.copyCid || '';
    if (!value) return;
    try {
      await navigator.clipboard.writeText(value);
      overviewState.flashCopied?.(copyBtn);
    } catch {
      copyBtn.textContent = '无法复制';
    }
  });

  for (const id of ['overview-filter-reset', 'overview-health-empty-reset', 'overview-recent-clear']) {
    document.getElementById(id)?.addEventListener('click', resetAllFilters);
  }

  const cadenceSvg = document.getElementById('overview-cadence-svg');
  const readout = document.getElementById('overview-cadence-readout');
  if (cadenceSvg && readout) {
    const clearActive = () => {
      for (const col of cadenceSvg.querySelectorAll('.cadence-col')) col.removeAttribute('data-active');
    };
    const showCol = col => {
      clearActive();
      if (!col) {
        readout.textContent = cadenceSvg.dataset.defaultReadout || '暂无核验记录';
        return;
      }
      col.dataset.active = 'true';
      readout.textContent = col.dataset.readout || '';
    };
    cadenceSvg.addEventListener('pointermove', event => {
      const col = event.target.closest('.cadence-col');
      if (col) showCol(col);
    });
    cadenceSvg.addEventListener('focusin', event => {
      const col = event.target.closest('.cadence-col');
      if (col) showCol(col);
    });
    cadenceSvg.addEventListener('pointerleave', () => showCol(null));
    cadenceSvg.addEventListener('focusout', event => {
      if (!cadenceSvg.contains(event.relatedTarget)) showCol(null);
    });
  }
}

export function renderOverview(entries, { flashCopied } = {}) {
  overviewState.entries = entries ?? [];
  if (flashCopied) overviewState.flashCopied = flashCopied;
  wireOverviewInteractions();
  renderCapsules(overviewState.entries);
  renderCadenceChart(overviewState.entries);
  renderOpsCards(overviewState.entries);
  renderLinkedLists();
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
