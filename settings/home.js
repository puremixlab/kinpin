const previewFilters = document.querySelector('.preview-filters');
const previewButtons = previewFilters.querySelectorAll('button');
const previewRows = document.querySelectorAll('#preview-sites tbody tr');
const previewCount = document.querySelector('.preview-count');

for (const button of previewButtons) {
  button.addEventListener('click', () => {
    for (const previewButton of previewButtons) {
      previewButton.setAttribute('aria-pressed', String(previewButton === button));
    }

    const showAll = button.dataset.previewFilter === 'all';
    let visibleCount = 0;
    for (const row of previewRows) {
      row.hidden = !showAll && row.dataset.state !== 'ready';
      if (!row.hidden) visibleCount += 1;
    }
    previewCount.textContent = `${visibleCount} 个示例站点`;
  });
}
previewFilters.hidden = false;
