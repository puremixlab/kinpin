import { bindCharCounter, formatSavedTime, graphemeCount, hasControlChars, setFieldError, validateHexColorValue } from './form-kit.js';

export function applyBrand(brand) {
  const version = Date.now();
  document.body.dataset.serviceName = brand.name;
  for (const link of document.querySelectorAll('[data-brand-home]')) {
    link.setAttribute('aria-label', brand.name + ' 首页');
    link.querySelector('[data-brand-name]').textContent = brand.name;
    const mark = link.querySelector('[data-brand-mark]');
    mark.classList.toggle('has-logo', Boolean(brand.logoUrl));
    mark.replaceChildren();
    if (brand.logoUrl) {
      const logo = document.createElement('img');
      logo.src = brand.logoUrl + '?v=' + version;
      logo.alt = '';
      mark.append(logo);
    }
  }
  let stylesheet = document.getElementById('brand-theme');
  if (brand.color) {
    if (!stylesheet) {
      stylesheet = document.createElement('link');
      stylesheet.rel = 'stylesheet';
      stylesheet.id = 'brand-theme';
      document.head.append(stylesheet);
    }
    stylesheet.href = '/brand.css?v=' + version;
  } else {
    stylesheet?.remove();
  }
  document.getElementById('brand-icon').href = brand.iconUrl + '?v=' + version;
  document.getElementById('brand-meta-color').content = brand.color || '#f7f6f1';
}

function readUpload(file) {
  if (!file) return Promise.resolve(undefined);
  if (file.size > 2 * 1024 * 1024) return Promise.reject(new Error('图片大小需在 2 MiB 以内。'));
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.addEventListener('load', () => {
      const data = reader.result.slice(reader.result.indexOf(',') + 1);
      resolve({ filename: file.name, data });
    });
    reader.addEventListener('error', () => reject(new Error('读取图片失败，请重新选择。')));
    reader.readAsDataURL(file);
  });
}

function formatFileSize(bytes) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function setupBrandEditor({ api, message, onSave }) {
  const byId = id => document.getElementById(id);
  const form = byId('brand-form');
  const fields = form.querySelector('fieldset');
  const name = byId('brand-name');
  const nameCounter = byId('brand-name-counter');
  const nameError = byId('brand-name-error');
  const color = byId('brand-color');
  const colorError = byId('brand-color-error');
  const picker = byId('brand-color-picker');
  const logo = byId('brand-logo');
  const icon = byId('brand-favicon');
  const resetLogo = byId('brand-reset-logo');
  const resetIcon = byId('brand-reset-icon');
  const dirtyBadge = byId('brand-dirty-badge');
  const discardBtn = byId('brand-discard');
  const saveBtn = byId('brand-save-btn');
  const retry = byId('brand-load-retry');
  const loadMessage = byId('brand-load-message');
  const saveMessage = byId('brand-save-message');
  const previewName = byId('brand-preview-name');
  const previewSwatch = byId('brand-preview-swatch');
  const previewHex = byId('brand-preview-hex');
  const previewAssets = byId('brand-preview-assets');

  let loaded = false;
  let loading = false;
  let session = 0;
  let savedBrand = null;

  const updateNameCounter = bindCharCounter(name, nameCounter, 48);

  function validateName() {
    const value = name.value.trim();
    let err = '';
    if (graphemeCount(value) > 48 || hasControlChars(value)) {
      err = '品牌名称最多 48 个可打印字符，且不能包含控制字符。';
    }
    return setFieldError(name, nameError, err);
  }

  function validateColor() {
    return setFieldError(color, colorError, validateHexColorValue(color.value));
  }

  function syncPreviewAndDirty() {
    const trimmedName = name.value.trim() || 'Kinpin';
    const trimmedColor = color.value.trim();
    const validHex = /^#[0-9a-f]{6}$/i.test(trimmedColor) ? trimmedColor.toUpperCase() : '';

    if (previewName) previewName.textContent = trimmedName;
    if (previewSwatch) previewSwatch.setAttribute('fill', validHex || '#1d4ed8');
    if (previewHex) previewHex.textContent = validHex || '默认配色';
    if (previewAssets) {
      const parts = [];
      if (logo.files[0]) parts.push(`新标志：${logo.files[0].name} (${formatFileSize(logo.files[0].size)})`);
      else if (resetLogo.checked) parts.push('标志将恢复默认');
      if (icon.files[0]) parts.push(`新图标：${icon.files[0].name} (${formatFileSize(icon.files[0].size)})`);
      else if (resetIcon.checked) parts.push('图标将恢复默认');
      previewAssets.textContent = parts.length ? parts.join(' · ') : '使用当前已保存的标志与图标';
    }

    const dirty = Boolean(savedBrand) && (
      name.value.trim() !== (savedBrand.name ?? '') ||
      trimmedColor.toUpperCase() !== (savedBrand.color ?? '').toUpperCase() ||
      logo.files.length > 0 ||
      icon.files.length > 0 ||
      resetLogo.checked ||
      resetIcon.checked
    );
    if (dirtyBadge) dirtyBadge.hidden = !dirty;
    if (discardBtn) discardBtn.hidden = !dirty;
  }

  function show(brand) {
    savedBrand = brand;
    form.reset();
    name.value = brand.name;
    color.value = brand.color;
    picker.value = brand.color || '#ffa500';
    byId('brand-logo-status').textContent = brand.logoUrl ? '当前使用自定义标志。' : '当前使用内置标志。';
    byId('brand-favicon-status').textContent = '图标会随主色或上传的文件更新。';
    byId('brand-reset-logo-label').hidden = !brand.uploadedLogo;
    byId('brand-reset-icon-label').hidden = !brand.uploadedIcon;
    setFieldError(name, nameError, '');
    setFieldError(color, colorError, '');
    updateNameCounter();
    syncPreviewAndDirty();
  }

  async function load() {
    if (loading || loaded) return;
    loading = true;
    const startedIn = session;
    retry.hidden = true;
    message(loadMessage, '正在读取品牌设置…');
    try {
      const { payload } = await api('/api/v1/admin/brand');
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
  name.addEventListener('input', () => {
    if (nameError.textContent) validateName();
    message(saveMessage, '');
    syncPreviewAndDirty();
  });
  name.addEventListener('blur', validateName);
  picker.addEventListener('input', () => {
    color.value = picker.value;
    validateColor();
    message(saveMessage, '');
    syncPreviewAndDirty();
  });
  color.addEventListener('input', () => {
    if (/^#[\da-f]{6}$/i.test(color.value)) picker.value = color.value;
    if (colorError.textContent) validateColor();
    message(saveMessage, '');
    syncPreviewAndDirty();
  });
  color.addEventListener('blur', validateColor);
  logo.addEventListener('change', () => {
    if (logo.files.length) resetLogo.checked = false;
    byId('brand-logo-status').textContent = logo.files[0]
      ? `已选文件：${logo.files[0].name} (${formatFileSize(logo.files[0].size)})`
      : (savedBrand?.logoUrl ? '当前使用自定义标志。' : '当前使用内置标志。');
    syncPreviewAndDirty();
  });
  icon.addEventListener('change', () => {
    if (icon.files.length) resetIcon.checked = false;
    byId('brand-favicon-status').textContent = icon.files[0]
      ? `已选文件：${icon.files[0].name} (${formatFileSize(icon.files[0].size)})`
      : '图标会随主色或上传的文件更新。';
    syncPreviewAndDirty();
  });
  resetLogo.addEventListener('change', syncPreviewAndDirty);
  resetIcon.addEventListener('change', syncPreviewAndDirty);
  discardBtn.addEventListener('click', () => {
    if (!savedBrand) return;
    show(savedBrand);
    message(saveMessage, '已恢复上次保存的品牌设置。');
  });

  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (fields.disabled) return;
    const nameOk = validateName();
    const colorOk = validateColor();
    if (!nameOk || !colorOk) {
      (!nameOk ? name : color).focus();
      message(saveMessage, '请先修正标红字段。', true);
      return;
    }
    fields.disabled = true;
    saveBtn.textContent = '保存中…';
    const startedIn = session;
    const input = { name: name.value.trim(), color: color.value.trim(), resetLogo: resetLogo.checked, resetIcon: resetIcon.checked };
    message(saveMessage, '正在保存品牌…');
    try {
      const [newLogo, newIcon] = await Promise.all([readUpload(logo.files[0]), readUpload(icon.files[0])]);
      if (session !== startedIn) return;
      const { payload: updated } = await api('/api/v1/admin/brand', {
        method: 'PUT',
        data: {
          ...input,
          logo: newLogo,
          icon: newIcon,
        },
      });
      if (session !== startedIn) return;
      show(updated);
      onSave(updated);
      message(saveMessage, `${formatSavedTime()} · 品牌已更新，首页与工作台已同步。`);
    } catch (error) {
      if (session !== startedIn) return;
      const errors = {
        invalid_brand_name: '品牌名称最多 48 个可打印字符。',
        invalid_brand_color: '请填写六位十六进制颜色，例如 #225FB5。',
        invalid_brand_image: '请使用 2 MiB 以内的 PNG、WebP、JPEG、SVG 或 ICO。',
      };
      message(saveMessage, errors[error.code] ?? error.message, true);
    } finally {
      if (session === startedIn) {
        fields.disabled = !loaded;
        saveBtn.textContent = '保存品牌';
      }
    }
  });

  return {
    load,
    reset() {
      session++;
      loaded = false;
      loading = false;
      savedBrand = null;
      fields.disabled = true;
      retry.hidden = true;
      form.reset();
      setFieldError(name, nameError, '');
      setFieldError(color, colorError, '');
      updateNameCounter();
      if (dirtyBadge) dirtyBadge.hidden = true;
      if (discardBtn) discardBtn.hidden = true;
      message(loadMessage, '');
      message(saveMessage, '');
    },
  };
}
