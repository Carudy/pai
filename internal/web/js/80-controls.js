// 80-controls — create panel, trust switches, and the composer
// ── Create panel ───────────────────────────────────────────
// One form, one submit. Whether it makes an ordinary session or a service is a
// property of what was filled in, not a tab the reader has to pick first; see
// wantsService() for the rule.
function painterCreateMode() {
  const resident = wantsService();
  $('create-session').textContent = resident ? 'Create service' : 'Create';
}
function openCreate() {
  $('create-panel').hidden = false;
  $('resident-fields').open = false;
  if (!$('session-cwd').value) $('session-cwd').value = serverCwd || '';
  openCreateServiceEditor();
  painterCreateMode();
  // Each create starts from no peer selection: remote mail is opt-in.
  const peers = $('create-peers');
  if (peers) { peers.replaceChildren(); }
  const peersSection = $('create-peers-fieldset');
  if (peersSection) peersSection.dataset.built = '';
  paintCreatePeers();
  $('session-name').focus();
}
function closeCreate() { $('create-panel').hidden = true; }

function controls() {
  const ready = !!selected, filled = !!$('message').value.trim();
  const startSend = selectedMode === 'service' && serviceView && String(serviceView.state || '') === 'stopped';
  $('send').disabled = !ready || !filled;
  // The compact row drops Cancel; a run in flight still needs a stop button, so
  // the class below tells the stylesheet to keep it while busy.
  $('composer').classList.toggle('composer-busy', !!sessionBusy);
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
  remotePeersControls();
  reasoningControls();
  compactAfterControls();
  // The settings card's Name row: seeded from the open session, applied only
  // when a different non-empty name was typed and no run is in flight.
  const nameInput = $('session-rename');
  if (!nameDirty && nameInput.value !== selected) nameInput.value = selected || '';
  nameInput.disabled = !ready || sessionBusy;
  $('rename-session').disabled = !ready || sessionBusy || !nameInput.value.trim() || nameInput.value.trim() === selected;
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
  // A session's kind is a setting. Adding a schedule needs an idle worker for the
  // same reason the other session settings do: it retires the runtime.
  const resident = ready && selectedMode === 'service';
  $('edit-schedule').disabled = !configReady;
  $('edit-schedule').textContent = resident ? 'Edit schedule' : 'Add schedule';
  // Removal is offered only where it can succeed: a resident session that is not
  // running. The server refuses the rest (a running one would race its timer, a
  // group lead would orphan the group); hiding the button says so before the click.
  $('demote-schedule').hidden = !resident;
  $('demote-schedule').disabled = !configReady;
}
// ── Trust-all switch ────────────────────────────────────────
// A per-session auto-approval toggle. The server is the authority (it keeps the
// flag across worker restarts between instructions); the switch mirrors it. While
// on, no confirmation card appears — every command and file change just runs.
function trustAllControls() {
  $('trust-all').disabled = !selected || trustAllApplying;
  $('trust-sudo').disabled = !selected || commandTrustApplying;
  // Remote mail needs the resident inbox; the server refuses a chat session,
  // and the checkbox says so before the click.
  const accept = $('accepts-mail');
  if (accept) {
    accept.disabled = !selected || acceptsMailApplying || selectedMode !== 'service';
    accept.title = selectedMode === 'service'
      ? 'Let peers deliver remote mail to this session\'s inbox'
      : 'Only a persistent session can accept remote mail';
  }
}
async function loadAcceptsMail() {
  const accept = $('accepts-mail');
  if (!accept) return;
  const version = generation, name = selected;
  if (!name) { accept.checked = false; return; }
  try {
    const data = await api('accepts-mail?name=' + encodeURIComponent(name));
    if (version !== generation || selected !== name) return;
    accept.checked = !!data.accepts_mail;
  } catch (e) { if (version === generation && selected === name) accept.checked = false; }
}
async function setAcceptsMail(on) {
  const accept = $('accepts-mail');
  if (!accept) return;
  if (!selected) { accept.checked = false; return; }
  const name = selected;
  acceptsMailApplying = true; trustAllControls();
  try {
    await api('accepts-mail', {name, accepts_mail: on});
    if (selected === name) { accept.checked = on; toast(on ? 'This session accepts remote mail' : 'Remote mail off for this session'); }
  } catch (e) { error(e); accept.checked = !on; }
  finally { acceptsMailApplying = false; trustAllControls(); }
}
// ── Remote peers (per-session peer selection) ───────────────────
// Remote mail is opt-in per session: peers.toml lists what this host can reach,
// and each session chooses the subset it may use. Empty means remote mail is off
// for the session (no remote_mail tool, no hosts in its prompt head).
function peerCheckbox(host, checked, onchange) {
  const label = text('label', '', 'peer-check');
  const input = document.createElement('input');
  input.type = 'checkbox';
  input.value = host;
  input.checked = !!checked;
  if (onchange) input.onchange = onchange;
  label.append(input, text('span', host));
  return label;
}
function paintCreatePeers() {
  const section = $('create-peers-fieldset'), box = $('create-peers');
  if (!section || !box) return;
  const fields = $('resident-fields');
  const show = remotePeersAvailable.length > 0;
  section.hidden = !show;
  if (!show) { box.replaceChildren(); section.dataset.built = ''; return; }
  const key = remotePeersAvailable.join(',');
  if (section.dataset.built !== key) {
    section.dataset.built = key;
    box.replaceChildren(...remotePeersAvailable.map(host => peerCheckbox(host, false)));
  }
}
function selectedCreatePeers() {
  const box = $('create-peers');
  if (!box) return [];
  return [...box.children].map(label => label.children[0]).filter(input => input && input.checked).map(input => input.value);
}
function checkedSessionPeers() {
  const box = $('remote-peers');
  if (!box) return [];
  return [...box.children].map(label => label.children[0]).filter(input => input && input.checked).map(input => input.value);
}
function remotePeersControls() {
  const row = $('remote-peers-row');
  if (!row) return;
  const show = remotePeersAvailable.length > 0 && !!selected && selectedMode === 'service';
  row.hidden = !show;
  if (!show) return;
  const box = $('remote-peers');
  const key = remotePeersAvailable.join(',');
  if (box.dataset.built !== key) {
    box.dataset.built = key;
    box.replaceChildren(...remotePeersAvailable.map(host => peerCheckbox(host, savedRemotePeers.includes(host), () => { remotePeersDirty = true; remotePeersControls(); })));
  }
  $('apply-remote-peers').disabled = !selected || remotePeersApplying || !remotePeersDirty;
}
async function loadRemotePeers() {
  if (!selected) { savedRemotePeers = []; remotePeersDirty = false; remotePeersControls(); return; }
  const name = selected, version = generation;
  try {
    const data = await api('remote-peers?name=' + encodeURIComponent(name));
    if (version !== generation || selected !== name) return;
    if (data && Array.isArray(data.available)) remotePeersAvailable = data.available.slice().sort();
    savedRemotePeers = data && Array.isArray(data.selected) ? data.selected.slice().sort() : [];
    remotePeersDirty = false;
    const box = $('remote-peers');
    if (box) {
      box.dataset.built = remotePeersAvailable.join(',');
      box.replaceChildren(...remotePeersAvailable.map(host => peerCheckbox(host, savedRemotePeers.includes(host), () => { remotePeersDirty = true; remotePeersControls(); })));
      $('apply-remote-peers').disabled = !selected || remotePeersApplying || !remotePeersDirty;
    }
    remotePeersControls();
    paintCreatePeers();
  } catch (e) { if (version === generation && selected === name) error(e); }
}
async function applyRemotePeers(e) {
  if (e && typeof e.preventDefault === 'function') e.preventDefault();
  if (!selected || remotePeersApplying) return;
  const name = selected;
  const peers = checkedSessionPeers();
  remotePeersApplying = true; remotePeersControls();
  try {
    await api('remote-peers', {name, peers});
    savedRemotePeers = peers.slice().sort();
    remotePeersDirty = false;
    toast(peers.length ? 'Remote peers updated' : 'Remote mail off for this session');
    await loadSnapshot();
  } catch (err) { error(err); }
  finally { remotePeersApplying = false; remotePeersControls(); }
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
}
function compactAfterMetadata(tokens, overridden) {
  savedCompactAfter = overridden ? Number(tokens) || 0 : null;
  const input = $('compact-after');
  if (!compactAfterDirty) input.value = savedCompactAfter === null ? '' : String(savedCompactAfter);
  // The default is shown greyed in the box, not only described underneath: an
  // empty box looked like "no value" when it meant "the configured one", and a
  // reader had to read the hint to learn a number they were about to be asked for.
  if (savedCompactAfter === null) input.placeholder = tokenCount(Number(tokens) || 0);
  else input.placeholder = 'default';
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