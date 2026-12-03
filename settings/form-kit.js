const segmenter = typeof Intl !== 'undefined' && Intl.Segmenter
  ? new Intl.Segmenter('zh-CN', { granularity: 'grapheme' })
  : null;

export function graphemeCount(text = '') {
  if (!text) return 0;
  if (segmenter) {
    let count = 0;
    for (const _ of segmenter.segment(text)) count++;
    return count;
  }
  return Array.from(text).length;
}

export function bindCharCounter(input, counterEl, max) {
  if (!input || !counterEl) return () => {};
  const update = () => {
    const count = graphemeCount(input.value);
    counterEl.textContent = `${count}/${max}`;
    if (count > max) counterEl.dataset.state = 'error';
    else if (count >= Math.floor(max * 0.9)) counterEl.dataset.state = 'warn';
    else delete counterEl.dataset.state;
  };
  input.addEventListener('input', update);
  update();
  return update;
}

export function setFieldError(input, errorEl, text = '') {
  if (input) {
    if (text) input.setAttribute('aria-invalid', 'true');
    else input.removeAttribute('aria-invalid');
  }
  if (errorEl) {
    errorEl.textContent = text;
    errorEl.hidden = !text;
  }
  return !text;
}

export function bindTabGroup({ container, tabAttr, panelAttr, defaultTab, onSelect }) {
  if (!container) return { activate: () => {} };
  const tabs = [...container.querySelectorAll(`[${tabAttr}]`)];
  const panels = [...container.querySelectorAll(`[${panelAttr}]`)];
  const valid = new Set(tabs.map(tab => tab.getAttribute(tabAttr)));

  function activate(name, options = {}) {
    const next = valid.has(name) ? name : defaultTab;
    container.dataset.activeTab = next;
    for (const tab of tabs) {
      const selected = tab.getAttribute(tabAttr) === next;
      tab.setAttribute('aria-selected', String(selected));
      tab.tabIndex = selected ? 0 : -1;
    }
    for (const panel of panels) {
      panel.hidden = panel.getAttribute(panelAttr) !== next;
    }
    onSelect?.(next, options);
  }

  for (let i = 0; i < tabs.length; i++) {
    const tab = tabs[i];
    tab.addEventListener('click', () => activate(tab.getAttribute(tabAttr), { user: true }));
    tab.addEventListener('keydown', event => {
      let target = -1;
      if (event.key === 'ArrowRight') target = (i + 1) % tabs.length;
      else if (event.key === 'ArrowLeft') target = (i - 1 + tabs.length) % tabs.length;
      else if (event.key === 'Home') target = 0;
      else if (event.key === 'End') target = tabs.length - 1;
      if (target < 0) return;
      event.preventDefault();
      tabs[target].focus();
      activate(tabs[target].getAttribute(tabAttr), { user: true });
    });
  }

  return { activate };
}

export function formatSavedTime(date = new Date()) {
  const hh = String(date.getHours()).padStart(2, '0');
  const mm = String(date.getMinutes()).padStart(2, '0');
  return `已保存 · ${hh}:${mm}`;
}

export function validateSlugValue(value) {
  const slug = value.trim().toLowerCase();
  if (!slug) return '请填写站点标识（1–40 位小写字母、数字或连字符）。';
  if (slug.length > 40 || !/^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$/.test(slug) || slug.includes('--')) {
    return '仅允许 1–40 位小写字母、数字或单个连字符，不能以连字符开头或结尾。';
  }
  return '';
}

export function validateSourceValue(value) {
  const source = value.trim();
  if (!source) return '请填写发布来源，例如 example.eth 或 ipns://k51...。';
  if (/[\x00-\x1f\x7f\s]/.test(source)) return '发布来源不能包含空格或控制字符。';
  const lower = source.toLowerCase();
  if (lower.startsWith('ipns://')) {
    const key = source.slice(7);
    if (!key || !/^[A-Za-z0-9.-]{8,253}$/.test(key)) return 'ipns:// 后面请填写有效的 IPNS 密钥或域名。';
    return '';
  }
  if (/^k[0-9a-z]{20,}$/i.test(source)) return '';
  if (!/^[a-z0-9-]+(\.[a-z0-9-]+)*\.eth$/i.test(source)) {
    return '请输入有效的 .eth 名称或 ipns:// 发布来源，例如 example.eth。';
  }
  return '';
}

export function validateHexColorValue(value) {
  const trimmed = value.trim();
  if (!trimmed) return '';
  if (!/^#[0-9a-fA-F]{6}$/.test(trimmed)) {
    return '请填写六位十六进制颜色，例如 #FFA500。';
  }
  return '';
}

export function hasControlChars(value) {
  return /[\x00-\x1f\x7f]/.test(value);
}
