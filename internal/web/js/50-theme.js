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
  if (want && dialog.showModal) { if (dialog.open !== true) dialog.showModal(); }
  else if (!want && dialog.close) { if (dialog.open === true) dialog.close(); }
  toggle.setAttribute('aria-expanded', String(want));
}
// The session list collapses on demand, for the same reason and with the same
// browser-local memory: the sidebar may grow more sections later.
function sessionsCollapsed() { return !!$('sessions-body').hidden; }
function applySessionsCollapsed(collapsed) {
  $('sessions-body').hidden = collapsed;
  const toggle = $('toggle-sessions-list');
  toggle.setAttribute('aria-expanded', String(!collapsed));
  toggle.setAttribute('aria-label', collapsed ? 'Expand session list' : 'Collapse session list');
  try { localStorage.setItem(SESSIONS_COLLAPSED_KEY, collapsed ? '1' : '0'); } catch (_) {}
}
function storedSessionsCollapsed() { try { return localStorage.getItem(SESSIONS_COLLAPSED_KEY) === '1'; } catch (_) { return false; } }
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
function storedChoice(key) { try { const v = localStorage.getItem(key); return v === null ? null : v === '1'; } catch (_) { return null; } }

const COMPOSER_KEY = 'pai.composer-collapsed';
function composerCollapsed() { return !!$('composer-trust').hidden; }
function applyComposerCollapsed(collapsed, remember = true) {
  const hide = !!collapsed && phoneLayout();
  for (const id of ['composer-trust', 'apply-plan', 'steer']) {
    const node = $(id);
    if (node) node.hidden = hide;
  }
  $('composer-options').setAttribute('aria-expanded', String(!hide));
  if (!remember) return;
  try { localStorage.setItem(COMPOSER_KEY, collapsed ? '1' : '0'); } catch (_) {}
}
// applyLayoutDefaults is the boot case: honour a stored composer choice, else
// fold the optional composer controls on a phone. The settings card always starts
// closed, so there is nothing to restore for it.
function applyLayoutDefaults() {
  const phone = phoneLayout();
  const storedComposer = storedChoice(COMPOSER_KEY);
  applyComposerCollapsed(storedComposer === null ? phone : storedComposer, storedComposer !== null);
  applyConfigOpen(false);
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
  const label = $('identity');
  label.textContent = identity;
  label.hidden = !identity;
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
  try { page = await api('sessions?offset=0&limit=100&mode=' + sessionMode); }
  catch (_) { return; }
  const byName = new Map((page.sessions || []).map(meta => [meta.name, meta]));
  for (const row of $('sessions').children) {
    const meta = byName.get(row.dataset.name);
    if (!meta || meta.mode !== 'service') continue;
    let line = null;
    for (const node of row.children) {
      if (node.className === 'session-state') { line = node; break; }
    }
    if (!line) continue;
    const next = sessionStateLine(meta);
    if (line.textContent === next.text) continue;
    line.textContent = next.text;
    line.title = next.title;
    line.dataset.state = next.state;
  }
}
async function sessions(reset = false) {
  if (reset) { sessionOffset = 0; $('sessions').replaceChildren(); }
  $('sessions-status').replaceChildren(spinner(), text('span', 'Loading sessions…'));
  let page;
  try { page = await api('sessions?offset=' + sessionOffset + '&limit=100&mode=' + sessionMode); }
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
    const remove = text('button', '✕', 'session-delete');
    remove.type = 'button';
    remove.title = 'Delete this session';
    remove.setAttribute('aria-label', 'Delete session ' + meta.name);
    remove.onclick = event => { event.stopPropagation(); return deleteSession(meta.name); };
    row.append(button);
    row.append(remove);
    if (meta.mode === 'service') {
      // Two lines in a narrow column: name on top, then state and the next wake
      // in one muted line. The short vocabulary matches the header.
      const line = sessionStateLine(meta);
      const state = text('span', line.text, 'session-state');
      state.dataset.state = line.state;
      state.title = line.title;
      row.append(state);
    }
    $('sessions').append(row);
  }
  sessionOffset += (page.sessions || []).length; $('more-sessions').hidden = sessionOffset >= page.total;
  $('sessions-status').textContent = sessionOffset ? '' : (sessionMode === 'service' ? 'No services yet. Create one to run on its own schedule.' : 'No saved sessions yet. Create a named session above.');
  return page.sessions || [];
}
