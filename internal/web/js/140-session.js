// 140-session — session select/restore/rewind and the sidebar actions
// ── Session actions ─────────────────────────────────────────
async function select(name, cwd, replaceURL = false) {
  if (groupName) closeGroup();
  disconnect(); generation++; const version = generation; selected = name; selectedMode = ''; historyOffset = 0; sessionBusy = false;
  setSessionURL(name, replaceURL);
  clearReasoning(); clearReasoningLog(); contextEstimate = null; usageSnapshot({}); liveModel = ''; modelDirty = false; roleDirty = false; cwdDirty = false; reasoningDirty = false; modelBlocked = true; sessionMetadata();
    $('title').textContent = name; $('title').title = name;
  durable = []; liveSteps = []; currentStep = null; thinking = ''; historyTotal = 0; replyNavCards = [];
  nameDirty = false; $('session-rename').value = name;
  liveCard = null; liveType = ''; liveText = '';
  serviceView = null; serviceError = ''; focusTrace = ''; paintService();
  closeServiceEdit();
  queuedItems = []; applyQueueOpen(false); paintQueue();
  $('history').replaceChildren(); $('reply-nav').hidden = true; clearPending(); $('live-progress').replaceChildren(); $('notes-widget').hidden = true; $('error').textContent = '';
  updateJumpButtons();
  $('conversation').scrollTop = 0; autoScroll = false; lastScrollTop = 0; followTail = true; controls();
  loadTrustAll();
  loadAcceptsMail();
  savedRemotePeers = []; remotePeersDirty = false;
  loadRemotePeers();
  loadReasoning();
  loadCompactAfter();
  for (const row of $('sessions').children) { const active = row.dataset?.name === name; row.classList.toggle('selected', active); const open = row.firstElementChild; if (open) open.setAttribute('aria-current', active ? 'page' : 'false'); }
  $('app').classList.remove('sessions-open'); $('toggle-sessions').setAttribute('aria-expanded', 'false');
  try { await loadHistory(true, true); } catch (e) { if (e.status !== 404) error(e); }
  if (version !== generation) return;
  await loadSnapshot(); if (version === generation) connect();
  // A service also has a durable view (status, probes, manifest) that the chat
  // transcript does not carry.
  if (version === generation) loadService().catch(() => {});
  // Prime the projection whenever the session changes: open, it is the inspector
  // window; closed, its estimate is what the token line can show.
  if (version === generation) loadContext(contextOpen());
}
// The open session is named in the URL (/session/<name>), so a page can be
// bookmarked, shared and reloaded straight into the same conversation. A real
// path is what people copy from the address bar; the shell is served for it and
// the app reads the name back out, falling back cleanly when it has gone stale.
function sessionFromURL() {
  const match = globalThis.location.pathname.match(/^\/session\/([^/]+)$/);
  if (!match) return '';
  try { return decodeURIComponent(match[1]); } catch { return ''; }
}
function setSessionURL(name, replace) {
  const path = name ? '/session/' + encodeURIComponent(name) : dashboardPath();
  if (globalThis.location.pathname === path) return;
  // Read the Window API through globalThis: a top-level declaration in this file
  // replaces the Window property of the same name for the whole script, which is
  // why the transcript loader is loadHistory rather than history.
  try {
    if (replace) globalThis.history.replaceState({name}, '', path);
    else globalThis.history.pushState({name}, '', path);
  } catch { /* an origin that forbids pushState must not break the workspace */ }
}
function setDashboardURL(mode, replace) {
  const path = dashboardPath(mode);
  if (globalThis.location.pathname === path) return;
  try {
    if (replace) globalThis.history.replaceState({mode}, '', path);
    else globalThis.history.pushState({mode}, '', path);
  } catch { /* ignore */ }
}
// Reopen the session the URL names. The URL is the only authority: a bare "/"
// leaves the workspace empty instead of silently reopening whatever another tab
// selected last. A stale name is dropped so a bookmark cannot strand the page.
// A session URL does not carry the mode, and it no longer has to: one list holds
// both kinds, so a lookup is a single fetch.
async function findSession(name) {
  if (!name) return null;
  const list = await sessions(true);
  return list.find(m => m.name === name) || null;
}
async function restoreSession(list) {
  if (selected) return;
  const route = routeFromURL();
  if (!route.name) return;
  const meta = list.find(m => m.name === route.name) || await findSession(route.name);
  if (meta) {
    await select(route.name, meta.cwd, true);
    return;
  }
  // Clear first: clearWorkspace empties the notice host.
  clearWorkspace();
  toast('Session "' + route.name + '" no longer exists.');
}
// Back and forward walk session pages, so the browser's history is the session's
// history rather than a pile of identical workspace entries.
async function onPopState() {
  const route = routeFromURL();
  if (!route.name) {
    clearWorkspace();
    sessions(true).catch(error);
    return;
  }
  if (route.name === selected) return;
  try {
    const meta = await findSession(route.name);
    if (!meta) {
      toast('Session "' + route.name + '" no longer exists.');
      clearWorkspace();
      return;
    }
    await select(route.name, meta.cwd, true);
  } catch (e) { error(e); }
}
// Rewind to just before the user instruction at persisted index. With a backup
// the dropped turns stay restorable from a rolling session; without, they are
// simply removed. History is reloaded here; the caller decides what to send next.
async function rewindTo(index, backup) {
  if (!selected || sessionBusy) return;
  const name = selected;
  await api('rewind', {name, keep: index, backup});
  if (selected !== name) return;
  await loadSnapshot();
  await refreshHistory();
  sessions(true).catch(error);
}
// Retry asks the server to drop the stored turn at seq and everything after it,
// then answer again from what remains. A busy run is interrupted first, so a
// long wait can be retried without cancelling by hand. The card's retry does
// not create a rolling backup by default (backup: false), so a retry does not
// pile up <name>.rewind-backup sessions; API clients can still ask for one.
async function retryFrom(seq) {
  if (!selected) return;
  const name = selected;
  if (!confirm('Retry from here? This drops this reply and every later turn, then asks the model to answer again.')) return;
  try {
    await api('retry', {name, seq, backup: false});
    if (selected !== name) return;
    disconnect(); const version = ++generation; historyRequest++;
    await refreshHistory();
    await loadSnapshot().catch(() => {});
    if (version === generation) connect();
    sessions(true).catch(() => {});
  } catch (e) { error(e); }
}

// Inline editor for a user instruction. Rewinding is part of branching — the
// later turns were written against the original wording, so keeping them would
// produce a transcript that never happened — so the card asks for the new text
// and sends it, instead of a modal that asks for a decision before the reader has
// seen what will change.
async function openTurnEditor(article, index, content) {
  if (!selected || sessionBusy) return;
  const editorIn = () => [...article.children].find(node => node.className && node.className.includes('turn-editor'));
  const existing = editorIn();
  if (existing) { existing.children[0].focus(); return; }
  const box = text('div', '', 'turn-editor');
  const area = document.createElement('textarea');
  area.className = 'turn-editor-input';
  area.value = content || '';
  area.rows = Math.min(12, Math.max(3, area.value.split('\n').length + 1));
  area.spellcheck = false;
  area.setAttribute('aria-label', 'Edit this instruction');
  const actions = text('div', '', 'turn-editor-actions');
  const send = text('button', 'Send', 'primary');
  const sendBackup = text('button', 'Send + backup', 'secondary');
  const cancel = text('button', 'Cancel', 'caution');
  for (const b of [send, sendBackup, cancel]) b.type = 'button';
  send.title = 'Rewind to before this instruction and send the edited text';
  sendBackup.title = 'Same, and keep the dropped turns restorable';
  cancel.title = 'Close the editor without changing anything';
  actions.append(send, sendBackup, cancel);
  box.append(area, actions);
  article.append(box);
  area.focus();
  area.setSelectionRange(area.value.length, area.value.length);
  const close = () => box.remove();
  cancel.onclick = close;
  const submit = async (backup) => {
    const next = area.value.trim();
    if (!next) { area.focus(); return; }
    send.disabled = sendBackup.disabled = true;
    try {
      await rewindTo(index, backup);
      if (selected) await action('send', next);
      close();
    } catch (e) {
      // The rewind may already have landed: keep the editor open with the typed
      // text so a retry is one click, and let the error toast explain.
      error(e);
      send.disabled = sendBackup.disabled = false;
    }
  };
  send.onclick = () => submit(false);
  sendBackup.onclick = () => submit(true);
  // The conventions of every chat box: Meta/Ctrl+Enter sends, Escape cancels.
  area.onkeydown = (e) => {
    if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); submit(false); }
    if (e.key === 'Escape') { e.preventDefault(); close(); }
  };
}
// Compaction folds the user turns older than keep_turns into one summary, so a
// session whose turns all still fit inside that window has nothing to do. A
// command that exits early is indistinguishable from a dead button unless it says
// which of the two it was.
function compactionReason() {
  const estimate = contextEstimate;
  if (!estimate || !estimate.turns) return 'Nothing to compact: this session has no stored turns.';
  const keep = estimate.keepTurns ? 'keep_turns = ' + estimate.keepTurns : 'keep_turns';
  return `Nothing to compact: this session has ${estimate.userTurns} user turn${estimate.userTurns === 1 ? '' : 's'} and ${keep}, so every turn is still sent verbatim.`;
}
// Force the compaction that summarize_after_tokens would otherwise trigger on a
// later request: the same /compact the CLI exposes, sent as an instruction (a
// command is dispatched wherever an instruction is read). It costs one model
// call; nothing is lost, because the full transcript stays on disk.
async function compressNow() {
  if (!selected || sessionBusy) return;
  if (contextEstimate && contextEstimate.compact === 0) { error(new Error(compactionReason())); return; }
  if (!confirm('Summarize older turns into one message now? This makes one extra model call; the full transcript is kept.')) return;
  await action('send', '/compact');
}
async function action(kind, override) {
  if (!selected) { error(new Error('Open a named session first')); return; }
  const name = selected, message = override === undefined ? $('message').value : override;
  if (kind !== 'cancel' && !message.trim()) return;
  try {
    await api(kind, {name, text:kind === 'cancel' ? '' : message});
    if (selected === name && kind !== 'cancel') scrollBottom();
    // A canned override (the auto-reply button) leaves the draft alone.
    if (override === undefined && kind !== 'cancel' && selected === name && $('message').value === message) $('message').value = '';
    controls();
    if (selected === name) { await loadSnapshot(); if (!stream) connect(); scheduleHistory(); if (selectedMode === 'service') await loadService().catch(() => {}); }
    await sessions(true);
  } catch (e) {
    error(e);
    // The instruction may have reached the server before the failure, or only the
    // reply was lost. Re-read the authoritative state instead of guessing (and
    // never resend a mutation automatically: that would duplicate it).
    if (selected === name) { await loadSnapshot().catch(() => {}); scheduleHistory(); if (selectedMode === 'service') scheduleService(); }
  }
}
// Delete a stored session after confirmation. Deleting the open session also
// returns the workspace to its unselected state.
async function deleteSession(name) {
  if (!name) return;
  if (!confirm('Delete session "' + name + '"? Its saved history is removed and cannot be recovered.')) return;
  try {
    await api('delete', {name});
  } catch (e) { error(e); sessions(true).catch(() => {}); return; }
  if (selected === name) clearWorkspace();
  await sessions(true).catch(error);
}
// Return the workspace to its pre-selection state once the open session is gone.
function clearWorkspace() {
  disconnect(); generation++; selected = ''; selectedMode = '';
  resetToolTime();
  setSessionURL('', true);
  durable = []; liveSteps = []; currentStep = null; thinking = ''; replyNavCards = [];
  nameDirty = false; $('session-rename').value = '';
  liveCard = null; liveType = ''; liveText = ''; historyOffset = 0; historyTotal = 0; followTail = true;
  sessionBusy = false; liveModel = ''; modelDirty = false; roleDirty = false; cwdDirty = false; reasoningDirty = false; modelBlocked = false;
  $('trust-all').checked = false; if ($('accepts-mail')) $('accepts-mail').checked = false;
  queuedItems = []; applyQueueOpen(false); paintQueue();
  $('history').replaceChildren(); $('reply-nav').hidden = true; clearPending(); $('live-progress').replaceChildren(); $('notes-widget').hidden = true; $('error').textContent = '';
  clearReasoning(); clearReasoningLog(); contextEstimate = null; usageSnapshot({});
  reasoningMetadata('');
  compactAfterMetadata(0, false);
  $('title').textContent = 'Select or create a session';
  sessionMetadata();
  serviceView = null; serviceRequest++; $('service-panel').hidden = true; $('toggle-service').hidden = true;
  loadContext(contextOpen());
  paintEmpty();
  updateJumpButtons();
  controls();
  // The session stream is closed with the session, but host diagnostics do not
  // belong to a session: keep the page's one connection alive on its own.
  connectDiagnostics();
}