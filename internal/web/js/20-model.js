// 20-model — model and reasoning-effort controls
// ── Model controls ──────────────────────────────────────────
function normalizeModel(value) { return value.trim().replace(/\s*:\s*/, ':'); }
function modelControls() {
  const disabled = !selected || modelBlocked || modelApplying;
  $('session-model').disabled = disabled;
  $('apply-model').disabled = disabled || !$('session-model').value.trim() || normalizeModel($('session-model').value) === (liveModel || savedModel || defaultModel);
}
function modelMetadata(model) {
  savedModel = typeof model === 'string' ? model.trim() : '';
  if (!modelDirty) $('session-model').value = liveModel || savedModel || defaultModel;
  modelControls();
}
async function models() {
  const data = await api('models');
  defaultModel = data.default_model || '';
  modelList = Array.isArray(data.models) ? data.models.slice() : [];
  renderModelOptions('');
  if (!modelDirty) $('session-model').value = liveModel || savedModel || defaultModel;
  // The create form leaves the field empty so the configured default applies;
  // a datalist shows the configured models while still accepting free text.
  $('create-model-options').replaceChildren(...modelList.map(model => {
    const option = text('option', model);
    option.value = model;
    return option;
  }));
  if ($('create-service-model-options')) {
    $('create-service-model-options').replaceChildren(...modelList.map(model => {
      const option = text('option', model);
      option.value = model;
      return option;
    }));
  }
  modelControls();
}
// A datalist filters its suggestions by the field's current value, which hides
// Render our own dropdown so the suggestions are visible on focus, while the field
// still accepts free text. `show` gates visibility: only focus or typing opens it,
// so a background refresh (models() on boot) never pops the list open by itself.
function renderModelOptions(filter, show = false) {
  const list = $('model-options'), input = $('session-model');
  const query = String(filter || '').trim().toLowerCase();
  const matches = modelList.filter(model => !query || model.toLowerCase().includes(query));
  list.replaceChildren(...matches.map(model => {
    const option = text('li', model, 'model-option');
    option.setAttribute('role', 'option');
    // Mousedown (not click) so preventDefault keeps the input from blurring first.
    option.onmousedown = event => { event.preventDefault(); chooseModel(model); };
    return option;
  }));
  if (!show) return;
  const open = matches.length > 0 && !input.disabled;
  list.hidden = !open;
  input.setAttribute('aria-expanded', String(open));
}
function chooseModel(value) {
  $('session-model').value = value;
  modelDirty = true;
  closeModelOptions();
  modelControls();
}
function closeModelOptions() {
  $('model-options').hidden = true;
  $('session-model').setAttribute('aria-expanded', 'false');
}
async function applyModel(e) {
  e.preventDefault(); if ($('apply-model').disabled) return;
  const name = selected, model = normalizeModel($('session-model').value);
    let version = generation;
  modelApplying = true; modelControls(); $('error').textContent = '';
  try {
    await api('model', {name, model});
    if (version !== generation) return;
    // Retirement closes SSE; invalidate its callbacks and any pre-switch history.
    disconnect(); version = ++generation; historyRequest++;
    liveModel = ''; modelDirty = false; modelMetadata(model);
    await loadHistory(true); if (version !== generation) return;
        await loadSnapshot(); if (version === generation) connect();
  } catch (err) { if (name === selected && version === generation) { error(err); await loadSnapshot(); } }
  finally { modelApplying = false; modelControls(); }
}
function workingDirControls() {
  const input = $('session-working-dir');
  // A service's workspace is part of its manifest: probes and the model both run
  // there, so moving it is a recreate, not a setting. Follow the session's kind,
  // not the sidebar tab: a service stays manifest-owned while browsing Chat.
  const service = selectedMode === 'service';
  const disabled = !selected || modelBlocked || cwdApplying || service;
  input.disabled = disabled;
  input.title = service
    ? "A service's workspace comes from its manifest; recreate the service to change it"
    : 'Existing directory on the server; used on the next send';
  $('apply-working-dir').disabled = disabled || !input.value.trim() || input.value.trim() === savedCwd;
}
async function applyWorkingDir(e) {
  e.preventDefault(); if ($('apply-working-dir').disabled) return;
  const name = selected, cwd = $('session-working-dir').value.trim();
  let version = generation;
  cwdApplying = true; workingDirControls(); $('error').textContent = '';
  try {
    await api('working-dir', {name, working_dir:cwd});
    if (version !== generation) return;
    // Retire the old subscription too: its workspace and pending callbacks
    // belong to the runtime that was just stopped by this settings change.
    disconnect(); version = ++generation; historyRequest++;
    cwdDirty = false;
    await loadHistory(true); if (version !== generation) return;
    await loadSnapshot(); if (version !== generation) return;
    connect();
    await sessions(true);
  } catch (err) { if (name === selected && version === generation) { error(err); await loadSnapshot(); } }
  finally { cwdApplying = false; workingDirControls(); }
}