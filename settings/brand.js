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

export function setupBrandEditor({ api, message, onSave }) {
  const byId = id => document.getElementById(id);
  const form = byId('brand-form');
  const fields = form.querySelector('fieldset');
  const name = byId('brand-name');
  const color = byId('brand-color');
  const picker = byId('brand-color-picker');
  const logo = byId('brand-logo');
  const icon = byId('brand-favicon');
  const resetLogo = byId('brand-reset-logo');
  const resetIcon = byId('brand-reset-icon');
  const retry = byId('brand-load-retry');
  const loadMessage = byId('brand-load-message');
  const saveMessage = byId('brand-save-message');
  let loaded = false;
  let loading = false;
  let session = 0;

  function show(brand) {
    form.reset();
    name.value = brand.name;
    color.value = brand.color;
    picker.value = brand.color || '#ffa500';
    byId('brand-logo-status').textContent = brand.logoUrl ? '当前使用自定义标志。' : '当前使用内置标志。';
    byId('brand-favicon-status').textContent = '图标会随主色或上传的文件更新。';
    byId('brand-reset-logo-label').hidden = !brand.uploadedLogo;
    byId('brand-reset-icon-label').hidden = !brand.uploadedIcon;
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
  picker.addEventListener('input', () => { color.value = picker.value; });
  color.addEventListener('input', () => {
    if (/^#[\da-f]{6}$/i.test(color.value)) picker.value = color.value;
  });
  logo.addEventListener('change', () => { if (logo.files.length) resetLogo.checked = false; });
  icon.addEventListener('change', () => { if (icon.files.length) resetIcon.checked = false; });

  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (fields.disabled) return;
    fields.disabled = true;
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
      message(saveMessage, '品牌已保存，打开首页即可查看。');
    } catch (error) {
      if (session !== startedIn) return;
      const errors = {
        invalid_brand_name: '品牌名称最多 48 个可打印字符。',
        invalid_brand_color: '请填写六位十六进制颜色，例如 #225FB5。',
        invalid_brand_image: '请使用 2 MiB 以内的 PNG、WebP、JPEG、SVG 或 ICO。',
      };
      message(saveMessage, errors[error.code] ?? error.message, true);
    } finally {
      if (session === startedIn) fields.disabled = !loaded;
    }
  });

  return {
    load,
    reset() {
      session++;
      loaded = false;
      loading = false;
      fields.disabled = true;
      retry.hidden = true;
      form.reset();
      message(loadMessage, '');
      message(saveMessage, '');
    },
  };
}
