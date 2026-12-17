// 70-manifest — the service manifest editor (form <-> TOML)
// ── Service manifest editor ────────────────────────────────
// One editor serves create and edit. Form state is the editable draft; TOML is
// generated from it, and switching back asks the server to normalize the raw
// TOML so the two views cannot disagree about what will be saved.
function serviceEditorEl(editor, part) {
  const p = editor.prefix;
  switch (part) {
    case 'goal': return $(p + '-goal');
    // Only the edit dialog has these two: the create form shares one Role grid
    // and one working directory with the ordinary session fields, so a second
    // copy would be ambiguous the moment someone changed one of them.
    case 'role': return $(p + '-role');
    case 'workspace': return $(p + '-workspace');
    case 'watchers': return $(p + '-watchers');
    case 'add': return $(p + '-add-watcher');
    case 'form': return $(p + '-form-panel');
    case 'toml': return $(p + '-toml-panel');
    case 'tabForm': return $(p + '-tab-form');
    case 'tabToml': return $(p + '-tab-toml');
    case 'tomlInput': return editor.id === 'create' ? $('service-manifest') : $('service-manifest-edit');
    default: return null;
  }
}
function blankServiceDraft() {
  return {goal: '', role: serviceDefaultRole || '', workspace: serverCwd || '', watchers: []};
}
function serviceWatcherFromSpec(w) {
  const command = String(w && w.command || '');
  return {
    name: String(w && w.name || ''),
    kind: command.trim() ? 'command' : 'timer',
    interval: String(w && w.interval || ''),
    timeout: String(w && w.timeout || ''),
    command,
    prompt: String(w && w.prompt || ''),
    repeat_after: String(w && w.repeat_after || ''),
    priority: w && w.priority ? String(w.priority) : '',
  };
}
function serviceSpecToDraft(specText) {
  let spec = {};
  try { spec = JSON.parse(specText || '{}') || {}; } catch (_) { spec = {}; }
  return {
    goal: String(spec.goal || ''), role: String(spec.role || ''), workspace: String(spec.workspace || ''),
    watchers: Array.isArray(spec.watchers) ? spec.watchers.map(serviceWatcherFromSpec) : [],
  };
}
// JSON.stringify emits a TOML basic string for the escapes these fields use
// (quote, backslash, newline, tab, control characters).
function tomlString(value) { return JSON.stringify(String(value == null ? '' : value)); }
function serviceDraftToTOML(draft) {
  const lines = ['[service]'];
  lines.push('goal = ' + tomlString(draft.goal));
  lines.push('role = ' + tomlString(draft.role));
  lines.push('workspace = ' + tomlString(draft.workspace));
  for (const w of draft.watchers || []) {
    lines.push('', '[[watcher]]');
    lines.push('name = ' + tomlString(w.name));
    lines.push('interval = ' + tomlString(w.interval));
    if (String(w.timeout || '').trim()) lines.push('timeout = ' + tomlString(w.timeout));
    if (w.kind === 'command' && String(w.command || '').trim()) lines.push('command = ' + tomlString(w.command));
    if (String(w.prompt || '').trim()) lines.push('prompt = ' + tomlString(w.prompt));
    if (String(w.repeat_after || '').trim()) lines.push('repeat_after = ' + tomlString(w.repeat_after));
    if (String(w.priority || '').trim()) lines.push('priority = ' + String(w.priority).trim());
  }
  return lines.join('\n') + '\n';
}
function validateServiceDraft(draft) {
  if (!String(draft.goal || '').trim()) return 'Goal is required';
  if (!String(draft.role || '').trim()) return 'Role is required';
  if (!String(draft.workspace || '').trim()) return 'Workspace is required';
  if ((draft.watchers || []).length > 8) return 'At most 8 watchers are allowed';
  const seen = new Set();
  for (const w of draft.watchers || []) {
    const name = String(w.name || '').trim();
    if (!/^[a-z][a-z0-9_-]{0,40}$/.test(name)) return 'Watcher name "' + name + '" must match ^[a-z][a-z0-9_-]{0,40}$';
    if (seen.has(name)) return 'Duplicate watcher name "' + name + '"';
    seen.add(name);
    if (!String(w.interval || '').trim()) return 'Watcher "' + name + '" needs an interval';
    if (w.kind === 'command' && !String(w.command || '').trim()) return 'Watcher "' + name + '" is a command watcher, so it needs a command';
    if (String(w.priority || '').trim() && !/^\d+$/.test(String(w.priority).trim())) return 'Watcher "' + name + '" priority must be a number';
  }
  return '';
}
function serviceEditorManifest(editor) {
  if (editor.mode === 'toml') {
    const input = serviceEditorEl(editor, 'tomlInput');
    const manifest = input ? input.value : '';
    if (!manifest.trim()) throw new Error('The manifest is empty');
    return manifest;
  }
  if (!editor.draft) editor.draft = blankServiceDraft();
  const problem = validateServiceDraft(editor.draft);
  if (problem) throw new Error(problem);
  return serviceDraftToTOML(editor.draft);
}
function paintServiceRoleOptions(select, value) {
  if (!select) return;
  const roles = serviceRoles.slice();
  const current = String(value || '').trim();
  if (current && !roles.includes(current)) roles.push(current);
  if (!roles.length && (current || serviceDefaultRole)) roles.push(current || serviceDefaultRole);
  select.replaceChildren(...roles.map(role => { const option = text('option', role); option.value = role; return option; }));
  select.value = current || serviceDefaultRole || roles[0] || '';
}
function paintServiceEditorMode(editor) {
  const formMode = editor.mode !== 'toml';
  const form = serviceEditorEl(editor, 'form'), toml = serviceEditorEl(editor, 'toml');
  if (form) form.hidden = !formMode;
  if (toml) toml.hidden = formMode;
  for (const [part, active] of [['tabForm', formMode], ['tabToml', !formMode]]) {
    const tab = serviceEditorEl(editor, part);
    if (!tab) continue;
    tab.setAttribute('aria-selected', String(active));
    tab.classList.toggle('selected', active);
  }
}
function paintServiceEditor(editor) {
  if (!editor.draft) editor.draft = blankServiceDraft();
  const draft = editor.draft;
  const goal = serviceEditorEl(editor, 'goal');
  if (goal) goal.value = draft.goal || '';
  // The edit dialog owns a workspace field; the create form uses the shared
  // working-directory input, so there is nothing to paint here for it.
  const workspace = serviceEditorEl(editor, 'workspace');
  if (workspace) workspace.value = draft.workspace || '';
  const role = serviceEditorEl(editor, 'role');
  if (role) {
    paintServiceRoleOptions(role, draft.role);
    draft.role = role.value;
  } else if (editor.id === 'create') {
    // One form, one role: the radio grid above the schedule section is the
    // choice. A role that came from a manifest is pushed into that grid when it is
    // an option there, so the two views cannot disagree about what will be saved.
    if (draft.role) setSelectedRole(draft.role);
    draft.role = selectedRole() || draft.role || serviceDefaultRole || '';
  }
  renderServiceWatcherCards(editor);
  paintServiceEditorMode(editor);
}
function watcherField(label, control, className) {
  const wrap = text('label', '', className || '');
  wrap.append(text('span', label), control);
  return wrap;
}
function renderServiceWatcherCards(editor) {
  const box = serviceEditorEl(editor, 'watchers');
  if (!box || !editor.draft) return;
  box.replaceChildren();
  const watchers = editor.draft.watchers || [];
  if (!watchers.length) {
    box.append(text('p', 'No watchers. This service only wakes when you send it something.', 'muted'));
    return;
  }
  watchers.forEach((w, index) => {
    const card = text('div', '', 'watcher-card');
    const head = text('div', '', 'watcher-card-head');
    head.append(text('span', w.name || 'watcher ' + (index + 1)), text('span', w.kind === 'command' ? 'command' : 'timer', 'muted'));
    const remove = text('button', '✕', 'watcher-remove');
    remove.type = 'button';
    remove.title = 'Remove this watcher';
    remove.onclick = event => {
      if (event) event.preventDefault();
      editor.draft.watchers.splice(index, 1);
      renderServiceWatcherCards(editor);
    };
    head.append(remove);
    card.append(head);

    const name = document.createElement('input');
    name.value = w.name || ''; name.autocomplete = 'off';
    name.oninput = () => { w.name = name.value; };
    const kind = document.createElement('select');
    for (const value of ['timer', 'command']) { const option = text('option', value === 'timer' ? 'Timer' : 'Command'); option.value = value; kind.append(option); }
    kind.value = w.kind === 'command' ? 'command' : 'timer';
    kind.onchange = () => { w.kind = kind.value; if (w.kind === 'timer') w.command = ''; renderServiceWatcherCards(editor); };
    const interval = document.createElement('input');
    interval.value = w.interval || ''; interval.placeholder = '5m'; interval.autocomplete = 'off';
    interval.oninput = () => { w.interval = interval.value; };
    const priority = document.createElement('input');
    priority.type = 'number'; priority.min = '1'; priority.max = '100'; priority.placeholder = 'default';
    priority.value = w.priority || '';
    priority.oninput = () => { w.priority = priority.value; };
    const grid = text('div', '', 'watcher-card-grid');
    grid.append(watcherField('Name', name), watcherField('Type', kind), watcherField('Interval', interval), watcherField('Priority', priority));
    card.append(grid);

    if (w.kind === 'command') {
      const command = document.createElement('textarea');
      command.rows = 2; command.spellcheck = false; command.value = w.command || '';
      command.placeholder = 'scripts/check_state';
      command.oninput = () => { w.command = command.value; };
      card.append(watcherField('Command', command, 'wide'));
    }
    const prompt = document.createElement('textarea');
    prompt.rows = 2; prompt.value = w.prompt || '';
    prompt.placeholder = w.kind === 'command' ? 'Extra guidance when this probe fires' : 'What should the model do on this tick?';
    prompt.oninput = () => { w.prompt = prompt.value; };
    card.append(watcherField('Prompt', prompt, 'wide'));

    const timeout = document.createElement('input');
    timeout.value = w.timeout || ''; timeout.placeholder = '10s'; timeout.autocomplete = 'off';
    timeout.oninput = () => { w.timeout = timeout.value; };
    const repeat = document.createElement('input');
    repeat.value = w.repeat_after || ''; repeat.placeholder = 'off';
    repeat.oninput = () => { w.repeat_after = repeat.value; };
    const limits = text('div', '', 'watcher-card-grid');
    limits.append(watcherField('Timeout', timeout), watcherField('Repeat after', repeat));
    card.append(limits);
    box.append(card);
  });
}
function addServiceWatcher(editor) {
  if (!editor.draft) editor.draft = blankServiceDraft();
  const watchers = editor.draft.watchers;
  if (watchers.length >= 8) { error(new Error('At most 8 watchers are allowed')); return; }
  const used = new Set(watchers.map(w => w.name));
  let n = 1;
  while (used.has('watch-' + n)) n++;
  watchers.push({name: 'watch-' + n, kind: 'timer', interval: '5m', timeout: '', command: '', prompt: '', repeat_after: '', priority: ''});
  renderServiceWatcherCards(editor);
}
async function setServiceEditorMode(editor, mode) {
  mode = mode === 'toml' ? 'toml' : 'form';
  if (editor.mode === mode) return;
  if (mode === 'form') {
    const input = serviceEditorEl(editor, 'tomlInput');
    const text = input ? input.value : '';
    if (text.trim()) {
      const data = await api('service/normalize', {manifest: text});
      editor.draft = serviceSpecToDraft(data.spec);
      if (input) input.value = data.manifest_toml || text;
    }
  } else {
    const input = serviceEditorEl(editor, 'tomlInput');
    if (input) input.value = serviceDraftToTOML(editor.draft || blankServiceDraft());
  }
  editor.mode = mode;
  if (mode === 'form') paintServiceEditor(editor); else paintServiceEditorMode(editor);
}
function wireServiceEditor(editor) {
  const goal = serviceEditorEl(editor, 'goal'), role = serviceEditorEl(editor, 'role'), workspace = serviceEditorEl(editor, 'workspace');
  if (goal) goal.oninput = () => { if (editor.draft) editor.draft.goal = goal.value; };
  if (role) role.onchange = () => { if (editor.draft) editor.draft.role = role.value; };
  if (workspace) workspace.oninput = () => { if (editor.draft) editor.draft.workspace = workspace.value; };
  const tabForm = serviceEditorEl(editor, 'tabForm'), tabToml = serviceEditorEl(editor, 'tabToml'), add = serviceEditorEl(editor, 'add');
  if (tabForm) tabForm.onclick = () => setServiceEditorMode(editor, 'form').catch(error);
  if (tabToml) tabToml.onclick = () => setServiceEditorMode(editor, 'toml').catch(error);
  if (add) add.onclick = () => addServiceWatcher(editor);
}
function openCreateServiceEditor() {
  const editor = serviceEditors.create;
  editor.draft = blankServiceDraft();
  editor.mode = 'form';
  paintServiceEditor(editor);
  const input = serviceEditorEl(editor, 'tomlInput');
  if (input) input.value = serviceDraftToTOML(editor.draft);
}

// The create form turns into a service form when its schedule section is opened
// AND a goal is written. The goal is the signal because a service without one has
// nothing to wake for, so an opened section alone stays an ordinary session.
function wantsService() {
  const box = $('resident-fields');
  if (!box || !box.open) return false;
  return !!String($('create-service-goal').value || '').trim();
}

// Fill the manifest draft from the shared fields, so what the form shows is what
// will be sent. Called before validating or serializing on create.
function syncCreateDraft() {
  const editor = serviceEditors.create;
  if (!editor.draft) editor.draft = blankServiceDraft();
  editor.draft.goal = $('create-service-goal').value;
  editor.draft.role = selectedRole() || editor.draft.role || '';
  // One workspace field on the create form: the shared Working DIR above the
  // schedule section. A second input inside the schedule asked the same question
  // twice; the manifest's workspace is this same directory.
  editor.draft.workspace = ($('session-cwd').value.trim() || serverCwd || '');
  return editor.draft;
}

// Editing is a dialog rather than an inline box: the manifest is one text, so a
// second copy in the panel duplicated the display and left it ambiguous which
// copy Save read. The dialog seeds from the canonical TOML on open.
function openServiceEdit() {
  const view = serviceView;
  if (!view || String(view.state || '') !== 'stopped') return;
  const editor = serviceEditors.edit;
  editor.draft = serviceSpecToDraft(view.spec);
  editor.mode = 'form';
  const input = serviceEditorEl(editor, 'tomlInput');
  if (input) input.value = view.manifest_toml || serviceDraftToTOML(editor.draft);
  paintServiceEditor(editor);
  $('service-approve-edit').checked = false;
  $('edit-title').textContent = 'Edit manifest';
  showConfigEdit(true);
  const goal = serviceEditorEl(editor, 'goal');
  if (goal) goal.focus();
}
// The editor replaces the settings body inside the same card. It is not a second
// dialog: a modal <dialog> paints in the platform's top layer, so an overlay opened
// from it landed behind it, and two stacked boxes for one decision is what made
// the flow awkward in the first place.
function showConfigEdit(editing) {
  $('config-body').hidden = editing;
  $('edit-panel').hidden = !editing;
  $('config-panel').classList.toggle('editing', editing);
  if (editing && !configOpen()) applyConfigOpen(true);
}
function closeServiceEdit() { showConfigEdit(false); }

// A chat session has no service view, so nothing in the panel can be edited. This
// opens the same editor with an empty draft, pre-filled from what the session
// already is: its role and directory, which a promotion may not change once the
// session has history. Saving writes a manifest, which is what makes the session
// resident — the same write `pai service edit` performs.
function openSchedulePromotion() {
  if (!selected) return;
  const editor = serviceEditors.edit;
  editor.draft = blankServiceDraft();
  editor.draft.role = savedRole || '';
  editor.draft.workspace = savedCwd || '';
  editor.mode = 'form';
  const input = serviceEditorEl(editor, 'tomlInput');
  if (input) input.value = serviceDraftToTOML(editor.draft);
  paintServiceEditor(editor);
  $('service-approve-edit').checked = false;
  $('edit-title').textContent = 'Give this session a schedule';
  showConfigEdit(true);
  const goal = serviceEditorEl(editor, 'goal');
  if (goal) goal.focus();
}

// Demotion is the inverse of promotion: the schedule, its watchers, and queued
// work go, and the session stays an ordinary one with its transcript. It is a
// separate action because it is destructive — a running session or a group lead
// is refused by the server, and that refusal is the point.
async function demoteSchedule() {
  if (!selected) return;
  const name = selected;
  if (!confirm('Remove the schedule from "' + name + '"? Its watchers and queued events are removed; the transcript is kept.')) return;
  try {
    await api('service/demote', {name});
    toast('schedule removed; this session is a chat session again');
    await select(name);
    await sessions(true).catch(() => {});
  } catch (e) { error(e); }
}

async function serviceControl(kind) {
  if (!selected) return;
  try {
    await api('service/' + kind, {name: selected});
    await loadService();
    await loadSnapshot().catch(() => {});
    scheduleHistory();
    await sessions(true).catch(() => {});
  } catch (e) {
    error(e);
  }
}

function specOf(watcher) {
  try { return JSON.parse(watcher.spec || '{}'); } catch { return {}; }
}
// Legacy stored specs carry a text severity; the canonical form is a numeric
// priority. Show the same band for rows written before the rename.
const legacyPriorities = {low: 40, info: 50, medium: 60, high: 70, critical: 79};
function watcherPriorityOf(spec) {
  if (spec.priority) return spec.priority;
  const severity = String(spec.severity || '').toLowerCase();
  // "info" was the old default label; the kind chooses its band.
  if (severity === 'info') return spec.command ? 50 : 30;
  return legacyPriorities[severity] || 0;
}
// last_state is the watcher's probe document; show what it means rather than the
// raw JSON. reported+acknowledged is the useful pair: a fire the model has not
// handled is still open, and a handled one is closed until the condition ends.
function humanizeWatcherState(w) {
  if (w.last_error) return w.last_error;
  const raw = String(w.last_state || '').trim();
  if (!raw) return '';
  let st;
  try { st = JSON.parse(raw); } catch { return raw; }
  if (!st || typeof st !== 'object') return raw;
  const stamp = seconds => formatWakeShort(new Date(Number(seconds) * 1000).toISOString());
  const parts = [];
  if (st.error) parts.push('error: ' + st.error);
  if (st.reported) {
    parts.push(st.acknowledged ? 'handled' : 'open');
    if (st.fired) parts.push('fired ' + stamp(st.fired));
    if (st.acknowledged && st.handled) parts.push('handled ' + stamp(st.handled));
  }
  return parts.join(' · ') || (Object.keys(st).length ? raw : '');
}
// A command probe runs only after it is granted. When the manifest was not
// pre-approved and the command name is not trusted, the probe asks with the same
// confirmation card a chat tool call uses; there is no separate panel grant.
function paintService() {
  const panel = $('service-panel');
  // The bar exists only for a selected service. It is never hidden by a failed
  // refresh: a stable bar with an explanation beats one that blinks in and out.
  // The bar is about the open session, so it follows the session's kind. A group
  // view covers the conversation, including this bar: leaving it up showed that
  // service's watchers and manifest inside a group that has neither.
  const visible = !(groupName || selectedMode !== 'service' || !selected);
  const restore = $('toggle-service');
  if (restore) {
    restore.hidden = !(visible && serviceHidden);
    restore.setAttribute('aria-expanded', String(!serviceHidden));
  }
  if (!visible || serviceHidden) { panel.hidden = true; controls(); return; }
  panel.hidden = false;

  const badge = $('service-state');
  const toggle = $('service-toggle');
  const view = serviceView;
  if (!view) {
    badge.textContent = serviceError ? 'Service' : 'Loading…';
    badge.dataset.state = serviceError ? 'stored' : 'loading';
    badge.title = serviceError || '';
    $('service-next').textContent = '';
    $('service-error').textContent = serviceError || '';
    $('service-error').hidden = !serviceError;
    $('service-watchers').replaceChildren();
    $('service-queue').replaceChildren();
    $('service-manifest-view').textContent = '';
    if (toggle) toggle.hidden = true;
    $('service-edit').hidden = true;
    closeServiceEdit();
    controls();
    return;
  }

  const state = String(view.state || 'stored');
  badge.textContent = serviceStateLabel(state);
  badge.dataset.state = state;
  // The last report already exists as a transcript card. Keep it in the badge
  // tooltip for detail without painting a second copy above the conversation.
  badge.title = view.status || '';
  $('service-next').textContent = state === 'stopped'
    ? 'not scheduled'
    : view.next_wake ? 'next wake ' + formatTimeExact(view.next_wake) : 'waiting for an event';
  $('service-error').textContent = view.error || '';
  $('service-error').hidden = !view.error;

  if (toggle) {
    const stopped = state === 'stopped';
    toggle.textContent = stopped ? '▶ Start' : '■ Stop';
    toggle.title = stopped ? 'Resume this service' : 'Stop scheduling this service';
    toggle.dataset.action = stopped ? 'start' : 'stop';
    toggle.hidden = false;
  }

  const box = $('service-watchers');
  box.replaceChildren();
  const watchers = view.watchers || [];
  if (!watchers.length) {
    box.append(text('p', 'No watchers: this service only wakes when you send it something.', 'muted'));
  } else {
    const head = text('div', '', 'watcher-head');
    for (const label of ['Watcher', 'Schedule', 'Last run', 'Next run', 'State']) head.append(text('span', label));
    box.append(head);
  }
  for (const w of watchers) {
    const spec = specOf(w);
    const row = text('div', '', 'watcher-row');
    const label = w.name;
    const name = text('span', label, 'watcher-name');
    name.title = spec.command ? spec.command : (spec.prompt ? spec.prompt : label);
    row.append(name);
    const schedule = [spec.command ? 'command' : 'timer', spec.interval].filter(Boolean).join(' · ');
    const priority = watcherPriorityOf(spec);
    row.append(text('span', priority ? schedule + ' · p' + priority : schedule, 'watcher-meta'));
    const last = formatTimeExact(w.last_run), next = formatTimeExact(w.next_run);
    const lastNode = text('span', last || '—', 'watcher-times');
    if (last) lastNode.title = 'Last run: ' + last;
    row.append(lastNode);
    const nextNode = text('span', next || '—', 'watcher-times');
    if (next) nextNode.title = 'Next run: ' + next;
    row.append(nextNode);
    const detail = humanizeWatcherState(w);
    const tail = text('span', detail || '—', 'watcher-state');
    if (detail.length > 160) tail.title = detail;
    if (w.last_error) tail.classList.toggle('error', true);
    row.append(tail);
    box.append(row);
  }

  const queue = $('service-queue');
  queue.replaceChildren();
  const queued = view.queue || [];
  // The queue is the one place a chain is visible: an instruction fans out as
  // mail, so the trace is what lets an operator read one chain instead of a list.
  const shown = focusTrace ? queued.filter(ev => ev.trace === focusTrace) : queued;
  if (!queued.length) {
    queue.append(text('p', 'Queue empty: nothing is waiting for this session.', 'muted'));
  } else {
    if (focusTrace) {
      const bar = text('div', '', 'queue-focus');
      bar.append(text('span', 'trace ' + focusTrace, 'queue-trace-label'));
      const clear = text('button', 'show all', 'queue-trace-clear');
      clear.type = 'button';
      clear.onclick = () => { focusTrace = ''; paintService(); };
      bar.append(clear);
      queue.append(bar);
    }
    const head = text('div', '', 'queue-head');
    for (const label of ['Class', 'Priority', 'Source', 'Trace', 'Queued', 'Tries', 'Detail']) head.append(text('span', label));
    queue.append(head);
    if (!shown.length) queue.append(text('p', 'Nothing queued for trace ' + focusTrace + '.', 'muted'));
  }
  for (const ev of shown) {
    const row = text('div', '', 'queue-row');
    const dead = ev.state === 'dead';
    const cls = text('span', (ev.class || 'event') + (dead ? ' · dead' : ''), 'queue-class');
    if (dead) cls.classList.toggle('error', true);
    row.append(cls);
    row.append(text('span', ev.priority ? 'p' + ev.priority : '—', 'queue-priority'));
    row.append(text('span', ev.source || '—', 'queue-source'));
    // A trace cell is a filter: clicking it narrows the queue to the chain the
    // message belongs to, and the bar above the table clears it again.
    const trace = text('span', ev.trace ? ev.trace + (ev.hops > 1 ? '·' + ev.hops : '') : '—', 'queue-trace');
    if (ev.trace) {
      trace.title = 'trace ' + ev.trace + (ev.hops ? ', hop ' + ev.hops : '') + ' — click to show only this chain';
      trace.dataset.trace = ev.trace;
      trace.onclick = () => { focusTrace = ev.trace; paintService(); };
    }
    row.append(trace);
    row.append(text('span', formatTimeExact(ev.at) || '—', 'queue-time'));
    row.append(text('span', ev.attempts ? String(ev.attempts) : '—', 'queue-attempts'));
    const detail = String(ev.payload || '').replace(/\s+/g, ' ').trim() || ev.kind || '—';
    const tail = text('span', detail.length > 120 ? detail.slice(0, 119) + '…' : detail, 'queue-detail');
    if (detail.length > 120) tail.title = detail;
    row.append(tail);
    queue.append(row);
  }

  let manifest = view.spec || '';
  try { manifest = JSON.stringify(JSON.parse(manifest), null, 2); } catch { /* show it raw */ }
  $('service-manifest-view').textContent = manifest || 'No manifest.';

  // The manifest is editable only while stopped: a live service would race its
  // next activation. An open dialog closes if the service starts underneath it.
  const stopped = state === 'stopped';
  $('service-edit').hidden = !stopped || !view.manifest_toml;
  if (!stopped) closeServiceEdit();
  controls();
}
