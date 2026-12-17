// 60-service — the resident-service view and its status line
// ── Sidebar mode and the service view ──────────────────────
function validMode(mode) { return mode === 'service' ? 'service' : 'chat'; }

// The service bar can be hidden outright from its own head; the header's 🔍
// button (near the settings gear) restores it. The choice is stored locally so
// a session with an idle/stuck service can keep the bar out of the way.
function setServiceHidden(hidden) {
  serviceHidden = !!hidden;
  try { localStorage.setItem(SERVICE_HIDDEN_KEY, serviceHidden ? '1' : '0'); } catch (_) {}
  paintService();
}

// One list, so the sidebar has no mode. The service areas follow the session that
// is open, not a tab: a service row shows its state, and opening it reveals the
// panel however the reader got there.
function applyModeUI() {
  const service = selectedMode === 'service';
  $('sessions').setAttribute('aria-label', 'Sessions');
  if (!service) {
    $('service-panel').hidden = true;
    $('toggle-service').hidden = true;
    serviceView = null; serviceError = '';
  } else { paintService(); if (selected) loadService().catch(() => {}); }
  if (!selected) {
    $('title').textContent = 'Select or create a session';
    paintEmpty();
  }
}

function paintEmpty() {
  if (selected) return;
  const empty = text('div', '', 'empty');
  empty.append(text('h3', 'Best partner, PAI!'), text('p', 'Open a named session to start working with PAI. A service run on its own schedule shows its state in this list.'));
  $('history').replaceChildren(empty);
}

// The dashboard paths carry the sidebar mode, matching the rule that the URL is
// the only authority for what the page shows.
// One dashboard, one list. The old /dashboard/service URL still routes here so a
// bookmark from the tabbed sidebar keeps working.
function dashboardPath() { return '/dashboard'; }
function routeFromURL() {
  const path = globalThis.location.pathname || '/';
  const match = path.match(/^\/session\/([^/]+)$/);
  if (match) {
    try { return { name: decodeURIComponent(match[1]) }; } catch { return { name: '' }; }
  }
  return { mode: /^\/dashboard\/service\/?$/.test(path) ? 'service' : 'chat' };
}

async function loadService() {
  if (!selected || selectedMode !== 'service') { serviceView = null; serviceError = ''; paintService(); return; }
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
    // Promotion changes the session's kind. Reloading it re-reads the snapshot,
    // which carries the new mode, so the panel and the row's state line describe
    // the session it now is instead of the chat session it was.
    const promoted = selectedMode !== 'service';
    closeServiceEdit();
    if (promoted) {
      await select(name);
      await sessions(true).catch(() => {});
      toast('schedule added; the session is resident now');
      return;
    }
    serviceView = view;
    paintService();
    toast('manifest saved; start the service to apply it');
    await sessions(true).catch(() => {});
  } catch (err) {
    error(err);
  }
}
