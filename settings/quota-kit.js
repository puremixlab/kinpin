const BYTE_UNITS = ['B', 'KB', 'MB', 'GB', 'TB'];

export function formatBytes(value) {
  if (value === null || value === undefined || Number.isNaN(Number(value))) return '—';
  const bytes = Number(value);
  if (bytes === 0) return '0 B';
  const abs = Math.abs(bytes);
  let unit = 0;
  let scaled = abs;
  while (scaled >= 1024 && unit < BYTE_UNITS.length - 1) {
    scaled /= 1024;
    unit += 1;
  }
  const formatted = unit === 0
    ? String(Math.round(bytes))
    : `${bytes < 0 ? '-' : ''}${scaled >= 100 ? scaled.toFixed(0) : scaled >= 10 ? scaled.toFixed(1) : scaled.toFixed(2)}`;
  return `${formatted} ${BYTE_UNITS[unit]}`;
}

export function formatExactBytes(value) {
  if (value === null || value === undefined || Number.isNaN(Number(value))) return '';
  return `${new Intl.NumberFormat('zh-CN').format(Number(value))} 字节`;
}

export function activationReasonText(reason) {
  switch (reason) {
    case 'self_service_disabled':
      return '自助开通已暂停，仍可使用已签发的有效开通码或联系管理员。';
    case 'site_quota_exceeded':
      return '已达到当前账号的站点名额上限，可删除不再使用的站点释放名额，或使用有效开通码。';
    default:
      return '当前暂不满足自助开通条件，可使用有效开通码或联系管理员。';
  }
}

export function activationStatusText({ canRegister, reason }) {
  if (canRegister) return '自助开通可用';
  if (reason === 'site_quota_exceeded') return '名额已满';
  if (reason === 'self_service_disabled') return '自助已暂停';
  return '自助开通暂不可用';
}

export const storageErrorMessages = Object.freeze({
  storage_quota_exceeded: '账号存储容量不足',
  storage_transfer_limit: '此版本超过单次拉取限制',
  storage_node_capacity: '托管节点剩余容量不足',
  storage_quota_unavailable: '限额同步暂不可用，请联系管理员',
  storage_accounting_pending: '既有快照正在等待完整的用量核算',
});

export function isStorageErrorCode(code) {
  return Boolean(code && Object.hasOwn(storageErrorMessages, code));
}

export function storageSummaryMetrics(storage) {
  const limit = storage?.limitBytes ?? null;
  const used = Number(storage?.usedBytes ?? 0);
  const reserved = Number(storage?.reservedBytes ?? 0);
  const pending = Boolean(storage?.accountingPending);
  const remaining = storage?.remainingBytes ?? null;
  const hasLimit = limit !== null && limit !== undefined;
  const usedPct = hasLimit && limit > 0 ? Math.min(100, Math.round((used / limit) * 100)) : 0;
  const reservedPct = hasLimit && limit > 0 ? Math.min(100 - usedPct, Math.round((reserved / limit) * 100)) : 0;

  return {
    limit,
    used,
    reserved,
    remaining,
    pending,
    hasLimit,
    usedPct,
    reservedPct,
    usedText: formatBytes(used),
    reservedText: formatBytes(reserved),
    limitText: hasLimit ? formatBytes(limit) : '未限制',
    remainingText: pending && remaining === null ? '用量核算中' : hasLimit ? formatBytes(remaining) : '未限制',
  };
}
