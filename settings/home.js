const previewFilters = document.querySelector('.preview-filters');
const previewButtons = previewFilters.querySelectorAll('button');
const previewRows = document.querySelectorAll('#preview-sites tbody tr');
const previewCount = document.querySelector('.preview-count');

for (const button of previewButtons) {
  button.addEventListener('click', () => {
    for (const previewButton of previewButtons) {
      previewButton.setAttribute('aria-pressed', String(previewButton === button));
    }

    const filter = button.dataset.previewFilter;
    let visibleCount = 0;
    for (const row of previewRows) {
      row.hidden = filter !== 'all' && row.dataset.state !== filter;
      if (!row.hidden) visibleCount += 1;
    }
    previewCount.textContent = `${visibleCount} 个示例站点`;
  });
}
previewFilters.hidden = false;

const mobileMenu = document.querySelector('.mobile-menu');
const mobileMenuTrigger = mobileMenu.querySelector('summary');

document.addEventListener('click', (event) => {
  if (mobileMenu.open && (!mobileMenu.contains(event.target) || event.target.closest('a'))) {
    mobileMenu.open = false;
  }
});

mobileMenu.addEventListener('keydown', (event) => {
  if (event.key === 'Escape' && mobileMenu.open) {
    event.preventDefault();
    mobileMenu.open = false;
    mobileMenuTrigger.focus();
  }
});
