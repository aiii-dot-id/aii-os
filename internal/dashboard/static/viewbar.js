export function balanceViewBar() {
  const v = document.body.appendChild(document.createElement('div'));
  v.className = 'view';
  v.style.overflowY = 'scroll';
  document.documentElement.style.setProperty('--view-bar', v.offsetWidth - v.clientWidth + 'px');
  v.remove();
}
