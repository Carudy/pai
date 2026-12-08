// 80-controls — create panel, trust switches, and the composer
// ── Create panel ───────────────────────────────────────────
function paintCreateTabs() {
  for (const mode of ['chat', 'service']) {
    const tab = $('create-tab-' + mode);
    tab.setAttribute('aria-selected', String(mode === createMode));
    tab.classList.toggle('selected', mode === createMode);
  }
  $('new-session').hidden = createMode !== 'chat';
  $('new-service').hidden = createMode !== 'service';
}
function openCreate(mode = sessionMode) {
  createMode = validMode(mode);
  paintCreateTabs();
  $('create-panel').hidden = false;
  if (createMode === 'service') {
    openCreateServiceEditor();
    $('service-name').focus();
  } else {
    if (!$('session-cwd').value) $('session-cwd').value = serverCwd || '';
    $('session-name').focus();
  }
}
function closeCreate() { $('create-panel').hidden = true; }
function switchCreateMode(mode) {
  createMode = validMode(mode);
  paintCreateTabs();
  if (createMode === 'service' && !serviceEditors.create.draft) openCreateServiceEditor();
}

function controls() {
  const ready = !!selected, filled = !!$('message').value.trim();
  const startSend = selectedMode === 'service' && serviceView && String(serviceView.state || '') === 'stopped';
  $('send').disabled = !ready || !filled;
  $('send').textContent = startSend ? 'Start & send' : 'Send';
  $('send').title = startSend
    ? 'Resume this stopped service and send the instruction'
    : 'Send an instruction; queued while PAI is busy';
  // Steer only redirects a running task; while idle it would just be a Send.
  $('steer').disabled = !ready || !filled || !sessionBusy;
  $('cancel').disabled = !ready;
  // Auto-reply needs only a session: it sends a canned instruction, not the draft.
  $('apply-plan').disabled = !ready;
  trustAllControls();
  reasoningControls();
  compactAfterControls();
  $('rename-session').hidden = !ready;
  $('rename-session').disabled = !ready || sessionBusy;
  // Compressing spends a model call and rewrites what is sent, so it needs an idle
  // worker — the same reason the inspector disables its surgery controls while a
  // run is in flight. Whether there is anything to compress is *not* a disabled
  // state: nothing older than the keep_turns window is a fact about the session,
  // and a control that explains itself on press beats one greyed out for a reason
  // the reader cannot see.
  $('compress-now').disabled = !ready || sessionBusy;
  $('compress-now').title = ready && contextEstimate && contextEstimate.compact === 0
    ? compactionReason()
    : 'Summarize older turns into one message now, instead of waiting for the size threshold';
  $('session-label').hidden = !ready;
  // Changing session settings requires an idle worker (it retires the runtime).
  const configReady = ready && !modelBlocked;
  const roleSelect = $('session-role-select');
  roleSelect.disabled = !configReady;
  $('apply-role').disabled = !configReady || !roleSelect.value || roleSelect.value === savedRole;
  workingDirControls();
  $('composer-hint').textContent = !ready
    ? 'Open a session to send instructions'
    : sessionBusy
      ? 'Enter to send · Shift+Enter for newline · While busy: Sends queue, Steer redirects, Cancel stops'
      : 'Enter to send · Shift+Enter for newline';
}
// ── Trust-all switch ────────────────────────────────────────
// A per-session auto-approval toggle. The server is the authority (it keeps the
// flag across worker restarts between instructions); the switch mirrors it. While
// on, no confirmation card appears — every command and file change just runs.
function trustAllControls() {
  $('trust-all').disabled = !selected || trustAllApplying;
  $('trust-sudo').disabled = !selected || commandTrustApplying;
}
async function loadTrustAll() {
  const version = generation, name = selected;
  if (!name) { $('trust-all').checked = false; return; }
  try {
    const data = await api('trust-all?name=' + encodeURIComponent(name));
    if (version !== generation || selected !== name) return;
    $('trust-all').checked = !!data.trust_all;
  } catch (e) { if (version === generation && selected === name) $('trust-all').checked = false; }
}
// A session-scoped grant of one command name, held by the server so it outlives the
// runtime (which any settings change retires). This is the same grant the
// confirmation's "Trust session" makes, offered up front, because a passwordless
// sudo user knows a whole task will need it. It grants only the name: sudo still has
// to run, and PAI still asks about every other command.
async function setCommandTrust(cmd, on) {
  if (!selected) { $('trust-sudo').checked = false; return; }
  const name = selected;
  commandTrustApplying = true; trustAllControls();
  try {
    await api('trust-cmd', {name, cmd, on});
    if (selected === name) $('trust-sudo').checked = on;
    if (on) toast('Allowing ' + cmd + ' in this session');
  } catch (e) { error(e); $('trust-sudo').checked = !on; }
  finally { commandTrustApplying = false; trustAllControls(); }
}
async function setTrustAll(on) {
  if (!selected) { $('trust-all').checked = false; return; }
  const name = selected;
  trustAllApplying = true; trustAllControls();
  try {
    await api('trust-all', {name, trust_all: on});
    if (selected === name) { $('trust-all').checked = on; if (on) await loadSnapshot(); }
    if (on) toast('Trusting every command and file change for this session');
  } catch (e) { error(e); $('trust-all').checked = !on; }
  finally { trustAllApplying = false; trustAllControls(); }
}
// ── Reasoning effort (per-session, in-memory) ────────────────────
// Changing it retires the idle runtime, like the model: the override lives on the
// server for the session (no persistence) and applies to the next run.
function reasoningControls() {
  const select = $('reasoning-select');
  const disabled = !selected || modelBlocked || reasoningApplying;
  select.disabled = disabled;
  $('apply-reasoning').disabled = disabled || !select.value || select.value === savedReasoning;
}
// The create form's reasoning default follows the configured default, but a
// choice already made in the form wins: the same list serves both controls.
function fillReasoningOptions(select, options, current) {
  if (!select) return;
  const keep = select.value;
  select.replaceChildren(...options.map(value => { const option = text('option', value); option.value = value; return option; }));
  select.value = options.includes(keep) ? keep : (current || options[0] || 'none');
}
function createReasoningOptions(options, current) {
  fillReasoningOptions($('create-reasoning'), options, current);
  fillReasoningOptions($('create-service-reasoning'), options, current);
}
function reasoningMetadata(value) {
  savedReasoning = typeof value === 'string' ? value.trim() : '';
  if (!reasoningDirty) $('reasoning-select').value = savedReasoning || 'none';
  reasoningControls();
}
async function loadReasoning() {
  const version = generation, name = selected;
  try {
    const data = await api('reasoning' + (name ? '?name=' + encodeURIComponent(name) : ''));
    if (version !== generation || selected !== name) return;
    const select = $('reasoning-select');
    const options = Array.isArray(data.options) && data.options.length ? data.options : ['none','low','medium','high'];
    if (!select.children.length) select.replaceChildren(...options.map(value => { const option = text('option', value); option.value = value; return option; }));
    createReasoningOptions(options, data.reasoning);
    reasoningMetadata(data.reasoning);
  } catch (_) { if (version === generation && selected === name) reasoningControls(); }
}
// ── Compaction threshold (per-session, in-memory) ────────────────
// A session's model decides how much context it can hold, so the size at which
// older turns are summarized belongs to the session, not to the installation.
// Empty means "use the configured default"; 0 means never compact automatically.
function compactAfterControls() {
  const input = $('compact-after');
  const disabled = !selected || modelBlocked || compactAfterApplying;
  input.disabled = disabled;
  $('apply-compact-after').disabled = disabled || input.value === String(savedCompactAfter) || (input.value === '' && savedCompactAfter === null);
  $('compact-after-hint').textContent = compactAfterHint();
}
function compactAfterHint() {
  if (savedCompactAfter === null) return 'Using the configured default';
  if (savedCompactAfter === 0) return 'This session never compacts automatically';
  return 'This session compacts at ' + tokenCount(savedCompactAfter) + ' tokens';
}
function compactAfterMetadata(tokens, overridden) {
  savedCompactAfter = overridden ? Number(tokens) || 0 : null;
  const input = $('compact-after');
  if (!compactAfterDirty) input.value = savedCompactAfter === null ? '' : String(savedCompactAfter);
  compactAfterControls();
}
async function loadCompactAfter() {
  if (!selected) { compactAfterMetadata(0, false); return; }
  const version = generation, name = selected;
  try {
    const data = await api('compact-after?name=' + encodeURIComponent(name));
    if (version !== generation || selected !== name) return;
    compactAfterMetadata(data.compact_after, !!data.overridden);
  } catch (_) { if (version === generation && selected === name) compactAfterControls(); }
}
async function applyCompactAfter(e) {
  e.preventDefault();
  if ($('apply-compact-after').disabled) return;
  const name = selected;
  // Empty clears the override, which is a different request from "set it to 0".
  const raw = $('compact-after').value.trim();
  const tokens = raw === '' ? -1 : Math.max(0, Math.floor(Number(raw) || 0));
  let version = generation;
  compactAfterApplying = true; compactAfterControls(); $('error').textContent = '';
  try {
    await api('compact-after', {name, compact_after: tokens});
    if (version !== generation) return;
    // Retiring the runtime closes SSE; reconnect under a new generation.
    disconnect(); version = ++generation; historyRequest++;
    compactAfterDirty = false;
    await loadCompactAfter();
    await loadSnapshot(); if (version === generation) connect();
  } catch (err) { if (name === selected && version === generation) { error(err); await loadCompactAfter(); } }
  finally { compactAfterApplying = false; compactAfterControls(); }
}
async function applyReasoning(e) {
  e.preventDefault();
  if ($('apply-reasoning').disabled) return;
  const name = selected, effort = $('reasoning-select').value;
  let version = generation;
  reasoningApplying = true; reasoningControls(); $('error').textContent = '';
  try {
    await api('reasoning', {name, reasoning: effort});
    if (version !== generation) return;
    // Retiring the runtime closes SSE; reconnect under a new generation.
    disconnect(); version = ++generation; historyRequest++;
    reasoningDirty = false; reasoningMetadata(effort);
    await loadSnapshot(); if (version === generation) connect();
  } catch (err) { if (name === selected && version === generation) { error(err); await loadSnapshot(); } }
  finally { reasoningApplying = false; reasoningControls(); }
}