// 150-streams — the activity feed and the host diagnostics log
// ── Activity feed ───────────────────────────────────────────
// The right panel logs only context-lifecycle events — what changes the prompt the
// model sees (reasoning, compaction, context notices). Tools and run progress
// drive the conversation and the run indicator instead of this panel.
const contextEventTypes = new Set(['output']);
// The card's heading says what kind of context note this is. The raw event type
// ("output") described the transport, not the fact: most notes are compactions.
function noteHeading(type, data) {
  if (type === 'output') {
    const text = typeof data === 'string' ? data : JSON.stringify(data ?? '');
    if (/compact/i.test(text)) return 'Compaction';
    if (/^project instructions:/i.test(text)) return 'Project instructions';
    return 'Note';
  }
  return type.replaceAll('_', ' ');
}
function activity(event) {
  const type = event.type, data = event.data;
  // Phased snapshots are authoritative even when event output is stale.
  if (!event.snapshot?.phase) {
  if (['done','terminate','stopped','ask','prompt','awaiting'].includes(type) && !pendingID) stopRunProgress();
  else if (runTimer !== null) {
    if (type === 'tool_call') {
      const name = String(data?.Name || 'tool').replace(/[\x00-\x1f\x7f]/g, '').slice(0, 48);
      runPhase('Running ' + name + '…', true);
    } else if (['reasoning','output','tool_result'].includes(type)) runPhase('Thinking…', type === 'tool_result');
  }
  }
  if (type === 'reasoning') {
    // While the model thinks, the block streams into the inline preview card.
    // flushReasoning collapses it into the transcript flow when a step ends.
    currentStep = null; thinking = (thinking + String(data)).slice(-liveTextLimit);
    const reasoningEl = $('reasoning-text');
    const followReasoning = reasoningAtBottom(reasoningEl);
    reasoningEl.textContent = thinking; showReasoning();
    pinReasoning(reasoningEl, followReasoning);
    return;
  }
  if (type !== 'notice' && type !== 'snapshot') flushReasoning();
  if (contextEventTypes.has(type)) {
    const streaming = ['tool_output','output'].includes(type);
    if (!streaming || liveType !== type || !liveCard) {
      liveCard = text('article', '', 'activity-card');
      liveCard.append(text('div', noteHeading(type, data), 'card-heading'), text('pre', ''));
      $('live-progress').append(liveCard); liveText = ''; liveType = type;
      $('notes-widget').hidden = false;
      while ($('live-progress').children.length > activityLimit) $('live-progress').firstElementChild.remove();
    }
    liveText = (liveText + (typeof data === 'string' ? data : JSON.stringify(data, null, 2))).slice(-liveTextLimit);
    liveCard.lastElementChild.textContent = liveText;
    liveCard.lastElementChild.scrollTop = liveCard.lastElementChild.scrollHeight;
    activityScroll();
  }
  if (type === 'tool_call') {
    currentStep = {call:data, floor:Math.max(0, historyTotal - 1), output:'', result:null};
    liveSteps.push(currentStep); if (liveSteps.length > 100) liveSteps.shift(); scheduleHistory();
  } else if (type === 'tool_output' && currentStep) { currentStep.output = (currentStep.output + String(data)).slice(-liveTextLimit); streamStepOutput(currentStep); }
  else if (type === 'tool_result' && currentStep) { currentStep.result = data; scheduleHistory(); }
  else if (type === 'notice') toast(typeof data === 'string' ? data : String(data));
  else if (['done','terminate','ask','user'].includes(type)) scheduleHistory();
  else if (type !== 'output') return;
}
// ── Host diagnostics (Logs tab) ─────────────────────────────
// `pai serve --debug-log` and this pane read the same stream: probe verdicts,
// scheduler decisions, model usage. It is global rather than per-session because
// each line already names its session, and one page-wide stream outlives session
// switches. There is no replay, matching the CLI, which also starts at launch.
function connectDiagnostics() {
  if (typeof EventSource !== 'function' || diagnosticsStream) return;
  diagnosticsStream = new EventSource('/api/diagnostics');
  // Until the first fact arrives the pane is empty, so it is also where a
  // connection problem is visible; after that the lines speak for themselves.
  diagnosticsStream.onopen = () => diagnosticNote('Connected. Host events appear here as they happen.');
  diagnosticsStream.onerror = () => diagnosticNote('Host log connection lost; retrying…');
  diagnosticsStream.onmessage = event => {
    let diagnostic;
    try { diagnostic = JSON.parse(event.data); } catch (_) { return; }
    appendDiagnostic(diagnostic);
    // Only the facts that can change a session's state: an activation starting or
    // ending, or a service being started, stopped, created, or edited.
    if (diagnostic && (diagnostic.kind === 'activation' || diagnostic.kind === 'service' || diagnostic.kind === 'session')) scheduleSessionStateRefresh();
  };
}
function diagnosticNote(message) {
  const note = $('diagnostics-empty'), host = $('diagnostics');
  if (note && host && !host.children.length) note.textContent = message;
}
function disconnectDiagnostics() {
  if (!diagnosticsStream) return;
  diagnosticsStream.close();
  diagnosticsStream = null;
}
// One line, one fact: whitespace and terminal controls collapse so a probe's
// multi-line output cannot break the log's shape or inject formatting.
function diagnosticField(value) {
  return String(value == null ? '' : value)
    .replace(/\s+/g, ' ')
    .replace(/[\u0000-\u001f\u007f\u200b-\u200f\u202a-\u202e]/g, '')
    .trim();
}
function diagnosticTime(value) {
  const d = new Date(value);
  if (isNaN(d.getTime()) || d.getFullYear() <= 1) return '';
  return formatTimeExact(value).replace(' ', 'T');
}
// Keep this in step with cli.serveDiagnosticLine: the CLI and the browser should
// read the same way, but each adapter owns its own rendering.
function diagnosticLine(d) {
  const kind = diagnosticField(d.kind), outcome = diagnosticField(d.outcome), detail = diagnosticField(d.detail);
  const parts = [diagnosticTime(d.time) || '-', '[' + diagnosticField(d.session) + ']'];
  if (kind === 'watcher') {
    parts.push('watcher <' + diagnosticField(d.subject) + '>:');
    if (['fired', 'quiet', 'held'].includes(outcome)) {
      parts.push('result ' + JSON.stringify(detail) + ', ' + (outcome === 'fired' ? 'triggered' : 'not triggered'));
      if (d.reason) parts.push('(' + diagnosticField(d.reason) + ')');
    } else {
      parts.push(outcome + (detail ? ': ' + detail : ''));
    }
  } else {
    parts.push(kind);
    if (d.subject) parts.push(diagnosticField(d.subject));
    if (outcome) parts.push(outcome);
  }
  let line = parts.join(' ');
  if (kind !== 'watcher' && detail) line += ': ' + detail;
  const next = diagnosticTime(d.next);
  if (next) line += ', next ' + next.slice(-8);
  return line.length > 600 ? line.slice(0, 599) + '…' : line;
}
function appendDiagnostic(d) {
  const host = $('diagnostics');
  if (!host) return;
  const pane = $('log-pane');
  // Follow the tail only when the reader is already there, so scrolling back to
  // compare two probes is not undone by the next quiet check.
  const follow = !pane || pane.scrollTop + pane.clientHeight >= pane.scrollHeight - 40;
  const line = text('div', diagnosticLine(d), 'log-line');
  line.dataset.kind = diagnosticField(d.kind);
  if (d.outcome) line.dataset.outcome = diagnosticField(d.outcome);
  host.append(line);
  const empty = $('diagnostics-empty');
  if (empty) empty.hidden = true;
  while (host.children.length > DIAGNOSTIC_LIMIT) host.firstElementChild.remove();
  if (follow && pane) pane.scrollTop = pane.scrollHeight;
}
// Presentation only: never feed these segments back into execution or copying.
function shellSegments(command) {
  const segments = []; let start = 0, quote = '', escaped = false, depth = 0;
  for (let i = 0; i < command.length; i++) {
    const c = command[i];
    if (escaped) { escaped = false; continue; }
    if (c === '\\' && quote !== "'") { escaped = true; continue; }
    if (quote) { if (c === quote) quote = ''; continue; }
    if (c === "'" || c === '"' || c === '`') { quote = c; continue; }
    if (c === '(') { depth++; continue; }
    if (c === ')') { if (!depth) return [command]; depth--; continue; }
    if (depth || !['&', '|', ';'].includes(c)) continue;
    // Redirections and case terminators are not command-chain operators.
    if ((c === '|' || c === '&') && command[i - 1] === '>') continue;
    // A lone & backgrounds what precedes it, so like the trust parser's split it
    // separates the chain; &> is a redirection, not an operator.
    if (c === '&' && command[i + 1] === '>') continue;
    if (c === ';' && (command[i + 1] === ';' || command[i - 1] === ';')) return [command];
    const end = i + ((c === '&' || c === '|') && command[i + 1] === c ? 2 : c === '|' && command[i + 1] === '&' ? 2 : 1);
    segments.push(command.slice(start, end).trim()); start = end; i = end - 1;
  }
  if (quote || escaped || depth || command.includes('<<')) return [command];
  segments.push(command.slice(start).trim());
  return segments.every(Boolean) ? segments : [command];
}
function flushReasoning() {
  // The finished block goes to the top of the context panel's reasoning widget,
  // newest first. The log itself is re-rendered from the array so both orders
  // and the bound live in one place, and the streaming preview clears.
  if (thinking) {
    reasoningLog.unshift({text: thinking, at: Date.now()});
    while (reasoningLog.length > activityLimit) reasoningLog.pop();
    renderReasoningLog();
  }
  clearReasoning();
}
// A clock for the reasoning log: the panel is newest-first, so a reader needs to
// know which block came when without a date. HH:MM:SS.
function formatClock(ms) {
  const d = new Date(ms);
  if (isNaN(d.getTime())) return '';
  const pad = n => String(n).padStart(2, '0');
  return pad(d.getHours()) + ':' + pad(d.getMinutes()) + ':' + pad(d.getSeconds());
}
// The first line of a reasoning block, cut to what fits a summary row. The text is
// the model's scratchpad, so this is a label for the block, never a claim about it:
// the full text is one click away and is what the reader opens for.
const reasoningPreviewLimit = 64;
function reasoningPreview(value) {
  const first = String(value || '').split('\n').find(line => line.trim()) || '';
  const clean = first.replace(/\s+/g, ' ').trim();
  if (!clean) return '(no text)';
  return clean.length > reasoningPreviewLimit ? clean.slice(0, reasoningPreviewLimit - 1) + '…' : clean;
}
function renderReasoningLog() {
  const host = $('reasoning-log');
  host.replaceChildren();
  for (const entry of reasoningLog) {
    const block = document.createElement('details');
    block.className = 'reasoning-block';
    block.title = 'Reasoning at ' + formatClock(entry.at);
    // A collapsed block shows what it was about: the first stretch of its first
    // line, so a reader can tell two thoughts apart without opening either. The
    // widget heading already says "Reasoning", so the summary is that snippet and
    // the clock, with the clock right-aligned.
    const summary = text('summary', '', 'reasoning-summary');
    summary.append(
      text('span', reasoningPreview(entry.text), 'reasoning-preview-text'),
      text('span', formatClock(entry.at), 'reasoning-clock'));
    block.append(summary, text('pre', entry.text));
    host.append(block);
  }
  const ctx = $('reasoning-widget');
  host.hidden = reasoningLog.length === 0;
  ctx.hidden = reasoningLog.length === 0 && thinking === '';
  $('reasoning-status').textContent = thinking ? 'thinking…' : 'done';
}
function clearReasoning() {
  thinking = ''; $('reasoning-text').textContent = ''; $('reasoning-preview').hidden = true; $('reasoning-preview').open = false;
  renderReasoningLog();
}
function clearReasoningLog() {
  reasoningLog = []; thinking = ''; renderReasoningLog();
}
// The new-session role is a radio grid, so every choice is visible at once
// instead of hidden behind a dropdown.
function roleChoice(role) {
  const option = text('label', '', 'role-option');
  const input = document.createElement('input');
  input.type = 'radio'; input.name = 'new-session-role'; input.value = role;
  option.append(input, text('span', role));
  return option;
}
function selectedRole() {
  const chosen = [...$('session-role').children].map(option => option.children[0]).find(input => input && input.checked);
  return chosen ? chosen.value : '';
}
function setSelectedRole(role) {
  if (!role) return;
  const group = $('session-role');
  const known = [...group.children].some(option => option.children[0] && option.children[0].value === role);
  // A role that came from a manifest may not be one of the configured roles. It is
  // still the role the session will be created with, so the grid has to show it:
  // leaving every radio unselected made the form claim a choice it was not making.
  if (!known) group.append(roleChoice(role));
  for (const option of group.children) if (option.children[0]) option.children[0].checked = option.children[0].value === role;
}
async function roles() {
  const data = await api('roles');
  const option = role => { const node = text('option', role); node.value = role; return node; };
  const group = $('session-role'), previous = selectedRole();
  group.replaceChildren(...data.roles.map(roleChoice));
  setSelectedRole(data.roles.includes(previous) ? previous : data.default_role);
  serviceRoles = Array.isArray(data.roles) ? data.roles.slice() : [];
  serviceDefaultRole = data.default_role || '';
  // The header role control switches an existing session's role.
  const header = $('session-role-select');
  const draft = roleDirty ? header.value : '';
  header.replaceChildren(...data.roles.map(option));
  header.value = data.roles.includes(draft || savedRole) ? (draft || savedRole) : '';
  for (const editor of Object.values(serviceEditors)) {
    if (!editor.draft) continue;
    const select = serviceEditorEl(editor, 'role');
    paintServiceRoleOptions(select, editor.draft.role);
    if (select) editor.draft.role = select.value;
  }
  controls();
}
async function applyRole(e) {
  e.preventDefault();
  const role = $('session-role-select').value;
  if (!selected || !role || role === savedRole) return;
  const name = selected;
  try {
    await api('role', {name, role});
    if (selected !== name) return;
    roleDirty = false;
    await loadSnapshot();
    await refreshHistory();
  } catch (err) { error(err); }
}
async function renameSession(e) {
  if (e && typeof e.preventDefault === 'function') e.preventDefault();
  if (!selected || sessionBusy) return;
  const name = selected;
  const next = ($('session-rename').value || '').trim();
  if (!next || next === name) return;
  try {
    const meta = await api('rename', {name, new_name: next});
    nameDirty = false;
    await sessions(true);
    // A rename refines the page the reader is on, so it replaces that history
    // entry instead of adding one pointing at the old name.
    await select(meta.name || next, undefined, true);
  } catch (err) { error(err); }
}
let creating = false;
async function createSession(e) {
  e.preventDefault(); if (creating) return;
  const name = $('session-name').value.trim(), cwd = $('session-cwd').value.trim();
  if (!name) { error(new Error('Enter a session name')); return; }
  if (/[\x00-\x1f\x7f]/.test(cwd)) { error(new Error('Working directory must not contain control characters')); return; }
  // One form, two resources. The schedule section decides which, and the server
  // validates either way: a service manifest has its own required fields.
  if (wantsService()) { await createResident(name); return; }
  const model = normalizeModel($('create-model').value), reasoning = $('create-reasoning').value;
  // Omit unset settings so the request stays the older {name, working_dir, role}
  // shape and the server keeps its configured defaults.
  const body = {name, working_dir:cwd, role:selectedRole()};
  const peers = selectedCreatePeers();
  if (peers.length) body.remote_peers = peers;
  if (model) body.model = model;
  if (reasoning) body.reasoning = reasoning;
  const version = generation;
  creating = true; $('create-session').disabled = true; $('error').textContent = '';
  try {
    const meta = await api('create', body);
    closeCreate();
    await sessions(true);
    if (version === generation) await select(meta.name, meta.cwd);
  } catch (err) { error(err); }
  finally { creating = false; $('create-session').disabled = false; }
}
// A resident session is created from the same form: the shared name, model,
// reasoning, role, and working directory above, plus the schedule section. The
// server runs its own validation either way. Ticking the box pre-approves command
// watchers; without it each probe waits for a grant in the panel.
async function createResident(name) {
  let manifest;
  try {
    syncCreateDraft();
    manifest = serviceEditorManifest(serviceEditors.create);
  } catch (err) { error(err); return; }
  const version = generation;
  const body = {name, manifest, approve_commands: $('service-approve').checked};
  const peers = selectedCreatePeers();
  if (peers.length) body.remote_peers = peers;
  const model = normalizeModel($('create-model').value), reasoning = $('create-reasoning').value;
  if (model) body.model = model;
  if (reasoning) body.reasoning = reasoning;
  creating = true; $('create-session').disabled = true; $('error').textContent = '';
  try {
    const view = await api('service', body);
    closeCreate();
    await sessions(true);
    if (version === generation) await select(view.name, view.cwd);
    await loadService();
  } catch (err) { error(err); }
  finally { creating = false; $('create-session').disabled = false; }
}
function composerKey(e) {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && e.keyCode !== 229) { e.preventDefault(); if (!$('send').disabled) action('send'); }
}