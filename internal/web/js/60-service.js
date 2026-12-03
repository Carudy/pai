// 60-service — the resident-service view and its status line
// ── Sidebar mode and the service view ──────────────────────
function validMode(mode) { return mode === 'service' ? 'service' : 'chat'; }

function applyModeUI() {
  const service = sessionMode === 'service';
  $('tab-chat').setAttribute('aria-selected', String(!service));
  $('tab-service').setAttribute('aria-selected', String(service));
  $('tab-chat').classList.toggle('selected', !service);
  $('tab-service').classList.toggle('selected', service);
  $('sessions').setAttribute('aria-label', service ? 'Services' : 'Chat sessions');
  if (!service) { $('service-panel').hidden = true; serviceView = null; serviceError = ''; }
  else { paintService(); if (selected) loadService().catch(() => {}); }
  if (!selected) {
    $('title').textContent = service ? 'Select or create a service' : 'Select or create a session';
    paintEmpty();
  }
}

function setMode(mode, { url = true, load = true } = {}) {
  sessionMode = validMode(mode);
  applyModeUI();
  if (url && !selected) setDashboardURL(sessionMode, false);
  if (load) sessions(true).catch(error);
}

function paintEmpty() {
  if (selected) return;
  const empty = text('div', '', 'empty');
  if (sessionMode === 'service') {
    empty.append(text('h3', 'Resident services'), text('p', 'A service wakes on its own schedule, probes the world, and reports only when something changed. Select one to inspect it, or create one above.'));
  } else {
    empty.append(text('h3', 'Best partner, PAI!'), text('p', 'Open a named session to start working with PAI.'));
  }
  $('history').replaceChildren(empty);
}

// The dashboard paths carry the sidebar mode, matching the rule that the URL is
// the only authority for what the page shows.
function dashboardPath(mode) { return validMode(mode) === 'service' ? '/dashboard/service' : '/dashboard'; }
function routeFromURL() {
  const path = globalThis.location.pathname || '/';
  const match = path.match(/^\/session\/([^/]+)$/);
  if (match) {
    try { return { name: decodeURIComponent(match[1]) }; } catch { return { name: '' }; }
  }
  return { mode: /^\/dashboard\/service\/?$/.test(path) ? 'service' : 'chat' };
}

async function loadService() {
  if (!selected || sessionMode !== 'service') { serviceView = null; serviceError = ''; paintService(); return; }
  const request = ++serviceRequest, name = selected;
  try {
    const view = await api('service?name=' + encodeURIComponent(name));
    if (request !== serviceRequest || selected !== name) return;
    serviceView = view;
    serviceError = '';
    paintService();
  } catch (e) {
    if (request !== serviceRequest) return;
    // A missing view must not make the bar vanish: it stays with an explanation.
    if (e.status === 404) {
      serviceView = null;
      serviceError = 'No service view. The session may have been deleted.';
      paintService();
      return;
    }
    error(e);
    if (!serviceView) { serviceError = e.message || 'Could not load the service view'; paintService(); }
  }
}
function scheduleService() { clearTimeout(serviceTimer); serviceTimer = setTimeout(() => { loadService().catch(() => {}); }, 400); }

// Stop or start the open service. The server persists the state, so the view and
// the scheduler agree immediately; history is refreshed because stopping retires
// the live runtime.
// Save a stopped service's manifest. The server re-validates and reconciles the
// watcher set; the page only refreshes what it read back. The editor may be in
// Form mode (serialized to TOML here) or raw TOML mode (sent unchanged).
async function saveServiceManifest(e) {
  if (e) e.preventDefault();
  if (!selected) return;
  let manifest;
  try { manifest = serviceEditorManifest(serviceEditors.edit); }
  catch (err) { error(err); return; }
  const name = selected;
  try {
    const view = await api('service/edit', {name, manifest, approve_commands: $('service-approve-edit').checked});
    if (selected !== name) return;
    serviceView = view;
    closeServiceEdit();
    paintService();
    toast('manifest saved; start the service to apply it');
    await sessions(true).catch(() => {});
  } catch (err) {
    error(err);
  }
}
