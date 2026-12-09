const failedParts = new Map();
let partFailureSeq = 0;

export function reportPartFailure(part, title, err) {
  const seq = ++partFailureSeq;
  failedParts.set(part, seq);
  return import('../recovery.js').then(r => {
    if (failedParts.get(part) !== seq) return;
    const existing = document.getElementById('part-failure');
    if (existing && part && existing.dataset.part !== part) existing.remove();
    const res = r.partFailed(title, err, part);
    const box = document.getElementById('part-failure');
    if (box && part && !box.dataset.part) box.dataset.part = part;
    return res;
  }, () => {});
}

export function clearPartFailure(part) {
  if (!failedParts.has(part)) return;
  failedParts.delete(part);
  return import('../recovery.js').then(r => {
    if (typeof r.partOpened === 'function') return r.partOpened(part);
    const box = document.getElementById('part-failure');
    if (box && (!part || !box.dataset.part || box.dataset.part === part)) box.remove();
  }, () => {});
}
