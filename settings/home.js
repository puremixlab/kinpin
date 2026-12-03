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

const header = document.querySelector('.site-header');
const desktopNav = header.querySelector('.desktop-nav');
const navButtons = [...desktopNav.querySelectorAll('button[aria-controls]')];
const mobileMenu = document.getElementById('mobile-main-menu');
const desktop = window.matchMedia('(min-width: 1024px)');

function showDesktopMenu(active) {
  for (const button of navButtons) {
    const expanded = button === active;
    button.setAttribute('aria-expanded', String(expanded));
    document.getElementById(button.getAttribute('aria-controls')).hidden = !expanded;
  }
}

let hoveredButton;
for (const button of navButtons) {
  button.parentElement.addEventListener('pointerenter', event => {
    if (event.pointerType !== 'mouse') return;
    hoveredButton = button;
    showDesktopMenu(button);
  });
  button.addEventListener('click', event => {
    const justHovered = event.detail > 0 && hoveredButton === button;
    hoveredButton = undefined;
    const alreadyOpen = button.getAttribute('aria-expanded') === 'true';
    showDesktopMenu(justHovered || !alreadyOpen ? button : undefined);
  });
}
desktopNav.querySelector('a.landing-nav-trigger').addEventListener('pointerenter', () => showDesktopMenu());
desktopNav.addEventListener('pointerleave', event => {
  hoveredButton = undefined;
  if (event.pointerType === 'mouse' && !desktopNav.contains(document.activeElement)) showDesktopMenu();
});
desktopNav.addEventListener('focusout', event => {
  if (!desktopNav.contains(event.relatedTarget)) showDesktopMenu();
});
desktopNav.addEventListener('keydown', event => {
  const active = desktopNav.querySelector('button[aria-expanded="true"]');
  if (event.key === 'Escape' && active) {
    showDesktopMenu();
    active.focus();
  }
});
desktopNav.addEventListener('click', event => {
  if (event.target.closest('a')) showDesktopMenu();
});
document.addEventListener('pointerdown', event => {
  if (!desktopNav.contains(event.target)) showDesktopMenu();
});

function updateHeader() {
  header.classList.toggle('is-scrolled', window.scrollY > 12);
  header.classList.toggle('shows-signup', window.scrollY >= 380);
}
updateHeader();
window.addEventListener('scroll', updateHeader, { passive: true });

header.querySelector('.landing-mobile-trigger').addEventListener('click', () => mobileMenu.showModal());
mobileMenu.addEventListener('click', event => {
  if (event.target === mobileMenu || event.target.closest('a, .landing-menu-close')) mobileMenu.close();
});
desktop.addEventListener('change', event => {
  if (event.matches && mobileMenu.open) mobileMenu.close();
});
const mobileMenuTop = mobileMenu.querySelector('.landing-mobile-menu-top');
let swipeStart;
mobileMenuTop.addEventListener('pointerdown', event => {
  if (event.pointerType === 'touch') swipeStart = event.clientY;
});
mobileMenuTop.addEventListener('pointerup', event => {
  if (swipeStart !== undefined && swipeStart - event.clientY >= 34) mobileMenu.close();
  swipeStart = undefined;
});
mobileMenuTop.addEventListener('pointercancel', () => { swipeStart = undefined; });

const showcase = document.getElementById('sites');
const demoWorkspace = showcase.querySelector('.demo-workspace');
const collapse = showcase.querySelector('.collapse-sidebar');
collapse.addEventListener('click', () => {
  const collapsed = demoWorkspace.classList.toggle('is-collapsed');
  collapse.setAttribute('aria-expanded', String(!collapsed));
  collapse.setAttribute('aria-label', collapsed ? '展开侧栏' : '收起侧栏');
});

const demoBody = showcase.querySelector('tbody');
const exampleRows = [...demoBody.rows];
const demoStatus = showcase.querySelector('[data-demo-announcement]');
const demoCollator = new Intl.Collator('zh-CN');
for (const picker of showcase.querySelectorAll('[data-demo-picker]')) {
  const summary = picker.querySelector('summary');
  const options = [...picker.querySelectorAll('button')];
  picker.addEventListener('focusout', event => {
    if (!picker.contains(event.relatedTarget)) picker.open = false;
  });
  picker.addEventListener('keydown', event => {
    if (event.key === 'Escape' && picker.open) {
      event.preventDefault();
      picker.open = false;
      summary.focus();
    }
  });
  for (const option of options) {
    option.addEventListener('click', () => {
      for (const button of options) button.setAttribute('aria-pressed', String(button === option));
      picker.querySelector('[data-picker-label]').textContent = option.textContent;
      if (picker.dataset.demoPicker === 'sort') {
        const direction = Number(option.dataset.order);
        const rows = direction ? exampleRows.slice().sort((a, b) => {
          const first = a.querySelector('.site-name span').textContent;
          const second = b.querySelector('.site-name span').textContent;
          return demoCollator.compare(first, second) * direction;
        }) : exampleRows;
        demoBody.append(...rows);
      } else {
        const filter = option.dataset.status;
        for (const row of exampleRows) row.hidden = Boolean(filter) && row.dataset.demoStatus !== filter;
        demoStatus.textContent = `显示 ${exampleRows.filter(row => !row.hidden).length} 个示例站点。`;
      }
      picker.open = false;
      summary.focus();
    });
  }
}
const selectionCount = showcase.querySelector('.selection-count');
demoBody.addEventListener('change', event => {
  if (!event.target.matches('.site-name input')) return;
  event.target.closest('tr').classList.toggle('is-selected', event.target.checked);
  const count = demoBody.querySelectorAll('.site-name input:checked').length;
  selectionCount.hidden = count === 0;
  selectionCount.textContent = count ? `已选 ${count} 个` : '';
});
demoBody.addEventListener('click', async event => {
  const button = event.target.closest('.copy-button');
  if (!button) return;
  const value = button.previousElementSibling;
  try {
    await navigator.clipboard.writeText(value.href || value.textContent);
    button.querySelector('img').src = '/assets/icons/copied.svg';
    demoStatus.textContent = '已复制。';
  } catch {
    demoStatus.textContent = '无法访问剪贴板，请选中文字后复制。';
  }
});

const support = document.getElementById('landing-support');
const supportLauncher = document.querySelector('.support-launcher');
const closeSupport = support.querySelector('.landing-support-top button');
let supportTrigger;

function toggleSupport(open, trigger = supportLauncher) {
  support.hidden = !open;
  supportLauncher.setAttribute('aria-expanded', String(open));
  supportLauncher.setAttribute('aria-label', open ? '关闭帮助' : '打开帮助');
  supportLauncher.querySelector('img').src = open ? '/assets/icons/chevron.svg' : '/assets/icons/chat-launcher.svg';
  if (open) {
    supportTrigger = trigger;
    closeSupport.focus({ preventScroll: true });
  } else {
    supportTrigger?.focus({ preventScroll: true });
  }
}

supportLauncher.addEventListener('click', () => toggleSupport(support.hidden));
showcase.querySelector('[data-open-support]').addEventListener('click', event => toggleSupport(true, event.currentTarget));
closeSupport.addEventListener('click', () => toggleSupport(false));
support.addEventListener('keydown', event => {
  if (event.key === 'Escape') toggleSupport(false);
});
support.addEventListener('click', event => {
  if (event.target.closest('a[href^="#"]')) toggleSupport(false);
});
const supportTabs = [...support.querySelectorAll('[data-support-tab]')];
for (const tab of supportTabs) {
  tab.addEventListener('click', () => {
    const guide = tab.dataset.supportTab === 'guide';
    support.classList.toggle('landing-support-home', guide);
    for (const button of supportTabs) button.setAttribute('aria-pressed', String(button === tab));
    for (const panel of support.querySelectorAll('[data-support-panel]')) panel.hidden = panel.dataset.supportPanel !== tab.dataset.supportTab;
    support.querySelector('.kinpin-wordmark').hidden = !guide;
    support.querySelector('.landing-support-top h2').hidden = guide;
  });
}

const video = document.querySelector('.landing-browser-demo video');
const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)');
if ('IntersectionObserver' in window) {
  let videoVisible = false;
  function syncPlayback() {
    if (videoVisible && !reduceMotion.matches && !document.hidden) video.play().catch(() => {});
    else video.pause();
  }
  new IntersectionObserver(([entry]) => {
    videoVisible = entry.isIntersecting;
    syncPlayback();
  }, { threshold: .15 }).observe(video);
  reduceMotion.addEventListener('change', syncPlayback);
  document.addEventListener('visibilitychange', syncPlayback);
}

document.getElementById('copyright-year').textContent = new Date().getFullYear();
