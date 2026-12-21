// 50-theme — theme, layout collapse, and the panel toggles
// ── Theme ───────────────────────────────────────────────────
// Light is the default; the switch sets data-theme on <html> and remembers the
// choice. The system preference only seeds the first visit.
function initialTheme() {
  try { const saved = localStorage.getItem(THEME_KEY); if (saved === 'dark' || saved === 'light') return saved; } catch (_) {}
  try { return matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'; } catch (_) { return 'light'; }
}
function applyTheme(theme) {
  if (document.documentElement && document.documentElement.dataset) document.documentElement.dataset.theme = theme;
  const button = $('theme-toggle');
  if (button) { button.textContent = theme === 'dark' ? '☀' : '🌙'; button.title = 'Switch to ' + (theme === 'dark' ? 'light' : 'dark') + ' theme'; }
}
function toggleTheme() {
  const current = document.documentElement && document.documentElement.dataset ? document.documentElement.dataset.theme : 'light';
  const next = current === 'dark' ? 'light' : 'dark';
  try { localStorage.setItem(THEME_KEY, next); } catch (_) {}
  applyTheme(next);
}
// The settings card is a <dialog>: the platform supplies focus trapping, Escape,
// and the backdrop, so opening and closing is a method call rather than a hidden
// attribute. The open state is not remembered — a settings card that reappears on
// every reload would be in the way — but the phone default still starts it closed.
function configOpen() { const d = $('config-panel'); return !!d && d.open === true; }
// A <dialog> can be dismissed by the platform itself (Escape, the backdrop), and
// the header button must follow however it happened. Those are the dialog's own
// lifecycle events, so they are registered with the controller rather than with
// the user-event wiring.
function wireConfigDialog() {
  const dialog = $('config-panel');
  if (!dialog) return;
  dialog.onclose = () => $('toggle-config').setAttribute('aria-expanded', 'false');
  dialog.onclick = event => { if (event.target === dialog) applyConfigOpen(false); };
}
wireConfigDialog();
function applyConfigOpen(open) {
  const dialog = $('config-panel');
  const toggle = $('toggle-config');
  const want = !!open;
  // Closing the card closes whatever view it was showing, so the next open starts
  // at the settings rather than wherever the last visit ended.
  if (!want) showConfigEdit(false);
  if (want && dialog.showModal) { if (dialog.open !== true) dialog.showModal(); }
  else if (!want && dialog.close) { if (dialog.open === true) dialog.close(); }
  toggle.setAttribute('aria-expanded', String(want));
}
// The sidebar shows one directory at a time. Two stacked lists meant a long list
// pushed the other off the bottom, so a tab row decides which is visible. The
// choice is remembered per browser tab (sessionStorage), not per browser: a
// reload keeps the list you were on, while a newly opened page starts on
// Sessions — the group list is somewhere you went, not a starting mode.
const SIDEBAR_TAB_KEY = 'pai.sidebarTab';
function sidebarTab() { return $('groups-body').hidden ? 'sessions' : 'groups'; }
function storedSidebarTab() {
  try { return sessionStorage.getItem(SIDEBAR_TAB_KEY) === 'groups' ? 'groups' : 'sessions'; } catch (_) { return 'sessions'; }
}
function applySidebarTab(tab) {
  const groups = tab === 'groups';
  $('sessions-body').hidden = groups;
  $('groups-body').hidden = !groups;
  for (const [name, active] of [['sessions', !groups], ['groups', groups]]) {
    const control = $('tab-' + name);
    if (!control) continue;
    control.setAttribute('aria-selected', String(active));
    control.classList.toggle('selected', active);
  }
  // Creating a group belongs to the group list, so the button follows the tab.
  $('open-group-create').hidden = !groups;
  try { sessionStorage.setItem(SIDEBAR_TAB_KEY, groups ? 'groups' : 'sessions'); } catch (_) {}
}
// A phone has too little height to spend on chrome. Two blocks fold there and only
// there: the session settings grid and the composer's trust switches plus the two
// occasional replies. Send and Cancel stay reachable at every width.
//
// The breakpoint is read through matchMedia rather than assumed, so JS and CSS
// cannot disagree about which layout is in force. A remembered preference wins;
// with none stored, a phone starts collapsed (that is the point) and a wide screen
// starts expanded.
const phoneQuery = typeof matchMedia === 'function' ? matchMedia('(max-width: 800px)') : null;
function phoneLayout() { return !!(phoneQuery && phoneQuery.matches); }
// The drawer's top gap is the header's measured height, not a guess: the
// stylesheet's --drawer-top is only the fallback (tests, first paint). A
// wrapped status line must not tuck tabs behind the header and a short one
// must not leave a band of empty drawer above them.
function syncDrawerTop() {
  if (typeof document === 'undefined' || typeof document.querySelector !== 'function') return;
  const header = document.querySelector('main > header');
  const root = document.documentElement;
  if (!header || !root || !root.style) return;
  const height = typeof header.getBoundingClientRect === 'function'
    ? header.getBoundingClientRect().height
    : (header.offsetHeight || 0);
  if (height > 0) setCssVar(root, '--drawer-top', Math.ceil(height) + 'px');
}
function storedChoice(key) { try { const v = localStorage.getItem(key); return v === null ? null : v === '1'; } catch (_) { return null; } }

// ── Column widths ────────────────────────────────────────────────
// Each side panel can be dragged to a width of its own. The grid reads two CSS
// variables, so a drag is one custom-property write; the clamp keeps a stray
// pointer from collapsing a panel to a sliver or swallowing the conversation.
const SIDEBAR_W_KEY = 'pai.sidebarWidth';
const ACTIVITY_W_KEY = 'pai.activityWidth';
const COLUMN_LIMITS = { sidebar: [180, 520], activity: [220, 640] };
const COLUMN_DEFAULTS = { sidebar: 300, activity: 300 };
function clampColumnWidth(side, value) {
  const [min, max] = COLUMN_LIMITS[side] || COLUMN_LIMITS.sidebar;
  const n = Math.round(Number(value));
  if (!Number.isFinite(n)) return null;
  return Math.min(max, Math.max(min, n));
}
function storedColumnWidth(side) {
  try {
    const raw = localStorage.getItem(side === 'sidebar' ? SIDEBAR_W_KEY : ACTIVITY_W_KEY);
    return raw === null ? null : clampColumnWidth(side, raw);
  } catch (_) { return null; }
}
function setCssVar(node, name, value) {
  if (!node || !node.style) return;
  // The test double gives every element a plain object for style; a real element
  // has setProperty. Writing either one keeps the helpers usable from a test.
  if (typeof node.style.setProperty === 'function') node.style.setProperty(name, value);
  else node.style[name] = value;
}
function applyColumnWidth(side, value, remember = true) {
  const w = clampColumnWidth(side, value);
  if (w === null) return null;
  setCssVar($('app'), side === 'sidebar' ? '--sidebar-w' : '--activity-w', w + 'px');
  if (remember) {
    try { localStorage.setItem(side === 'sidebar' ? SIDEBAR_W_KEY : ACTIVITY_W_KEY, String(w)); } catch (_) {}
  }
  return w;
}
function applyStoredColumnWidths() {
  for (const side of ['sidebar', 'activity']) {
    const w = storedColumnWidth(side);
    if (w !== null) applyColumnWidth(side, w, false);
  }
}
// Where a drag starts from: the width the column is showing, which is the stored
// one if there is one and the stylesheet's default otherwise.
function currentColumnWidth(side) {
  return storedColumnWidth(side) ?? COLUMN_DEFAULTS[side];
}
// The width a drag should produce for a pointer at x. Sidebar grows rightward from
// the left edge; the activity column grows leftward from the right edge, so the
// same pointer position means different widths.
function columnWidthForPointer(side, clientX, viewportWidth) {
  return side === 'sidebar' ? clientX : viewportWidth - clientX;
}
// Bind a handle to the keyboard (Arrow keys move it by 16px) and pointer events.
// The handlers are plain properties rather than addEventListener: the test double
// has no event listener registry, and a handle with no listeners would still be
// operable by keyboard.
function bindColumnResize(handle, side) {
  if (!handle) return;
  const viewport = () => (globalThis.innerWidth || document.documentElement?.clientWidth || 1280);
  const apply = x => applyColumnWidth(side, columnWidthForPointer(side, x, viewport()));
  handle.onpointerdown = event => {
    event.preventDefault();
    handle.classList.toggle('dragging', true);
    $('app')?.classList?.toggle('col-resizing', true);
    if (typeof handle.setPointerCapture === 'function' && event.pointerId !== undefined) {
      try { handle.setPointerCapture(event.pointerId); } catch (_) {}
    }
    const move = e => apply(e.clientX);
    const up = () => {
      handle.classList.toggle('dragging', false);
      $('app')?.classList?.toggle('col-resizing', false);
      globalThis.removeEventListener('pointermove', move);
      globalThis.removeEventListener('pointerup', up);
    };
    globalThis.addEventListener('pointermove', move);
    globalThis.addEventListener('pointerup', up);
  };
  handle.onkeydown = event => {
    const step = event.shiftKey ? 48 : 16;
    const current = currentColumnWidth(side);
    if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
      event.preventDefault();
      const delta = event.key === 'ArrowLeft' ? -step : step;
      // The activity column is measured from the right edge, so moving its handle
      // left widens it — the same arrow means the opposite there.
      applyColumnWidth(side, side === 'sidebar' ? current + delta : current - delta);
    } else if (event.key === 'Home') {
      event.preventDefault();
      applyColumnWidth(side, COLUMN_DEFAULTS[side]);
    }
  };
}

const COMPOSER_KEY = 'pai.composer-collapsed';
function composerCollapsed() { return $('composer').classList.contains('composer-compact'); }
// Compact is one line: the input and Send, with the caret in the row to bring the
// rest back. A class carries the state so the CSS owns which controls are optional;
// a hidden attribute per control had to be kept in step with the stylesheet.
function applyComposerCollapsed(collapsed, remember = true) {
  const compact = !!collapsed;
  $('composer').classList.toggle('composer-compact', compact);
  $('composer-options').setAttribute('aria-expanded', String(!compact));
  if (!remember) return;
  try { localStorage.setItem(COMPOSER_KEY, compact ? '1' : '0'); } catch (_) {}
}
// applyLayoutDefaults is the boot case: honour a stored composer choice, else
// fold the optional composer controls on a phone. The settings card always starts
// closed, so there is nothing to restore for it.
function applyLayoutDefaults() {
  const phone = phoneLayout();
  const storedComposer = storedChoice(COMPOSER_KEY);
  applyComposerCollapsed(storedComposer === null ? phone : storedComposer, storedComposer !== null);
  applyConfigOpen(false);
  // Wide-screen folds are remembered; a phone uses drawers, so folding there
  // would hide a panel the drawer button already controls.
  if (!phone) {
    applySidebarHidden(storedChoice(SIDEBAR_HIDDEN_KEY) === true);
    applyActivityHidden(storedChoice(ACTIVITY_HIDDEN_KEY) === true);
    applyStoredColumnWidths();
  }
}
// The scrim exists only to close a drawer on a touch screen: it is shown by the
// same media query as the drawer, and a tap is the affordance the drawer buttons
// already describe to a screen reader.
function closeDrawers() {
  $('app').classList.remove('sessions-open', 'activity-open');
  $('toggle-sessions').setAttribute('aria-expanded', 'false');
  $('toggle-activity').setAttribute('aria-expanded', 'false');
}
function drawerOpen() { return $('app').classList.contains('sessions-open') || $('app').classList.contains('activity-open'); }
// On a wide screen the side panels are columns, not drawers, so the same buttons
// fold them away to give the conversation their width. The choice is remembered
// per panel: a reader who wants the full width keeps it across reloads, and one
// who does not never notices the feature exists.
const SIDEBAR_HIDDEN_KEY = 'pai.sidebarHidden';
const ACTIVITY_HIDDEN_KEY = 'pai.activityHidden';
function sidebarHidden() { return $('app').classList.contains('sidebar-folded'); }
function activityHidden() { return $('app').classList.contains('activity-folded'); }
function applySidebarHidden(hidden) {
  $('app').classList.toggle('sidebar-folded', !!hidden);
  $('toggle-sessions').setAttribute('aria-expanded', String(!hidden));
  try { localStorage.setItem(SIDEBAR_HIDDEN_KEY, hidden ? '1' : '0'); } catch (_) {}
}
function applyActivityHidden(hidden) {
  $('app').classList.toggle('activity-folded', !!hidden);
  $('toggle-activity').setAttribute('aria-expanded', String(!hidden));
  try { localStorage.setItem(ACTIVITY_HIDDEN_KEY, hidden ? '1' : '0'); } catch (_) {}
}
// The service bar is a stable one-line header when collapsed and a bounded
// details panel when expanded. The choice is a browser preference, like the
// session list and the theme.
function storedServiceExpanded() { try { return localStorage.getItem(SERVICE_EXPANDED_KEY) === '1'; } catch (_) { return false; } }
function applyServiceExpanded(expanded) {
  serviceExpanded = !!expanded;
  const body = $('service-body');
  if (body) body.hidden = !serviceExpanded;
  const toggle = $('service-collapse');
  if (toggle) {
    toggle.setAttribute('aria-expanded', String(serviceExpanded));
    toggle.title = serviceExpanded ? 'Hide service details' : 'Show service details';
    // The harness's fake DOM has no querySelector; the caret is the only child.
    const caret = toggle.firstElementChild;
    if (caret) caret.textContent = serviceExpanded ? '▾' : '▸';
  }
  try { localStorage.setItem(SERVICE_EXPANDED_KEY, serviceExpanded ? '1' : '0'); } catch (_) {}
}
// The right panel shows one of two views of the same session: the projection of
// what would be sent (Context) or the run's activity feed (Logs). They used to
// share the panel, which pushed the log under a growing header; a tab makes the
// choice explicit, and switching to Logs follows the latest event.
function storedActivityPane() { try { return localStorage.getItem(ACTIVITY_PANE_KEY) === 'logs' ? 'logs' : 'context'; } catch (_) { return 'context'; } }
function applyActivityPane(pane) {
  const value = pane === 'logs' ? 'logs' : 'context';
  $('activity').dataset.pane = value;
  for (const name of ['context', 'logs']) {
    const tab = $('activity-tab-' + name);
    tab.setAttribute('aria-selected', String(name === value));
    tab.classList.toggle('selected', name === value);
  }
  try { localStorage.setItem(ACTIVITY_PANE_KEY, value); } catch (_) {}
  if (value === 'logs') { const pane = $('log-pane'); if (pane) pane.scrollTop = pane.scrollHeight; }
  else activityScroll();
}
async function api(path, body) {
  const options = body === undefined ? {} : { method: 'POST', headers: {'Content-Type':'application/json'}, body: JSON.stringify(body) };
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  let timer = null, response, data;
  if (controller) { options.signal = controller.signal; timer = setTimeout(() => controller.abort(), API_TIMEOUT); }
  try {
    response = await fetch('/api/' + path, options);
    data = await response.json();
  } catch (e) {
    if (e && e.name === 'AbortError') { const err = new Error('the server did not answer within ' + (API_TIMEOUT / 1000) + 's'); err.status = 0; throw err; }
    throw e;
  } finally { if (timer !== null) clearTimeout(timer); }
  if (!response.ok) { if (response.status === 401) loginNeeded(); const e = new Error(data.error || response.statusText); e.status = response.status; throw e; }
  return data;
}
// Bootstrap metadata: which user@host is serving this page. It is cosmetic, so a
// failure leaves the line hidden rather than blocking the workspace.
async function info() {
  const data = await api('info');
  const identity = typeof data.identity === 'string' ? data.identity.trim() : '';
  // The version comes from the binary on every load, so an upgraded serve shows
  // the new one without the page having to guess or cache it. Both facts share one
  // line: the sidebar's height is conversation height.
  const version = typeof data.version === 'string' ? data.version.trim() : '';
  // The host name from peers.toml is what a remote peer addresses; it is shown
  // so the operator can tell a colleague what this installation's address is.
  const host = typeof data.remote_host === 'string' ? data.remote_host.trim() : '';
  // The peer hosts this installation can reach; each session opts in to a
  // subset. The list feeds the create form and the settings card.
  remotePeersAvailable = Array.isArray(data.remote_peers) ? data.remote_peers.slice().sort() : [];
  paintCreatePeers();
  const label = $('identity');
  label.textContent = [identity, version, host ? '@' + host : ''].filter(Boolean).join(' · ');
  label.hidden = !identity && !version;
}
function query(endpoint, offset, limit = 100) { return endpoint + '?name=' + encodeURIComponent(selected) + '&offset=' + offset + '&limit=' + limit; }
// One service row's second line, shared by the first paint and a live refresh so
// the two cannot disagree about how a state is written.
function sessionStateLine(meta) {
  const label = serviceStateLabel(meta.state);
  let text = label, title = 'State: ' + label;
  if (meta.next_wake) {
    text += ' · next ' + formatWakeShort(meta.next_wake);
    title += '\nNext wake: ' + formatTimeExact(meta.next_wake);
  }
  return {text, title, state: String(meta.state || 'stored')};
}
// An unselected service row carries the same word the selected row does, in a pill
// beside the name: one vocabulary (serviceStateLabel) in both places, never a
// second translation that could disagree with the panel.
// A chat row's live worker is one of the same states, without a next wake.
// Only a live worker's state arrives from the host; a stored row has none.
function chatStateLine(meta) {
  const state = String(meta.state || '');
  const label = state === 'busy' ? 'Working'
    : state === 'starting' ? 'Starting…'
    : state === 'awaiting' ? 'Idle'
    : state === 'stopped' ? 'Stopped'
    : state === 'suspended' ? 'Idle'
    : state === 'parked' ? 'Parked'
    : '';
  return {text: label, title: label ? 'State: ' + label : '', state};
}
function shortSessionState(meta) {
  if (meta.mode !== 'service') return '';
  return serviceStateLabel(meta.state);
}
// The store keeps the state an activation ended in, so a live "Working" never
// reaches the sidebar from a rebuild alone. The host log says when that can have
// changed (an activation starting or ending, a service starting or stopping), so
// those facts refresh just the state lines: no polling, and no re-rendering of a
// list the reader may have scrolled.
let stateRefreshTimer = null;
function scheduleSessionStateRefresh() {
  if (stateRefreshTimer !== null) return;
  stateRefreshTimer = setTimeout(() => { stateRefreshTimer = null; refreshSessionStates(); }, 1200);
}
async function refreshSessionStates() {
  let page;
  try { page = await api('sessions?offset=0&limit=100'); }
  catch (_) { return; }
  const byName = new Map((page.sessions || []).map(meta => [meta.name, meta]));
  for (const row of $('sessions').children) {
    const meta = byName.get(row.dataset.name);
    if (!meta) continue;
    // The row shows the state only as a dot and a tooltip, so a live change is
    // two attributes, and the list is never rebuilt under the reader.
    const next = meta.mode === 'service' ? sessionStateLine(meta) : chatStateLine(meta);
    row.dataset.state = next.state;
    row.title = next.text ? meta.name + ' · ' + next.text : meta.name;
  }
}
async function sessions(reset = false) {
  if (reset) { sessionOffset = 0; $('sessions').replaceChildren(); }
  $('sessions-status').replaceChildren(spinner(), text('span', 'Loading sessions…'));
  let page;
  try { page = await api('sessions?offset=' + sessionOffset + '&limit=100'); }
  catch (e) { $('sessions-status').textContent = 'Could not load sessions. Please retry or reload.'; throw e; }
  if (typeof page.default_cwd === 'string') serverCwd = page.default_cwd;
  for (const meta of page.sessions || []) {
    const row = text('div', '', 'session-row');
    row.dataset.name = meta.name;
    row.classList.toggle('selected', meta.name === selected);
    row.title = meta.name;
    const button = text('button', meta.name, 'session-open');
    button.type = 'button';
    button.title = meta.name;
    button.setAttribute('aria-current', meta.name === selected ? 'page' : 'false');
    button.onclick = () => select(meta.name, meta.cwd);
    // A favorite is pinned to the top of the list. It sits on the left, where a
    // scan down the column reads the stars before the names; delete stays at the
    // far right, out of the way.
    const star = text('button', meta.starred ? '★' : '☆', 'session-star' + (meta.starred ? ' on' : ''));
    star.type = 'button';
    star.title = meta.starred ? 'Unstar this session' : 'Star this session to pin it to the top';
    star.setAttribute('aria-label', (meta.starred ? 'Unstar ' : 'Star ') + meta.name);
    star.setAttribute('aria-pressed', String(!!meta.starred));
    star.onclick = event => { event.stopPropagation(); return toggleStar(meta.name, !meta.starred); };
    const remove = text('button', '✕', 'session-delete');
    remove.type = 'button';
    remove.title = 'Delete this session';
    remove.setAttribute('aria-label', 'Delete session ' + meta.name);
    remove.onclick = event => { event.stopPropagation(); return deleteSession(meta.name); };
    row.append(star);
    row.append(button);
    row.append(remove);
    // A resident session is named in a warmer colour, and a chat session in a
    // cooler one. The live state is still worth carrying, but not as a word a
    // narrow column cannot fit: it goes in the tooltip, and the row keeps its
    // state on a data attribute for the stylesheet to colour by.
    row.dataset.mode = meta.mode === 'service' ? 'service' : 'chat';
    row.classList.toggle('resident', meta.mode === 'service');
    const line = meta.mode === 'service' ? sessionStateLine(meta) : chatStateLine(meta);
    row.dataset.state = line.state;
    row.title = line.text ? meta.name + ' · ' + line.text : meta.name;
    $('sessions').append(row);
  }
  sessionOffset += (page.sessions || []).length; $('more-sessions').hidden = sessionOffset >= page.total;
  // One list holds both kinds. A service row carries a second line with its state
  // and next wake; a chat row is just its name.
  $('sessions-status').textContent = sessionOffset ? '' : 'No saved sessions yet. Use + New session to create one.';
  if (!sessionOffset) $('sessions-status').scrollIntoView?.({block: 'nearest'});
  return page.sessions || [];
}
// The star is a list-order fact, so flipping it reloads the list: the server
// sorts favorites first, and the row must move to where that says it belongs.
async function toggleStar(name, on) {
  if (!name) return;
  try {
    await api('star', {name, starred: on});
  } catch (e) { error(e); return; }
  await sessions(true).catch(error);
}
