// 40-api — the fetch wrapper, the idle timer, and small DOM helpers
// ── API and small DOM helpers ───────────────────────────────
function clearPending() {
  const node = $('pending');
  node.replaceChildren();
  // A dragged card keeps its offset, so re-center before the next prompt.
  node.style.left = ''; node.style.top = ''; node.style.bottom = ''; node.style.transform = '';
  node.classList.remove('dragging');
  pendingID = null; pendingSession = null;
}
// A confirmation card floats over the conversation; let the user drag it by its
// handle out of the way. It stays clamped inside its parent, and its position
// resets whenever the prompt changes. Bound once (by delegation) so it survives
// the card being rebuilt for each prompt.
function freezeAt(el, left, top) {
  el.style.transform = 'none';
  el.style.bottom = '';
  el.style.right = '';
  el.style.left = left + 'px';
  el.style.top = top + 'px';
}
function savePosition(key, el) {
  try { localStorage.setItem(key, JSON.stringify({left: parseFloat(el.style.left) || 0, top: parseFloat(el.style.top) || 0})); } catch (_) {}
}
// Restore a remembered drag offset so the card reappears where the user left it.
function restorePosition(el, key) {
  let position = null;
  try { position = JSON.parse(localStorage.getItem(key) || 'null'); } catch (_) {}
  if (position && typeof position.left === 'number' && typeof position.top === 'number') freezeAt(el, position.left, position.top);
}
function initDraggable(el, handle, key) {
  if (!el || typeof el.addEventListener !== 'function') return;
  let drag = null;
  const clamp = (value, max) => Math.min(Math.max(0, Math.min(max, value)), Math.max(0, value));
  el.addEventListener('pointerdown', event => {
    if (event.button !== 0 || !event.target) return;
    // A handle matches itself or a descendant, but a control inside it (the
    // reply panel's collapse toggle) keeps its own click instead of starting a
    // drag.
    if (handle && typeof event.target.matches === 'function') {
      const onHandle = event.target.matches(handle) || (typeof event.target.closest === 'function' && !!event.target.closest(handle));
      const onControl = typeof event.target.closest === 'function' && !!event.target.closest('button, input, textarea, select, a');
      if (!onHandle || onControl) return;
    }
    const frame = el.parentElement && el.parentElement.getBoundingClientRect();
    if (!frame) return;
    const card = el.getBoundingClientRect();
    const left = card.left - frame.left, top = card.top - frame.top;
    freezeAt(el, left, top);
    drag = {id: event.pointerId, x: event.clientX, y: event.clientY, left, top, width: card.width, height: card.height};
    el.classList.add('dragging');
    try { el.setPointerCapture(event.pointerId); } catch (_) {}
    event.preventDefault();
  });
  el.addEventListener('pointermove', event => {
    if (!drag || event.pointerId !== drag.id) return;
    const frame = el.parentElement.getBoundingClientRect();
    freezeAt(el, clamp(drag.left + event.clientX - drag.x, frame.width - drag.width), clamp(drag.top + event.clientY - drag.y, frame.height - drag.height));
  });
  const end = event => {
    if (!drag || event.pointerId !== drag.id) return;
    drag = null;
    el.classList.remove('dragging');
    try { el.releasePointerCapture(event.pointerId); } catch (_) {}
    if (key) savePosition(key, el);
  };
  el.addEventListener('pointerup', end);
  el.addEventListener('pointercancel', end);
}
function initPendingDrag() { initDraggable($('pending'), '#pending-title'); }
// The recent-replies panel floats over the conversation and is dragged by its
// head; the position is remembered per browser like the confirmation card's.
function initReplyNavDrag() {
  initDraggable($('reply-nav'), '.reply-nav-head', 'pai.reply-nav.position');
  restorePosition($('reply-nav'), 'pai.reply-nav.position');
}
// Size bounds for the recent-activities panel: at least 160×80 so it stays
// usable, at most 480 wide / 80% tall so it never swallows the conversation.
const REPLY_NAV_SIZE_KEY = 'pai.reply-nav.size';
const replyNavMinWidth = 160, replyNavMinHeight = 80;
function clampReplyNavSize(width, height, frameWidth, frameHeight) {
  const maxW = Math.max(replyNavMinWidth, Math.min(480, Math.round(frameWidth * 0.6)));
  const maxH = Math.max(replyNavMinHeight, Math.round(frameHeight * 0.8));
  return {
    width: Math.min(Math.max(replyNavMinWidth, Math.round(width)), maxW),
    height: Math.min(Math.max(replyNavMinHeight, Math.round(height)), maxH),
  };
}
function initReplyNavResize() {
  const el = $('reply-nav');
  if (!el || typeof el.addEventListener !== 'function') return;
  try {
    const saved = JSON.parse(localStorage.getItem(REPLY_NAV_SIZE_KEY) || 'null');
    if (saved && saved.width > 0 && saved.height > 0) {
      el.style.width = saved.width + 'px';
      el.style.height = saved.height + 'px';
      el.style.maxWidth = 'none';
      el.style.maxHeight = 'none';
    }
  } catch (_) {}
  let resize = null;
  el.addEventListener('pointerdown', event => {
    if (event.button !== 0 || !event.target || typeof event.target.closest !== 'function' || !event.target.closest('.reply-nav-resize')) return;
    const frame = el.parentElement && el.parentElement.getBoundingClientRect();
    if (!frame) return;
    const box = el.getBoundingClientRect();
    resize = {id: event.pointerId, x: event.clientX, y: event.clientY,
      width: box.width, height: box.height, frameWidth: frame.width, frameHeight: frame.height};
    try { el.setPointerCapture(event.pointerId); } catch (_) {}
    event.preventDefault();
    event.stopPropagation();
  });
  el.addEventListener('pointermove', event => {
    if (!resize || event.pointerId !== resize.id) return;
    const size = clampReplyNavSize(resize.width + event.clientX - resize.x, resize.height + event.clientY - resize.y, resize.frameWidth, resize.frameHeight);
    el.style.width = size.width + 'px';
    el.style.height = size.height + 'px';
    el.style.maxWidth = 'none';
    el.style.maxHeight = 'none';
  });
  const end = event => {
    if (!resize || event.pointerId !== resize.id) return;
    resize = null;
    try { el.releasePointerCapture(event.pointerId); } catch (_) {}
    try { localStorage.setItem(REPLY_NAV_SIZE_KEY, JSON.stringify({width: parseFloat(el.style.width) || 0, height: parseFloat(el.style.height) || 0})); } catch (_) {}
  };
  el.addEventListener('pointerup', end);
  el.addEventListener('pointercancel', end);
}
// The reasoning block follows the tail only while the reader is at the bottom.
// Scrolling up to read earlier thinking must not be yanked back by the next
// delta; scrolling back down re-arms the follow.
function reasoningAtBottom(el) {
  if (!el) return true;
  // A fresh (empty) block starts at its top and always follows the first text.
  if (!el.textContent) return true;
  return el.scrollHeight - el.scrollTop - el.clientHeight <= 24;
}
function pinReasoning(el, follow) {
  if (el && follow) el.scrollTop = el.scrollHeight;
}
// Reasoning is a sub-widget of the context panel, not a floating box: showing it
// reveals the widget and opens the streaming block while the model is thinking.
function showReasoning() {
  $('reasoning-widget').hidden = false;
  $('reasoning-status').textContent = 'thinking…';
  $('reasoning-preview').hidden = false;
  $('reasoning-preview').open = true;
}
const text = (tag, value, className) => { const node = document.createElement(tag); node.textContent = value; if (className) node.className = className; return node; };
// A small inline spinner for a fetch that should not block the rest of the UI.
function spinner() { const node = text('span', '⏳', 'busy-indicator'); node.setAttribute('aria-hidden', 'true'); return node; }
function loadingNote(message) { const line = text('p', '', 'loading'); line.append(spinner(), text('span', message)); return line; }
function actionRow(buttons) { const row = text('div', '', 'pending-actions'); row.append(...buttons); return row; }
// Errors and notices share one top-center stack, so a transient message always
// looks and behaves the same wherever it originates. Each card self-dismisses on
// a timer (or on click); at most three are kept so a burst cannot bury the
// workspace.
function notify(message) {
  const host = $('error');
  if (!host) return;
  toastHost = host;
  const node = text('div', message, 'toast');
  node.onclick = () => node.remove();
  host.append(node);
  while (host.children.length > 3) host.firstElementChild.remove();
  setTimeout(() => node.remove(), 8000);
}
function error(e) { notify(e.message || String(e)); }
function toast(message) { notify(message); }
function showApp() { $('login').hidden = true; $('app').hidden = false; connectDiagnostics(); applySidebarTab(storedSidebarTab()); loadGroups().catch(() => {}); }
function loginNeeded() { $('login').hidden = false; $('app').hidden = true; disconnect(); disconnectDiagnostics(); }
// The workspace shell starts hidden (see index.html), so a signed-out load never
// flashes it before the first request is answered. A 401 needs the login form; any
// other failure reveals the shell, so the user keeps the UI and the error toast
// rather than a blank page.
function bootFailed(e) {
  if (e && e.status === 401) { loginNeeded(); return; }
  if ($('app').hidden) showApp();
  error(e);
}