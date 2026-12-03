// PAI browser workspace. No framework or build step: plain DOM plus SSE.
//
// Sections: state → model controls → run status → response parsing →
// API/DOM helpers → rendering → history → snapshot/prompts → activity feed →
// session actions → event wiring.
'use strict';
const $ = id => document.getElementById(id);
let selected = '', generation = 0, stream = null, retry = null, lastEventAt = 0, refreshTimer = null, sessionBusy = false;
// Sidebar mode: one list, filtered by whether a session is chat or a resident
// service. It is URL state (/dashboard vs /dashboard/service), never local
// storage, for the same reason the selected session is.
let sessionMode = 'chat';
// The open session's own kind. The tab is the reader's filter and may disagree —
// browsing Services while a chat session is open — so controls that belong to the
// session use this, never the tab.
let selectedMode = '';
// The service view for the open session, and the request counter that keeps a
// slow refresh from painting over a newer one. serviceError keeps the bar stable
// when a view cannot be loaded instead of hiding it.
let serviceView = null, serviceRequest = 0, serviceTimer = null, serviceError = '';
// The open group (name, loaded view, load error, request counter). A group is a
// different view over the same workspace, so it also suppresses the service bar.
let groupName = '', groupView = null, groupError = '', groupRequest = 0;
// How many timeline rows are shown, and how much one "show more" adds. The server
// defaults the group view to the same 10; keep the two numbers in step.
const groupActivityDefault = 10, groupActivityStep = 30, groupActivityMax = 100;
let groupActivityShown = groupActivityDefault;
// Trace the operator narrowed the queue to, or '' for everything. It is UI state
// only: one instruction can cross sessions, and the queue is where a chain is
// read. It resets with the selection, since a trace belongs to one session's view.
let focusTrace = '';
// Manifest form state. The create and edit dialogs share one renderer, so the
// watcher fields cannot drift between the two entry points.
let serviceRoles = [], serviceDefaultRole = '';
const serviceEditors = {
  create: {id: 'create', prefix: 'create-service', draft: null, mode: 'form'},
  edit: {id: 'edit', prefix: 'edit-service', draft: null, mode: 'form'},
};
const SERVICE_EXPANDED_KEY = 'pai.service-expanded';
const ACTIVITY_PANE_KEY = 'pai.activity-pane';
// The Logs tab keeps the newest lines; older ones fall out exactly like the
// bounded live pane, so a long-running page cannot grow without limit.
const DIAGNOSTIC_LIMIT = 500;
let diagnosticsStream = null;
let serviceExpanded = false;
let serverCwd = '';
let createMode = 'chat';
// Reconnect delay for the event stream: back off while the server is unreachable
// (or a session has no live worker) instead of hammering it every few seconds.
let retryDelay = 2500;
const RETRY_DELAY_MAX = 30000;
// A fetch that never answers would freeze a control with no way out. The timeout
// only stops waiting; a mutation may already have been applied, so callers
// reconcile from the snapshot instead of retrying blindly.
const API_TIMEOUT = 20000;
let sessionOffset = 0, historyOffset = 0, historyTotal = 0, historyRequest = 0, refreshing = false, refreshAgain = false;
// Whether the reader is following the tail. A real scroll event sets it, and only
// scrollBottom re-arms it; it is never measured at paint time, because a layout
// shift (the reasoning card appearing, a card growing) moves the bottom without the
// reader scrolling, and measuring there would silently stop the follow mid-run.
let followTail = true;
let pendingID = null, pendingSession = null;
let defaultModel = '', savedModel = '', liveModel = '', modelDirty = false, modelBlocked = true, modelApplying = false;
let savedReasoning = '', reasoningDirty = false, reasoningApplying = false;
let modelList = [];
// The URL is the authority for the open session (/session/<name>). There is no
// remembered-session fallback: a bare "/" shows the picker, so one tab cannot
// reopen another tab's session on refresh. localStorage is still used for
// display preferences (theme, panels, popover position), never for selection.
// The one-click instruction the Apply plan button sends. It is deliberately a
// plain sentence: the model reads it like any other user turn.
const AUTO_REPLY = 'Apply your plan.';
let trustAllApplying = false;
let commandTrustApplying = false;
let toastHost = null;
let savedRole = '', roleDirty = false;
let savedCwd = '', cwdDirty = false, cwdApplying = false;
const THEME_KEY = 'pai.theme';
const CONFIG_KEY = 'pai.config-collapsed';
const SESSIONS_COLLAPSED_KEY = 'pai.sessions-collapsed';
const REASONING_POS_KEY = 'pai.reasoning-position';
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
// ── Run status, live transcript, response parsing ───────────
let durable = [], liveSteps = [], currentStep = null, thinking = '';
let liveCard = null, liveType = '', liveText = '';
const liveTextLimit = 16000;
// A confirming card's choices share one aligned row.
const activityLimit = 60;
// Cap the in-memory conversation window (older turns reload from the store).
const historyLimit = 200;
let runTimer = null, runStarted = 0, runState = '', runLabel = '';
function paintRunProgress() {
  const seconds = Math.max(0, Math.floor((Date.now() - runStarted) / 1000));
  const elapsed = seconds < 60 ? seconds + 's' : Math.floor(seconds / 60) + 'm ' + (seconds % 60) + 's';
  // The clock is all this adds: the phase it belongs to is the status line beside
  // it, so repeating the label here would say the same thing twice. It stays in the
  // tooltip, where the full wording is always available.
  $('run-elapsed').textContent = elapsed + ' (this browser)';
  $('run-progress').title = runLabel + ' · ' + elapsed + ' (this browser)';
  watchStream();
}
// The server's heartbeat is a comment, invisible to EventSource, so a stalled
// subscription and a quiet run look identical. The run timer ticks every second
// while a phase is showing, so reconcile from the authoritative snapshot there
// rather than freezing on a stale phase: a slow-consumer eviction or a buffering
// proxy can drop the approval event with no local symptom.
function watchStream() {
  if (!stream || Date.now() - lastEventAt < 20000) return;
  lastEventAt = Date.now();
  loadSnapshot().catch(() => {});
  if (stream.readyState === 2) { stream = null; connect(); }
}
function stopRunProgress() {
  if (runTimer !== null) clearInterval(runTimer);
  runTimer = null; runState = ''; runLabel = ''; runStarted = 0;
  $('run-progress').hidden = true; $('run-elapsed').textContent = ''; $('run-progress').title = '';
}
function runPhase(label, reset = false, spin = true) {
  if (runTimer === null || reset || label !== runLabel) runStarted = Date.now();
  runLabel = label;
  $('run-progress').hidden = false;
  $('run-progress').firstElementChild.hidden = !spin;
  paintRunProgress();
  if (runTimer === null) runTimer = setInterval(paintRunProgress, 1000);
}
function statusText(value) { return String(value || '').replace(/[\x00-\x1f\x7f]/g, ' ').replace(/\s+/g, ' ').trim(); }
// One emoji per phase, at the head of the status line. The spinner keeps its own
// job — it says the machine is working — so the generic model waits spin, while a
// phase that is waiting on the reader (a prompt, a question) shows a still glyph.
const phaseIcons = {starting:'⏳', waiting_model:'⏳', reasoning:'🤔', tool:'🔧', compacting:'🗜', waiting_approval:'🙋', waiting_question:'❓', awaiting:'💤', suspended:'💤', parked:'⏸', stopped:'⛔'};
const spinningPhases = new Set(['starting', 'waiting_model']);
function statusIcon(s) {
  if (s.pending) return s.pending.kind === 'confirm' ? '🙋' : '❓';
  return phaseIcons[s.phase || s.state] || '✨';
}
function phaseLabel(s) {
  if (s.pending) return s.pending.kind === 'confirm' ? 'Waiting for approval' : 'Waiting for answer';
  if (s.phase === 'tool' && s.active_tool) {
    const tool = s.active_tool;
    return 'Running ' + statusText(tool.Name || 'tool') + (tool.Target ? ' · ' + statusText(tool.Target) : '');
  }
  const known = {starting:'Starting…', waiting_model:'Waiting for model response', reasoning:'Receiving reasoning', tool:'Running tool', compacting:'Compressing history…', waiting_approval:'Waiting for approval', waiting_question:'Waiting for answer', awaiting:'Awaiting instruction', suspended:'Idle · sleeping until the next wake', parked:'Parked · waiting for an answer', stopped:'Stopped'};
  const phase = s.phase || s.state;
  return known[phase] || (s.state === 'suspended' ? 'Idle · sleeping until the next wake' : s.state === 'parked' ? 'Parked · waiting for an answer' : s.state === 'stopped' ? 'Stopped' : 'Waiting for model response');
}
// The short vocabulary shared by the sidebar row and the service bar. The header
// adds phase detail on top of the same words, so the two never disagree.
function serviceStateLabel(state) {
  switch (String(state || '')) {
    case 'suspended': return 'Idle';
    case 'parked': return 'Parked';
    case 'stopped': return 'Stopped';
    case 'busy': return 'Working';
    case 'starting': return 'Starting…';
    default: return state ? String(state) : 'Stored';
  }
}
function runSnapshot(s) {
  if (s.pending) {
    // Keep the box where it is, still and blank: the reader is what the run waits on
    // now, so a ticking clock would measure the wrong thing — but hiding the box
    // outright made it blink in and out around every prompt.
    if (runTimer !== null) clearInterval(runTimer);
    runTimer = null; runLabel = '';
    $('run-progress').hidden = false;
    $('run-progress').firstElementChild.hidden = true;
    $('run-elapsed').textContent = '';
    return;
  }
  if (!['busy','starting'].includes(s.state) || ['awaiting','stopped'].includes(s.phase)) { stopRunProgress(); return; }
  if (s.phase) runPhase(phaseLabel(s));
  else if (runState !== s.state || runTimer === null) runPhase(s.state === 'starting' ? 'Starting…' : 'Thinking…', true);
  runState = s.state;
}
function activityScroll() { $('events').scrollTop = $('events').scrollHeight; }
// Set while an animated follow is in flight. Its own scroll events must not read as
// reader input, or the follow would cancel halfway; and it only ever moves down, so
// an upward move is always the reader.
let autoScroll = false, lastScrollTop = 0;
function scrollBottom() {
  const scroller = $('conversation');
  // Assigning scrollTop aborts a running smooth scroll, so this is also the way out.
  autoScroll = false;
  scroller.scrollTop = scroller.scrollHeight;
  lastScrollTop = scroller.scrollTop;
  followTail = true;
  updateJumpButtons();
}
// A new card is entered from its heading, not its end: a long answer or tool log is
// read from where it starts, while a short card still lands at the bottom because
// the browser clamps the scroll.
function scrollToCard(card) {
  if (!card || typeof card.scrollIntoView !== 'function') { scrollBottom(); return; }
  autoScroll = true;
  // An explicit behavior overrides the CSS scroll-behavior, so the reduced-motion
  // preference has to be read here as well.
  const quiet = typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches;
  card.scrollIntoView({block: 'start', behavior: quiet ? 'auto' : 'smooth'});
  followTail = true;
  updateJumpButtons();
}
// Two floating jump buttons ride over the timeline: ↑ to the user turn just above
// the current position (then the one before it, and so on), ↓ to the newest
// message. Each is shown only when it would do something.
function userCards() { return [...$('history').children].filter(node => typeof node.className === 'string' && node.className.includes('turn user')); }
function atConversationBottom() {
  const scroller = $('conversation');
  return scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop <= 80;
}
function updateJumpButtons() {
  $('prev-input').hidden = userCards().length === 0;
  $('to-bottom').hidden = atConversationBottom();
}
function jumpToPrevInput() {
  const scroller = $('conversation');
  const cards = userCards();
  const above = cards.filter(card => (card.offsetTop || 0) < scroller.scrollTop - 4);
  const target = above.length ? above[above.length - 1] : cards[0];
  if (target && typeof target.scrollIntoView === 'function') target.scrollIntoView({block: 'start'});
  updateJumpButtons();
}
function jumpToBottom() {
  const scroller = $('conversation');
  // An explicit jump to the newest message is intent to follow it from here on.
  autoScroll = false;
  scroller.scrollTop = scroller.scrollHeight;
  lastScrollTop = scroller.scrollTop;
  followTail = true;
  updateJumpButtons();
}
// The pane's scroll handler, and the only place reader intent is read: a programmatic
// follow sets autoScroll, so its own downward events are skipped and cannot cancel the
// follow halfway, while an upward move is the reader taking over.
function onConversationScroll() {
  const scroller = $('conversation');
  if (autoScroll) {
    if (scroller.scrollTop > lastScrollTop) { lastScrollTop = scroller.scrollTop; updateJumpButtons(); return; }
    autoScroll = false;
  }
  lastScrollTop = scroller.scrollTop;
  followTail = atConversationBottom();
  updateJumpButtons();
  // Reach the top and load a few more older turns (the initial window is small).
  if (scroller.scrollTop <= 8 && historyOffset > 0 && !refreshing) loadHistory().catch(error);
}
function logDetails(node, title, value, open = false) {
  if (!value) return null;
  const details = text('details', '', 'tool-log'); details.open = open;
  details.append(text('summary', title), text('pre', value)); node.append(details);
  // The body is returned so a live step can keep writing into it as output
  // arrives, instead of waiting for the whole conversation to be repainted.
  return details.lastElementChild;
}
// The host parses an accepted assistant reply and ships the envelope with the
// turn (runner.HistoryTurn), so the browser never parses protocol JSON. Two
// parsers drifted once: the copy here lacked the loop's control-character repair,
// so a few stored replies rendered as raw protocol JSON. A turn the host could not
// parse arrives without an action and is shown as stored text.
function turnResponse(turn) {
  if (!turn || turn.Role !== 'assistant' || typeof turn.action !== 'string' || !turn.action) return null;
  const out = {action: turn.action, toolname: turn.toolname, payload: turn.payload, reason: turn.reason};
  // A batch arrives as the calls array beside the verbatim Content; a client never
  // reconstructs it from the text.
  if (Array.isArray(turn.calls) && turn.calls.length) out.calls = turn.calls;
  return out;
}
// ── API and small DOM helpers ───────────────────────────────
function clearPending() {
  const node = $('pending');
  node.replaceChildren();
  // A dragged card keeps its offset, so re-center before the next prompt.
  node.style.left = ''; node.style.top = ''; node.style.bottom = ''; node.style.transform = '';
  node.classList.remove('dragging');
  pendingID = null; pendingSession = null;
}
// A confirmation card floats over the conversation; let the user drag it by its
// handle out of the way. It stays clamped inside its parent, and its position
// resets whenever the prompt changes. Bound once (by delegation) so it survives
// the card being rebuilt for each prompt.
function freezeAt(el, left, top) {
  el.style.transform = 'none';
  el.style.bottom = '';
  el.style.left = left + 'px';
  el.style.top = top + 'px';
}
function savePosition(key, el) {
  try { localStorage.setItem(key, JSON.stringify({left: parseFloat(el.style.left) || 0, top: parseFloat(el.style.top) || 0})); } catch (_) {}
}
// Restore a remembered drag offset so the card reappears where the user left it.
function restorePosition(el, key) {
  let position = null;
  try { position = JSON.parse(localStorage.getItem(key) || 'null'); } catch (_) {}
  if (position && typeof position.left === 'number' && typeof position.top === 'number') freezeAt(el, position.left, position.top);
}
function initDraggable(el, handle, key) {
  if (!el || typeof el.addEventListener !== 'function') return;
  let drag = null;
  const clamp = (value, max) => Math.min(Math.max(0, Math.min(max, value)), Math.max(0, value));
  el.addEventListener('pointerdown', event => {
    if (event.button !== 0 || !event.target) return;
    if (handle && typeof event.target.matches === 'function' && !event.target.matches(handle)) return;
    const frame = el.parentElement && el.parentElement.getBoundingClientRect();
    if (!frame) return;
    const card = el.getBoundingClientRect();
    const left = card.left - frame.left, top = card.top - frame.top;
    freezeAt(el, left, top);
    drag = {id: event.pointerId, x: event.clientX, y: event.clientY, left, top, width: card.width, height: card.height};
    el.classList.add('dragging');
    try { el.setPointerCapture(event.pointerId); } catch (_) {}
    event.preventDefault();
  });
  el.addEventListener('pointermove', event => {
    if (!drag || event.pointerId !== drag.id) return;
    const frame = el.parentElement.getBoundingClientRect();
    freezeAt(el, clamp(drag.left + event.clientX - drag.x, frame.width - drag.width), clamp(drag.top + event.clientY - drag.y, frame.height - drag.height));
  });
  const end = event => {
    if (!drag || event.pointerId !== drag.id) return;
    drag = null;
    el.classList.remove('dragging');
    try { el.releasePointerCapture(event.pointerId); } catch (_) {}
    if (key) savePosition(key, el);
  };
  el.addEventListener('pointerup', end);
  el.addEventListener('pointercancel', end);
}
function initPendingDrag() { initDraggable($('pending'), '#pending-title'); }
// The reasoning card keeps its position across reasoning sessions, so it can be
// parked out of the way once and stays there (invisible between sessions).
function initReasoningDrag() { initDraggable($('reasoning-preview'), '#reasoning-preview h3', REASONING_POS_KEY); }
function showReasoning() { restorePosition($('reasoning-preview'), REASONING_POS_KEY); $('reasoning-preview').hidden = false; }
const text = (tag, value, className) => { const node = document.createElement(tag); node.textContent = value; if (className) node.className = className; return node; };
// A small inline spinner for a fetch that should not block the rest of the UI.
function spinner() { const node = text('span', '⏳', 'busy-indicator'); node.setAttribute('aria-hidden', 'true'); return node; }
function loadingNote(message) { const line = text('p', '', 'loading'); line.append(spinner(), text('span', message)); return line; }
function actionRow(buttons) { const row = text('div', '', 'pending-actions'); row.append(...buttons); return row; }
// Errors and notices share one top-center stack, so a transient message always
// looks and behaves the same wherever it originates. Each card self-dismisses on
// a timer (or on click); at most three are kept so a burst cannot bury the
// workspace.
function notify(message) {
  const host = $('error');
  if (!host) return;
  toastHost = host;
  const node = text('div', message, 'toast');
  node.onclick = () => node.remove();
  host.append(node);
  while (host.children.length > 3) host.firstElementChild.remove();
  setTimeout(() => node.remove(), 8000);
}
function error(e) { notify(e.message || String(e)); }
function toast(message) { notify(message); }
function showApp() { $('login').hidden = true; $('app').hidden = false; connectDiagnostics(); applyGroupsCollapsed(storedGroupsCollapsed()); loadGroups().catch(() => {}); }
function loginNeeded() { $('login').hidden = false; $('app').hidden = true; disconnect(); disconnectDiagnostics(); }
// The workspace shell starts hidden (see index.html), so a signed-out load never
// flashes it before the first request is answered. A 401 needs the login form; any
// other failure reveals the shell, so the user keeps the UI and the error toast
// rather than a blank page.
function bootFailed(e) {
  if (e && e.status === 401) { loginNeeded(); return; }
  if ($('app').hidden) showApp();
  error(e);
}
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
// The settings grid is collapsed on demand and the choice is remembered, like the
// theme: it is a preference of this browser, not of the session.
function configCollapsed() { return !!$('config-body').hidden; }
function applyConfigCollapsed(collapsed, remember = true) {
  $('config-body').hidden = collapsed;
  $('toggle-config').setAttribute('aria-expanded', String(!collapsed));
  if (!remember) return;
  try { localStorage.setItem(CONFIG_KEY, collapsed ? '1' : '0'); } catch (_) {}
}
function storedConfigCollapsed() { try { return localStorage.getItem(CONFIG_KEY) === '1'; } catch (_) { return false; } }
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
// applyLayoutDefaults is the boot case: honour a stored choice, else collapse on a
// phone and leave the wide layout alone. It runs once and again when the viewport
// crosses the breakpoint, because a rotated phone should not keep a desktop dock.
function applyLayoutDefaults() {
  const phone = phoneLayout();
  const storedComposer = storedChoice(COMPOSER_KEY);
  const storedConfig = storedChoice(CONFIG_KEY);
  applyComposerCollapsed(storedComposer === null ? phone : storedComposer, storedComposer !== null);
  applyConfigCollapsed(storedConfig === null ? phone : storedConfig, storedConfig !== null);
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

// ── Service manifest editor ────────────────────────────────
// One editor serves create and edit. Form state is the editable draft; TOML is
// generated from it, and switching back asks the server to normalize the raw
// TOML so the two views cannot disagree about what will be saved.
function serviceEditorEl(editor, part) {
  const p = editor.prefix;
  switch (part) {
    case 'goal': return $(p + '-goal');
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
  const workspace = serviceEditorEl(editor, 'workspace');
  if (workspace) workspace.value = draft.workspace || '';
  const role = serviceEditorEl(editor, 'role');
  paintServiceRoleOptions(role, draft.role);
  if (role) draft.role = role.value;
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
  $('edit-panel').hidden = false;
  const goal = serviceEditorEl(editor, 'goal');
  if (goal) goal.focus();
}
function closeServiceEdit() { $('edit-panel').hidden = true; }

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
  // The tab may disagree with the open session (browsing Services while a chat
  // is selected), and the bar is about the session, so both must agree.
  // A group view covers the conversation, including this bar. The bar describes a
  // service, and leaving it up showed that service's watchers and manifest inside
  // a group that has neither.
  if (groupName || sessionMode !== 'service' || selectedMode !== 'service' || !selected) { panel.hidden = true; controls(); return; }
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
// ── Rendering ───────────────────────────────────────────────
function diff(value) {
  const pre = text('pre', '', 'diff');
  const lines = String(value).split('\n');
  lines.forEach((line, index) => pre.append(text('span', line + (index < lines.length - 1 ? '\n' : ''), 'diff-line ' + (line.startsWith('+') ? 'diff-add' : line.startsWith('-') ? 'diff-remove' : ''))));
  return pre;
}
function prose(value) {
  const node = text('div', '', 'prose');
  String(value).split(/(```[\s\S]*?```)/g).forEach(part => {
    if (part.startsWith('```')) node.append(text('pre', part.slice(3, -3).replace(/^[\w+-]*\n/, '')));
    else node.append(text('span', part));
  });
  return node;
}
// A bounded-markdown budget. Replies longer than this skip the parser and
// render as plain text, so a very long "done" answer never silently degrades
// into an unrendered blob; the limit only bounds pathological parser work.
const markdownLimit = 400000;
function safeMarkdownURL(value) {
  if (!/^https?:\/\//i.test(value) || /[\s\u0000-\u001f\u007f-\u009f]/u.test(value)) return false;
  try { const url = new URL(value); return ['http:', 'https:'].includes(url.protocol) && !!url.hostname; } catch { return false; }
}
function completeProse(value) {
  value = String(value);
  const literal = why => { markdownFallback(why); return prose(value); };
  if (value.length > markdownLimit) return prose(value);
  if (!globalThis.marked?.parse || !globalThis.DOMPurify?.isSupported) return literal('marked or DOMPurify is not loaded');
  try {
    // Disable raw HTML and images before parsing into a DOM, preventing even
    // detached image elements from initiating model-controlled network requests.
    const escape = raw => raw.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;').replaceAll('"', '&quot;').replaceAll("'", '&#39;');
    const renderer = new marked.Renderer();
    renderer.html = token => escape(token.text);
    renderer.image = token => escape(token.text);
    const html = marked.parse(value, {async:false, gfm:true, renderer});
    const fragment = DOMPurify.sanitize(html, {
      RETURN_DOM_FRAGMENT:true,
      ALLOWED_TAGS:['p','br','hr','h1','h2','h3','h4','h5','h6','blockquote','ul','ol','li','pre','code','em','strong','del','table','thead','tbody','tr','th','td','a'],
      ALLOWED_ATTR:['href','title','start'],
      ALLOW_DATA_ATTR:false, ALLOW_ARIA_ATTR:false,
      ALLOWED_URI_REGEXP:/^https?:\/\//i
    });
    for (const link of fragment.querySelectorAll('a')) {
      const href = link.getAttribute('href');
      if (!href || !safeMarkdownURL(href)) link.removeAttribute('href');
      else { link.setAttribute('target', '_blank'); link.setAttribute('rel', 'noopener noreferrer'); }
    }
    const node = text('div', '', 'markdown');
    node.append(fragment);
    return node;
  } catch { return literal('the sanitizer rejected the rendered HTML'); }
}
// A silent fallback hid a real problem once: every reply looked unrendered with no
// signal why. Say it once per page (console only — the reader still gets plain
// text, as designed) so the cause is discoverable instead of guessed at.
let markdownWarned = false;
function markdownFallback(why) {
  if (markdownWarned || typeof console === 'undefined' || !console.warn) return;
  markdownWarned = true;
  console.warn('Markdown rendering fell back to plain text: ' + why);
}
const icons = {execute:'💻', remote:'🔐', read:'📖', write:'✍️', edit:'📝', websearch:'🔎', papersearch:'🧑‍🎓', mail:'✉️'};
// A read call reports its line window on the path ("main.go 100:249") rather than
// as a separate offset and limit row, matching how a reader thinks about a range.
function readPayload(node, value) {
  const hasOffset = value.offset !== undefined && value.offset !== null;
  const hasLimit = value.limit !== undefined && value.limit !== null;
  // The line range rides on the path ("main.go 84:97") rather than taking a
  // labelled row of its own: file and range are one thought, and it saves a row
  // on every read card.
  let range = '';
  if (hasOffset || hasLimit) {
    const start = hasOffset ? Math.max(1, Number(value.offset) || 1) : 1;
    range = hasLimit ? start + ':' + (start + Math.max(1, Number(value.limit) || 1) - 1) : start + ':\u2026';
  }
  if (value.path !== undefined) {
    node.append(text('div', 'path', 'field-label'), text('pre', String(value.path) + (range ? ' ' + range : '')));
  } else if (range) {
    node.append(text('div', 'Lines', 'field-label'), text('pre', range));
  }
  const extra = Object.fromEntries(Object.entries(value).filter(([key]) => !['path', 'offset', 'limit'].includes(key)));
  if (Object.keys(extra).length) rawDetails(node, extra);
}
function payload(node, value, limit = Infinity) {
  if (typeof value === 'string') { node.append(text('pre', value.slice(0, limit))); return; }
  if (!value || typeof value !== 'object') { if (value !== undefined) node.append(prose(String(value))); return; }
  // `dir` used to fall through to "Raw details", where a whole execute card showed a
  // JSON block holding nothing but the working directory. It is a property of the
  // command, so it rides directly above it as one muted line.
  const known = ['dir','path','host','cmd','source','query','sort','match','content','old_string','new_string','year_from','year_to','offset','limit','replace_all'];
  // An edit's two halves are one change, so they render as one diff: removed lines
  // then added lines, the way a patch reads, instead of two stacked blocks with
  // their own labels.
  const pair = value.old_string !== undefined && value.new_string !== undefined;
  for (const key of known) {
    if (value[key] === undefined) continue;
    if (pair && (key === 'old_string' || key === 'new_string')) {
      if (key === 'old_string') {
        const lines = String(value.old_string).split('\n').map(line => '-' + line);
        lines.push(...String(value.new_string).split('\n').map(line => '+' + line));
        node.append(diff(lines.join('\n').slice(0, limit)));
      }
      continue;
    }
    // The directory captions the command rather than being a field of its own: one
    // muted line above the command block, with no label row of its own.
    if (key === 'dir') { node.append(text('div', 'in ' + String(value[key]).slice(0, limit), 'tool-dir')); continue; }
    node.append(text('div', key === 'cmd' ? 'CMD' : key.replaceAll('_', ' '), 'field-label'));
    if (key === 'old_string' || key === 'new_string') node.append(diff(String(value[key]).slice(0, limit).split('\n').map(line => (key === 'old_string' ? '-' : '+') + line).join('\n')));
    else if (key === 'content') logDetails(node, 'Content', String(value[key]).slice(0, limit));
    else if (key === 'cmd') node.append(commandList(String(value[key]).slice(0, limit)));
        else node.append(text('pre', String(value[key]).slice(0, limit)));
  }
  const extra = Object.fromEntries(Object.entries(value).filter(([key]) => !known.includes(key)));
  if (Object.keys(extra).length) rawDetails(node, extra, limit);
}
// A chained command reads as one long wrapped line. The CLI breaks it at its
// operators and numbers the pieces, because the operators decide what still runs
// when an earlier command fails; a card does the same. shellSegments is
// presentation only, so nothing here is fed back into execution.
const commandListLimit = 12;
function commandList(command) {
  const segments = shellSegments(command);
  if (segments.length <= 1) return text('pre', command);
  const pre = text('pre', '', 'command-detail');
  segments.forEach((segment, i) => {
    if (i === commandListLimit) { pre.append(text('span', '        … +' + (segments.length - i) + ' more commands\n')); return; }
    pre.append(text('span', '  ' + String(i + 1).padStart(2) + ' ' + segment + '\n'));
  });
  return pre;
}
function rawDetails(node, value, limit = Infinity) {
  const details = text('details', 'raw-details'); details.append(text('summary', 'Raw details'), text('pre', JSON.stringify(value, null, 2).slice(0, limit))); node.append(details);
}

// ── Tool results ────────────────────────────────────────────
// The loop stores a tool result as a bracketed header plus the payload the model
// reads ([exec result]: exit code 0, then the output). The card does not need the
// header as text: it is a status chip, and the body is the card's one output
// disclosure. Parsing it here keeps the wire format untouched.
//
// The status is deliberately terse — "exit 0", "12–40 / 213", "3 replacements" —
// because it sits on the badge line and the body below it carries the detail.
function toolObservation(content) {
  const text = String(content || '');
  const nl = text.indexOf('\n');
  const head = (nl < 0 ? text : text.slice(0, nl)).trim();
  const rest = nl < 0 ? '' : text.slice(nl + 1);
  const ok = !/\[(tool error|exec error)\]|DECLINED|\bfailed\b/i.test(head + '\n' + rest.split('\n', 2).join('\n'));
  // `execute` and `exec` are both in the wild: the tool's name and the name in its
  // observation header drifted between builds, and an older transcript must still
  // render as a card rather than fall back to raw text.
  const m = /^\[(exec|execute|read|edit|write|remote|mail|tool|websearch|papersearch)(?: result| skipped|error)?\]\s*:?\s*(.*)$/i.exec(head);
  if (!m) return {chip: '', body: text, ok: true};
  const kind = m[1].toLowerCase();
  const status = m[2].trim();
  // Keys the tools write on their own lines, before the body proper.
  const fields = {};
  const body = [];
  for (const line of rest.split('\n')) {
    const kv = /^([A-Z][A-Z_ ]{2,}):\s*(.*)$/.exec(line);
    if (kv && !Object.prototype.hasOwnProperty.call(fields, kv[1])) { fields[kv[1]] = kv[2]; continue; }
    body.push(line);
  }
  const joined = body.join('\n');
  let chip = status;
  let good = ok;
  if (kind === 'exec' || kind === 'execute' || kind === 'remote') {
    const code = /exit code (-?\d+)/.exec(status);
    if (/timed out/i.test(status)) { chip = 'timed out'; good = false; }
    else if (/cancel|declined|skipped/i.test(status)) { chip = 'cancelled'; good = false; }
    else if (code) { chip = code[1] === '0' ? 'exit 0' : 'exit ' + code[1]; good = code[1] === '0'; }
    if (status && !code && !/timed out|cancel|declined|skipped/i.test(status)) { chip = status; good = false; }
  } else if (kind === 'read') {
    if (/DECLINED/i.test(rest)) { chip = 'skipped'; good = false; }
    else if (/(empty file)/i.test(rest)) chip = 'empty file';
    else if (fields.LINES) chip = fields.LINES.trim();
  } else if (kind === 'edit') {
    if (/DECLINED/i.test(rest)) { chip = 'skipped'; good = false; }
    else if (fields.REPLACED) chip = fields.REPLACED;
    if (fields.FIRST_CHANGED_LINE && fields.FIRST_CHANGED_LINE !== '0') chip += ' · line ' + fields.FIRST_CHANGED_LINE;
  } else if (kind === 'write') {
    if (/DECLINED/i.test(rest)) { chip = 'skipped'; good = false; }
    else if (fields.CREATED) chip = 'new file · ' + fields.CREATED;
  } else if (kind === 'tool') {
    // "[tool error]\nTOOL: x\nERROR: y": the error line is the whole story.
    chip = fields.ERROR ? 'error' : (head.replace(/^\[/, '').replace(/\].*/, '') || 'error');
    good = false;
  }
  const cleaned = joined.replace(/^\n+/, '').replace(/\n+$/, '');
  return {chip, body: cleaned, ok: good, fields};
}

// findToolStatus walks the card for its status chip. The chip lives in the
// badge line, so it is a grandchild; the test double implements children but not
// querySelector, and both paths are exercised by the harness.
function findToolStatus(node) {
  for (const child of node.children || []) {
    if (typeof child.className === 'string' && child.className.split(/\s+/).includes('tool-status')) return child;
    const found = findToolStatus(child);
    if (found) return found;
  }
  return null;
}

// attachToolOutput renders one tool result on the card its call created: the
// status becomes a chip beside the tool name and the body goes behind a single
// "Output" disclosure. A batch card has one block per call, so item names the
// block this result belongs to and the Output is appended there rather than at
// the card's end.
//
// The stored result is the whole record, so a live stream that produced the same
// bytes must not add a second one — callers check for an existing Output first.
function attachToolOutput(card, content, open = false, item = null) {
  const obs = toolObservation(content);
  const host = item || card;
  const status = findToolStatus(host);
  if (status && obs.chip) {
    status.textContent = obs.chip;
    status.className = obs.ok ? 'tool-status' : 'tool-status failed';
    status.hidden = false;
  }
  if (!obs.body) return null;
  return logDetails(host, 'Output', obs.body, open);
}
// callBody renders one tool call's arguments: a read window on its path, a
// numbered chained command, or the labelled payload. Shared by the single-call
// card and every call of a batch, so both shapes look the same.
function callBody(node, toolname, value) {
  if (toolname === 'read' && value && typeof value === 'object' && !Array.isArray(value)) readPayload(node, value);
  else if (['execute','remote'].includes(toolname) && typeof value === 'string') node.append(commandList(value));
  else payload(node, value);
}
function response(node, data) {
  const tool = data.action === 'tool';
  const batch = tool && Array.isArray(data.calls) && data.calls.length > 0;
  const badge = text('div', (tool ? (batch ? '⚙ ' + data.calls.length + ' calls' : (icons[data.toolname] || '📃') + ' ' + (data.toolname || 'Tool')) : ({done:'✅ Complete',ask:'🙋 Question',terminate:'🤚 Stopped',inform:'Report',yield:'Yield'}[data.action] || data.action)), data.action === 'done' ? 'badge complete' : 'badge');
  // A tool's status chip sits on the badge line and is filled in when the result
  // arrives: one small fact next to the name, instead of a heading inside the body.
  if (tool && !batch) badge.append(text('span', '', 'tool-status'));
  node.append(badge);
  if (data.reason) {
    // The reason is model prose like the payload, so it gets the same sanitized
    // Markdown rendering (and the same literal fallback) rather than plain text.
    // A tool card shows it as a one-line aside under the badge — it explains the
    // call, so it belongs with the call, not above a rule of its own.
    const reason = completeProse(data.reason); reason.className += ' reason-text';
    if (tool) node.append(reason);
    else node.append(text('div', 'Reason', 'field-label'), reason, text('hr', '', 'response-divider'));
  }
  if (batch) {
    // One block per call, in the order they ran, so the result that follows can be
    // read against the call it belongs to. The card is one step: a batch is one
    // decision to act.
    node.className += ' tool-card';
    data.calls.forEach((call, i) => {
      const item = text('div', '', 'call-item');
      const head = text('div', (icons[call.toolname] || '📃') + ' ' + (call.toolname || 'Tool'), 'call-head');
      head.append(text('span', '', 'tool-status call-status'));
      head.append(text('span', String(i + 1) + '/' + data.calls.length, 'call-index'));
      item.append(head);
      if (call.reason) { const why = completeProse(call.reason); why.className += ' reason-text'; item.append(why); }
      callBody(item, call.toolname, call.payload);
      node.append(item);
    });
  } else if (tool) { node.className += ' tool-card'; callBody(node, data.toolname, data.payload); }
  // A tool payload is a command, so it is handled above; every other action's
  // payload is the model talking to the reader — an answer, a question, or a stop
  // notice — and gets the same sanitized Markdown renderer. Rendering only 'done'
  // this way left an `ask` reply showing its raw "###" and "**" syntax, since an
  // ask is a recorded reply like any other, not a special short form.
  else if (typeof data.payload === 'string') node.append(completeProse(data.payload));
  else payload(node, data.payload);
  const extra = Object.fromEntries(Object.entries(data).filter(([key]) => !['action','toolname','reason','payload'].includes(key)));
  if (Object.keys(extra).length) rawDetails(node, extra);
}

// A turn's timestamp, shown as a compact local date/time on its card.
function formatTime(value) {
  if (!value) return '';
  const d = new Date(value);
  if (isNaN(d.getTime())) return '';
  const pad = n => String(n).padStart(2, '0');
  return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + ' ' + pad(d.getHours()) + ':' + pad(d.getMinutes());
}
// Schedules are precise to the second: "next wake" is an operational deadline,
// not a chat timestamp.
function formatTimeExact(value) {
  const base = formatTime(value);
  if (!base) return '';
  const d = new Date(value);
  const pad = n => String(n).padStart(2, '0');
  return base + ':' + pad(d.getSeconds());
}
// The sidebar is narrow: today only needs the clock, another day needs the date.
function formatWakeShort(value) {
  if (!value) return '';
  const d = new Date(value);
  if (isNaN(d.getTime())) return '';
  const pad = n => String(n).padStart(2, '0');
  const time = pad(d.getHours()) + ':' + pad(d.getMinutes()) + ':' + pad(d.getSeconds());
  const today = new Date();
  return d.toDateString() === today.toDateString() ? time : pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + ' ' + time;
}
function stampTime(node, value) {
  const label = formatTime(value);
  if (label) node.append(text('time', label, 'turn-time'));
}
// A service report is a first-class card, not just another assistant turn; a
// yield is the explicit "nothing to do" card. Chat keeps the neutral marker.
function actionHeading(action) {
  if (action === 'inform') return '📢 PAI';
  if (action === 'yield') return '⏸️ PAI';
  return '✦ PAI';
}
// A delivered message is stored as a bracketed header, an arrival time, then the
// words (see role.mailTurn). The first two are metadata, so the card paints them
// as a heading and a quiet stamp instead of leaving them inside the prose. A turn
// from an older build has no timestamp line; it still parses, and shows as it did.
function mailParts(content) {
  const nl = content.indexOf('\n');
  const head = (nl < 0 ? content : content.slice(0, nl)).trim();
  if (!head.startsWith('[') || !head.endsWith(']')) return null;
  let rest = nl < 0 ? '' : content.slice(nl + 1);
  let when = '';
  const stamp = rest.match(/^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})\n?/);
  if (stamp) { when = stamp[1]; rest = rest.slice(stamp[0].length); }
  return {heading: head.slice(1, -1), when, body: rest};
}
// A compaction checkpoint is stored exactly as chat.SummaryMessage writes it: the
// internal label "[conversation summary so far]" on its own line, then the model's
// summary. The label belongs in the card heading, not in the text the reader reads
// — it used to leak into the prose. A checkpoint from an older build keeps its
// whole content.
function summaryParts(content) {
  const nl = content.indexOf('\n');
  const head = (nl < 0 ? content : content.slice(0, nl)).trim();
  if (head !== '[conversation summary so far]') return content;
  return nl < 0 ? '' : content.slice(nl + 1);
}
function renderTurns(turns) {
  // A tool reply can carry several calls, so results arrive as a run of turns
  // after one card. queue holds the call blocks still waiting for theirs; a
  // single call is a one-block queue, which keeps both shapes on one path.
  let toolCard = null;
  let queue = [];
  const cards = [];
  (turns || []).forEach((turn, i) => {
    if (turn.Kind === 'tool_result') {
      // Normally this result follows the call card that produced it. A result with
      // no call in this window (an older turn, or a window that starts mid-pair)
      // still gets a card, so nothing is silently dropped.
      let target = null;
      if (queue.length) { target = queue.shift(); toolCard = target.card; }
      if (!toolCard) {
        toolCard = text('article', '', 'turn assistant tool-card');
        const head = text('div', '⚙ Tool result', 'badge');
        head.append(text('span', '', 'tool-status'));
        toolCard.append(head);
        stampTime(toolCard, turn.At);
        $('history').append(toolCard);
      }
      cards.push(toolCard);
      attachToolOutput(toolCard, turn.Content, false, target && target.item);
      if (!queue.length) toolCard = null;
      return;
    }
    const parsed = turn.Role === 'assistant' ? turnResponse(turn) : null;
    // Peer mail shares the user role but is not the reader's own voice, so it
    // gets its own card and is excluded from the user-input navigation above. A
    // summary checkpoint is not a reply either: it is the model's stand-in for
    // the turns it replaced, so it gets its own heading and a dashed card.
    const mail = turn.Kind === 'mail';
    const letter = mail ? mailParts(turn.Content) : null;
    const summary = turn.Kind === 'summary' ? summaryParts(turn.Content) : null;
    const article = text('article', '', 'turn ' + (mail ? 'mail' : turn.Role === 'user' ? 'user' : 'assistant') + (summary !== null ? ' summary' : ''));
    if (parsed && (parsed.action === 'inform' || parsed.action === 'yield')) article.classList.toggle('action-' + parsed.action, true);
    if (!parsed || parsed.action !== 'tool') {
      const heading = mail ? (letter ? '✉️ ' + letter.heading : '✉️ Mail') : summary !== null ? '🗜️ Summary' : turn.Role === 'user' ? 'You' : actionHeading(parsed && parsed.action);
      article.append(text('div', heading, 'turn-heading'));
    }
    // Only a plain user instruction is a rewind point; ask-answers and tool
    // results share the user role but are not instructions.
    if (turn.Role === 'user' && turn.Kind === 'input') {
      const button = text('button', '↩ from here', 'rewind');
      button.type = 'button';
      button.title = 'Rewind the conversation to before this instruction';
      button.onclick = () => rewind(historyOffset + i, turn.Content);
      article.append(button);
    }
    // Essential is a per-turn, revocable flag: an essential turn is never elided and
    // the summarizer keeps its content. Only a stored turn has a Seq to key on, so a
    // just-streamed card gets the control once it appears in history.
    if (turn.Seq) {
      const essential = text('button', turn.essential ? '★ Essential' : '☆ Essential', 'essential-toggle' + (turn.essential ? ' on' : ''));
      essential.type = 'button';
      essential.style.right = (turn.Role === 'user' && turn.Kind === 'input') ? '94px' : '10px';
      essential.title = turn.essential ? 'Essential — never elided; the summary keeps it. Click to revoke.'
        : 'Mark essential: never elided; the summary keeps its content';
      essential.onclick = () => setEssential(turn.Seq, !turn.essential);
      article.append(essential);
    }
    if (letter) {
      // The header already names the sender and the moment, so the corner clock
      // would repeat it; show it only when the turn predates the stamp line.
      if (letter.when) article.append(text('div', letter.when, 'mail-stamp'));
      article.append(prose(letter.body));
    } else if (summary !== null) article.append(completeProse(summary));
    else if (parsed) response(article, parsed); else article.append(prose(turn.Content));
    if (!letter || !letter.when) stampTime(article, turn.At);
    $('history').append(article); cards.push(article);
    if (parsed && parsed.action === 'tool') {
      const items = [...article.children].filter(n => typeof n.className === 'string' && n.className.split(/\s+/).includes('call-item'));
      queue = items.length ? items.map(item => ({card: article, item})) : [{card: article, item: null}];
      toolCard = article;
    } else {
      toolCard = null;
      queue = [];
    }
  });
  return cards;
}
// Marking a turn essential changes the projection, so the runtime retires and SSE
// closes: refresh both views (the conversation's stars and the inspector) and
// reconnect under a new generation, like a context override.
async function setEssential(seq, on) {
  if (!selected || sessionBusy || contextApplying) return;
  const name = selected;
  let version = generation;
  contextApplying = true;
  let ok = true;
  try { await api('context', {name, seq, action: on ? 'essential' : 'unessential', content: ''}); }
  catch (e) { ok = false; if (name === selected && version === generation) error(e); }
  contextApplying = false;
  if (!ok || name !== selected || version !== generation) return;
  disconnect(); version = ++generation;
  toast(on ? 'Marked essential.' : 'Essential revoked.');
  try { await refreshHistory(); await loadContext(); } catch (e) { error(e); }
  if (version !== generation) return;
  await loadSnapshot(); if (version === generation) connect();
}
// A running command reports its output as many small chunks. Repainting the
// conversation for each one would rebuild up to 200 cards and fetch history again,
// so write into the log node the last paint left instead — the way the activity
// panel streams — and only fall back to a refresh when that node is gone (a chunk
// arriving before the first paint, or after the step's card was rebuilt).
function streamStepOutput(step) {
  if (!step.log || step.log.isConnected === false) { scheduleHistory(); return; }
  step.log.textContent = step.output;
  step.log.scrollTop = step.log.scrollHeight;
}
function paintConversation() {
  $('history').replaceChildren(); const cards = renderTurns(durable);
  const used = new Set();
  // A call block within a batch card, matched by name and argument. The live feed
  // addresses a call by name, so a batch needs the same lookup a single card gets.
  const callItem = (card, index) => {
    const items = [...(card.children || [])].filter(n => typeof n.className === 'string' && n.className.split(/\s+/).includes('call-item'));
    return items[index] || null;
  };
  for (const step of liveSteps) {
    let match = -1, index = -1;
    for (let i = Math.max(0, step.floor - historyOffset); i < durable.length; i++) {
      const p = turnResponse(durable[i]);
      if (!p || p.action !== 'tool' || used.has(i)) continue;
      const calls = p.calls || [{toolname: p.toolname, payload: p.payload}];
      const at = calls.findIndex(call => {
        if (call.toolname !== step.call.Name) return false;
        const value = typeof call.payload === 'string' ? call.payload : call.payload && (call.payload.cmd || call.payload.path);
        return !value || [step.call.Detail, step.call.Target].includes(value);
      });
      if (at < 0) continue;
      match = i; index = at; used.add(i); break;
    }
    let card, host;
    if (match >= 0) {
      card = cards[match];
      host = callItem(card, index) || card;
    }
    if (card) {
      // The stored result is the record: once it is in the history, the live step
      // must not draw a second copy of the same bytes. Until then the block shows
      // the one Output it is producing, and the status chip says which state it is
      // in, so "Result" and "Execution log" never sit side by side saying the same
      // thing.
      const next = durable[match + index + 1];
      const represented = !!next && next.Kind === 'tool_result';
      if (represented) { step.log = null; continue; }
      const chip = findToolStatus(host);
      if (chip) {
        const failed = !!step.result && !step.result.OK && !step.result.Skipped;
        chip.textContent = step.result ? (step.result.Skipped ? 'skipped' : step.result.OK ? 'ok' : 'failed') : 'running…';
        chip.className = failed ? 'tool-status failed' : 'tool-status';
        chip.hidden = false;
      }
      step.log = step.output ? logDetails(host, 'Output', step.output, !step.result) : null;
      const body = step.result ? [step.result.Message, step.result.Detail].filter(Boolean).join('\n') : '';
      if (body && !step.log) logDetails(host, 'Output', body);
    }
  }
  updateJumpButtons();
  return cards;
}
// ── History and session metadata ────────────────────────────
function sessionMetadata(meta = {}) {
  // The open session's kind is a fact about the session; the sidebar tab is the
  // reader's choice. They may disagree, so this records the kind instead of
  // switching the tab — a periodic history refresh must not yank the reader back
  // to Chat (or Services).
  if (typeof meta.mode === 'string' && meta.mode) selectedMode = meta.mode === 'service' ? 'service' : 'chat';
  modelMetadata(meta.model);
  savedCwd = typeof meta.cwd === 'string' ? meta.cwd : '';
  if (!cwdDirty) $('session-working-dir').value = savedCwd;
  workingDirControls();
  savedRole = typeof meta.role === 'string' ? meta.role.trim() : '';
  const roleSelect = $('session-role-select');
  // Preserve an unsaved role choice across the frequent history/snapshot
  // refreshes, exactly as model drafts are kept.
  if (!roleDirty) roleSelect.value = [...roleSelect.children].some(option => option.value === savedRole) ? savedRole : '';
}
async function loadHistory(reset = false, forceBottom = false) {
  const version = generation, request = ++historyRequest;
  const scroller = $('conversation');
  // A session switch clears the pane before the fetch, so say the transcript is
  // on its way rather than showing an empty conversation. paintConversation
  // replaces it; the finally below drops it if nothing painted (a failure, or a
  // load another request superseded). blank also means "first paint here", which
  // is why it is read before the placeholder is inserted.
  const blank = !$('history').children.length;
  if (blank) $('history').replaceChildren(loadingNote('Loading the conversation…'));
  try {
    let probe = await api(query('history', 0, 1));
    if (version !== generation || request !== historyRequest) return;
    const offset = reset ? (durable.length ? historyOffset : Math.max(0, probe.total - 30)) : Math.max(0, historyOffset - 30);
    const wanted = reset ? probe.total - offset : historyOffset - offset;
    if (!reset && !wanted) return;
    let collected = [], meta = probe, position = offset;
    do {
      meta = await api(query('history', position, Math.max(1, Math.min(200, wanted - collected.length))));
      if (version !== generation || request !== historyRequest) return;
      const turns = meta.turns || []; collected.push(...turns); position += turns.length;
      if (!turns.length || position >= meta.total) break;
    } while (collected.length < wanted);
    const next = reset ? collected : collected.concat(durable);
    const changed = historyOffset !== offset || JSON.stringify(next) !== JSON.stringify(durable);
    const initial = blank;
    const top = scroller.scrollTop, height = scroller.scrollHeight;
    const follow = followTail;
    // Where the painted window ended, so everything past it after the reload is new.
    const shownEnd = historyOffset + durable.length;
    // Bound the window when the reader is at the bottom; older turns reload from
    // the store on scroll-up, so a very long session does not grow without limit.
    let trimmed = 0;
    if (next.length > historyLimit && follow) { trimmed = next.length - historyLimit; next.splice(0, trimmed); }
    durable = next; historyOffset = offset + trimmed; historyTotal = meta.total;
    let cards = null;
    if (changed || initial) cards = paintConversation();
    sessionMetadata(meta);
    if (!durable.length && (changed || initial)) { const welcome = text('div', '', 'empty'); welcome.append(text('h3', 'Best partner, PAI!'), text('p', 'Give PAI an instruction below.')); $('history').append(welcome); }
    // A trimmed window still maps through the offset it kept: new turns begin at
    // shownEnd, which shifts by exactly the number of dropped cards.
    const appended = cards && historyOffset + durable.length > shownEnd ? cards[shownEnd - historyOffset] : null;
    if (forceBottom || initial) scrollBottom();
    else if (changed && follow) { if (appended) scrollToCard(appended); else scrollBottom(); }
    else if (changed) scroller.scrollTop = reset ? top : top + scroller.scrollHeight - height;
  } finally {
    if (blank && $('history').firstElementChild && $('history').firstElementChild.className === 'loading') $('history').replaceChildren();
  }
}
async function refreshHistory() {
  if (refreshing) { refreshAgain = true; return; }
  refreshing = true;
  try { do { refreshAgain = false; if (selected) await loadHistory(true); } while (refreshAgain); }
  catch (e) { error(e); } finally { refreshing = false; if (sessionMode === 'service') scheduleService(); }
}
function scheduleHistory() { clearTimeout(refreshTimer); refreshTimer = setTimeout(refreshHistory, 150); }
// ── Snapshot, prompts, live updates ─────────────────────────
function tokenCount(n) {
  n = Number(n) || 0;
  if (n >= 1e6) return (n / 1e6).toFixed(1).replace(/\.0$/, '') + 'M';
  if (n >= 1000) return (n / 1000).toFixed(1).replace(/\.0$/, '') + 'k';
  return String(n);
}
// The last snapshot's usage fields, kept so the estimate and the provider's own
// numbers can be painted from one place.
let usageState = {};
function usageSnapshot(s) { usageState = s || {}; paintTokens(); }
// Provider-reported spend, this round and for the run. The context figure is not
// here: it belongs to the context panel, and it is the projection's rather than
// the last request's prompt size (see paintContextUsage).
//
// The cache share is shown only when the provider reports one: most
// OpenAI-compatible servers say nothing about their prefix cache, and a silent
// 0 is not a miss, so rendering "cache 0%" would be a lie.
function paintTokens() {
  const s = usageState;
  const node = $('token-usage'), round = $('token-round'), run = $('token-total');
  round.textContent = ''; run.textContent = ''; node.title = ''; node.hidden = true;
  if (s.usage_calls > 0) {
    const total = s.total_usage, latest = s.usage;
    const cached = latest.Cached > 0 && latest.Prompt > 0;
    const share = cached ? Math.round(100 * latest.Cached / latest.Prompt) : 0;
    round.textContent = `Round · in ${tokenCount(latest.Prompt)}`
      + (cached ? ` · cache ${share}%` : '')
      + ` · out ${tokenCount(latest.Completion)}`;
    run.textContent = `Run · in ${tokenCount(total.Prompt)} · out ${tokenCount(total.Completion)} · total ${tokenCount(total.Total)}`;
    node.title = `Latest request: sent ${tokenCount(latest.Prompt)} · received ${tokenCount(latest.Completion)} · total ${tokenCount(latest.Total)}.`
      + (cached ? ` ${tokenCount(latest.Cached)} of the prompt (${share}%) came from the provider's prefix cache.` : '')
      + ' This run covers this worker runtime only; resuming a retired runtime starts fresh.';
    node.hidden = false;
  }
  paintContextUsage();
}

// The panel's context figure is the projection of what the next request would
// send. The provider's own prompt size is exact but only changes on the next
// request, so right after a manual compress it still counts the span that was just
// summarized and the context looks larger than before. The projection is
// recomputed from the stored turns, so it answers "am I about to compress?"
// immediately after a compaction or a card edit.
function paintContextUsage() {
  const s = usageState, estimate = contextEstimate;
  const block = $('context-usage'), line = $('context-size'), detail = $('context-detail');
  line.textContent = ''; detail.textContent = ''; block.title = '';
  if (!estimate || !estimate.turns) return;
  const budget = s.context_tokens > 0
    ? ` / ${tokenCount(s.context_tokens)} (${Math.round(100 * estimate.tokens / s.context_tokens)}%)`
    : '';
  // Two lines: the figure and its budget stay readable at panel width, and the
  // qualifiers sit underneath instead of squeezing it.
  line.textContent = `Context · ~${tokenCount(estimate.tokens)}${budget}`;
  detail.textContent = `estimated · ${estimate.turns} turns`;
  // The estimate is calibrated against what this session's provider actually counted
  // on its last request; say so when that correction is in play.
  const scale = Number(estimate.scale) || 0;
  block.title = 'The size the next request would send, estimated from its bytes: ASCII at four bytes per token, everything else at two, so CJK and code are not undercounted.'
    + (scale > 0 && scale !== 1 ? ` Calibrated ×${scale.toFixed(2)} against the provider's own count for this session.` : '')
    + (s.usage_calls > 0 ? ` The last request reported ${tokenCount(s.usage.Prompt)} prompt tokens.` : '')
    + (s.context_tokens > 0 ? ` Compaction summarizes older turns once a prompt exceeds ${tokenCount(s.context_tokens)} tokens.` : '');
}
function snapshot(s) {
  usageSnapshot(s);
  modelBlocked = ['busy','starting'].includes(s.state) || s.phase === 'starting' || s.queued > 0 || !!s.pending;
  sessionBusy = ['busy','starting'].includes(s.state);
  if (!trustAllApplying) $('trust-all').checked = !!s.trust_all;
  if (!commandTrustApplying) $('trust-sudo').checked = (s.trusted_cmds || []).includes('sudo');
  liveModel = typeof s.model === 'string' ? s.model.trim() : '';
  if (!modelDirty) $('session-model').value = liveModel || savedModel || defaultModel;
  modelControls();
  controls();
  runSnapshot(s);
  if (s.state !== 'busy' || s.pending) flushReasoning();
    else if (s.reasoning !== undefined) {
      thinking = String(s.reasoning).slice(-liveTextLimit);
      $('reasoning-text').textContent = thinking;
      if (thinking) showReasoning(); else $('reasoning-preview').hidden = true;
      $('reasoning-text').scrollTop = $('reasoning-text').scrollHeight;
    }
  const detail = s.active_tool ? statusText(s.active_tool.Detail) : '';
    $('state-icon').textContent = statusIcon(s);
    $('state-icon').className = 'status-icon' + (spinningPhases.has(s.phase) && !s.pending ? ' busy-indicator' : '');
    const full = phaseLabel(s) + (detail ? ' · ' + detail : '');
    $('state').textContent = (full.length > 160 ? full.slice(0, 159) + '…' : full) + (s.queued > 0 ? ' · ' + s.queued + ' queued' : '') + (s.error ? ' · ' + s.error : '');
    $('state').title = full;
  if (!s.pending) { clearPending(); return; }
  const p = s.pending, name = selected;
  // Every live event includes a snapshot; leave the same form (and focus/draft)
  // intact, including the initial snapshot delivered after an SSE reconnect.
  if (pendingID === p.id && pendingSession === name) return;
  clearPending(); pendingID = p.id; pendingSession = name;
  const title = text('h3', p.kind === 'confirm' ? 'Confirmation required' : 'Question'); title.id = 'pending-title';
  flushReasoning();
  $('pending').append(title);
  if (p.kind === 'confirm' && p.tool) {
    const tool = p.tool;
    let heading = '🔧 ' + (tool.Name || 'Tool') + (tool.Target ? ' · ' + tool.Target : '');
    if (tool.Dir) heading += ' (in ' + tool.Dir + ')';
    $('pending').append(text('div', heading, 'confirmation-heading'));
    if (tool.Detail) {
      const shell = ['execute','remote'].includes(tool.Name);
      const segments = Array.isArray(tool.CommandSegments) && tool.CommandSegments.length ? tool.CommandSegments : null;
      if (segments) {
        // The server split the chain once (Go's tool.SplitSegments) and flagged
        // the untrusted indices, so mark exactly those.
        const pre = text('pre', '', 'command-detail');
        const bad = new Set(Array.isArray(tool.UntrustedSegments) ? tool.UntrustedSegments : []);
        segments.forEach((segment, i) => pre.append(text('span', segment + (i < segments.length - 1 ? '\n' : ''), bad.has(i) ? 'cmd-untrusted' : '')));
        $('pending').append(pre);
      } else {
        $('pending').append(text('pre', shell ? shellSegments(tool.Detail).join('\n') : tool.Detail, 'command-detail'));
      }
      if (shell) {
        const original = text('details', '');
        const command = document.createElement('textarea'); command.value = tool.Detail; command.readOnly = true;
        command.setAttribute('aria-label', 'Original command for copying');
        original.append(text('summary', 'Original command'), command); $('pending').append(original);
      }
    }
    if (tool.Source) $('pending').append(text('p', 'source: ' + tool.Source, 'reason'));
    if (tool.Body) {
      $('pending').append(text('p', 'request body:', 'reason'));
      $('pending').append(text('pre', tool.Body, 'command-detail'));
    }
    if (tool.Reason) $('pending').append(text('p', tool.Reason, 'reason'));
    if (tool.Diff) $('pending').append(diff(tool.Diff));
  }
  if (p.title) $('pending').append(text('p', p.title, 'prompt-question'));
  const reply = async (answer, choice) => {
    try { await api('reply', {name, prompt_id:p.id, text:answer, choice}); if (name === selected) await loadSnapshot(); }
    catch (e) { error(e); if (name === selected) await loadSnapshot(); }
  };
  if (p.kind === 'confirm') {
    const untrusted = Array.isArray(p.untrusted) ? p.untrusted : [];
    if (untrusted.length) {
      // A chained command needs approval for specific programs (or a file change
      // for its directory): offer to trust for this run or for good.
      const label = p.trust_target === 'path' ? 'outside trusted paths: ' :
        p.trust_target === 'tool' ? 'tool not trusted: ' : 'not trusted: ';
      $('pending').append(text('p', '⚠ ' + label + untrusted.join(', '), 'untrusted-names'));
      const once = text('button', 'Once'), session = text('button', 'Trust session'), always = text('button', 'Always'), no = text('button', 'Decline');
      once.className = 'primary'; session.className = 'secondary'; always.className = 'secondary'; no.className = 'caution';
      once.onclick = () => reply('', 'once'); session.onclick = () => reply('', 'session');
      always.onclick = () => reply('', 'always'); no.onclick = () => reply('', 'deny');
      // Project tools are session-only; the server omits persist for them.
      $('pending').append(actionRow(p.persist === false ? [once, session, no] : [once, session, always, no]));
    } else {
      const yes = text('button', 'Approve'), no = text('button', 'Decline');
      yes.className = 'primary'; no.className = 'caution';
      yes.onclick = () => reply('', 'once'); no.onclick = () => reply('', 'deny'); $('pending').append(actionRow([yes, no]));
    }
  }
}
async function loadSnapshot() {
  const version = generation;
  try { const s = await api(query('snapshot', 0)); if (version === generation) snapshot(s); }
  catch (e) { if (version !== generation) return; if (e.status === 404) { stopRunProgress(); usageSnapshot({}); $('state').textContent = 'Stored session · no live runtime'; clearPending(); liveModel = ''; modelBlocked = false; sessionBusy = false; modelControls(); controls(); await loadHistory(true); } else error(e); }
}
function disconnect() { stopRunProgress(); clearReasoning(); if (stream) stream.close(); stream = null; clearTimeout(retry); retry = null; retryDelay = 2500; clearTimeout(refreshTimer); }
function connect() {
  if (!selected || !$('login').hidden || stream) return;
  clearTimeout(retry); retry = null;
  const version = generation;
  stream = new EventSource('/api/events?name=' + encodeURIComponent(selected));
  const connection = stream;
  lastEventAt = Date.now();
  stream.onopen = () => {
    if (version !== generation || stream !== connection) return;
    retryDelay = 2500;
  };
  stream.onmessage = e => {
    if (version !== generation || stream !== connection) return;
    lastEventAt = Date.now();
    retryDelay = 2500;
    const event = JSON.parse(e.data);

    if (!['reasoning','notice','snapshot'].includes(event.type)) flushReasoning();
    snapshot(event.snapshot);
    if (event.data !== undefined) {
      activity(event);
    }
    if (['snapshot','busy','awaiting','done','terminate','stopped','suspended','parked','prompt','prompt_replied','user','session'].includes(event.type)) scheduleHistory();
    // The service bar is a durable view, not a transcript card: refresh it on every
    // event so its state and next wake track the scheduler, not only history loads.
    if (sessionMode === 'service') scheduleService();
    scheduleContext();
  };
  stream.onerror = () => {
    if (version !== generation || stream !== connection) return;
    stopRunProgress();
    stream.close(); stream = null;
    // A missing/evicted runtime is normal. Polling also discovers later sends;
    // the delay grows while the server stays unreachable and resets on an open.
    const wait = retryDelay;
    retryDelay = Math.min(retryDelay * 2, RETRY_DELAY_MAX);
    retry = setTimeout(async () => {
      if (version !== generation) return;
      // Recover even if the snapshot fetch fails; a rejected callback would
      // otherwise skip connect() and leave the UI frozen on a stale phase.
      try { await loadSnapshot(); scheduleHistory(); } catch (_) {}
      if (version === generation) connect();
    }, wait);
  };
}
// ── Context inspector ───────────────────────────────────────
// The drawer shows the exact message list a send would use: the system head, one
// card per stored turn with why it is (or is not) sent, and the system tail. It
// reads /api/context, which reconstructs the same replay, override and elision
// the loop applies — what compaction did, not a guess. The cards are windowed:
// the newest page loads first and older pages are fetched as the reader reaches
// the top, so a long transcript is never sent whole.
const contextLabels = {sent:'sent', elided:'elided', trimmed:'over-ran', edited:'edited', dropped:'dropped', summarized_away:'summarized away', capped:'capped'};
const contextPage = 30;
let contextTimer = null;
// The loaded window: cards is contiguous, offset is the index of its first card,
// total is the transcript length. offset > 0 means older cards exist above it.
let contextCards = [], contextOffset = 0, contextTotal = 0, contextBox = null, contextLoading = false;
// The projection's estimated prompt size, primed even while the inspector is
// closed: it is what the token line shows before a run reports real usage.
let contextEstimate = null;
function contextOpen() { return $('app').classList.contains('context-open'); }
function setContextOpen(on) {
  $('app').classList.toggle('context-open', on);
  $('show-context').checked = on;
  if (on) loadContext();
}
function contextURL(name, offset, limit) {
  return 'context?name=' + encodeURIComponent(name) + '&offset=' + offset + '&limit=' + limit;
}
// Follow the tail only while the reader is at the bottom of it: once they have
// scrolled back, a background refresh must not yank the view away from them.
function atContextTail() { return contextOffset + contextCards.length >= contextTotal; }
function atContextBottom() { const b = $('context-body'); return b.scrollHeight - b.scrollTop - b.clientHeight < 120; }
function scheduleContext() {
  clearTimeout(contextTimer);
  contextTimer = setTimeout(() => {
    if (!selected) return;
    // The panel's context figure is the projection, so the probe earns its request
    // even with the inspector closed; only the page itself needs the overlay open.
    if (!contextOpen()) { loadContext(false).catch(error); return; }
    if (atContextTail() && atContextBottom()) loadContext();
  }, 200);
}
// Card size in bytes, counting UTF-8 like the server does: compaction's
// elide_min_bytes and the tool-output caps compare Go's len(), and String.length
// counts UTF-16 code units, so it under-reports anything outside the BMP.
function byteSize(value) { return tokenCount(new TextEncoder().encode(String(value ?? '')).length) + ' B'; }
// The inspector shows the bytes a send would use, so every card body is raw text:
// no Markdown, no fence handling. What is rendered here has to be exactly what the
// model receives, or the view cannot be trusted to compare against.
function contextRaw(value) { return text('pre', String(value ?? '')); }
// Surgery is only meaningful on a card that is actually sent; a summarized-away
// or capped turn is outside the replay window, so an override on it would change
// nothing. The inspector says so instead of offering a control that is a no-op.
function contextEditable(card) {
  return ['sent', 'elided', 'trimmed', 'edited', 'dropped'].includes(card.state);
}
let contextApplying = false;
function contextCard(card) {
  const node = text('article', '', 'ctx-card' +
    (card.kind === 'input' ? ' ctx-turn' : '') +
    (card.essential ? ' ctx-essential-card' : ''));
  const head = text('div', '', 'ctx-head');
  const sent = card.state === 'sent' || card.state === 'edited';
  head.append(
    text('span', '#' + card.seq, 'ctx-seq'),
    text('span', statusText((card.kind || card.role || 'turn').replaceAll('_', ' ')), 'ctx-kind'),
    text('span', byteSize(sent ? card.sent : card.original), 'ctx-size'),
    text('span', contextLabels[card.state] || card.state, 'ctx-badge state-' + card.state),
  );
  const body = text('div', '', 'ctx-body');
  if (sent) {
    body.append(contextRaw(card.sent));
    // An edit hides the stored text; keep it one click away so the surgery is
    // always reversible against what it replaced.
    if (card.state === 'edited') {
      const detail = document.createElement('details');
      detail.append(text('summary', 'show the stored original'), contextRaw(card.original));
      body.append(detail);
    }
  } else if (card.state === 'elided' || card.state === 'trimmed') {
    body.append(contextRaw(card.sent));
    const detail = document.createElement('details');
    // The two read differently: one dropped aged-out tool output, the other dropped
    // text the model wrote after its action, which is worth seeing rather than
    // silently trusting.
    detail.append(text('summary', card.state === 'trimmed'
      ? 'show what the model wrote past its action (' + byteSize(card.original) + ')'
      : 'show the original (' + byteSize(card.original) + ')'), contextRaw(card.original));
    body.append(detail);
  } else {
    body.append(text('div', 'not sent — ' + (contextLabels[card.state] || card.state), 'ctx-muted'), contextRaw(card.original));
  }
  const actions = text('div', '', 'ctx-actions');
  node.append(head, body, actions);
  fillContextActions(actions, body, card);
  return node;
}
// fillContextActions rebuilds a card's action row, so Cancel can restore it after
// an inline edit without a round trip.
function fillContextActions(actions, body, card) {
  actions.replaceChildren();
  if (!contextEditable(card)) {
    actions.append(text('span', card.state === 'capped'
      ? 'not editable — beyond max_turns'
      : 'not editable — before the last summary', 'ctx-note'));
    return;
  }
  const frozen = !selected || sessionBusy || contextApplying;
  if (sessionBusy) actions.append(text('span', 'editing is paused while the session runs', 'ctx-note'));
  const button = (label, cls, title, fn) => {
    const b = text('button', label, 'ctx-btn' + (cls ? ' ' + cls : ''));
    b.type = 'button'; b.title = title; b.disabled = frozen; b.onclick = fn;
    return b;
  };
  actions.append(button('Edit…', '', 'Replace this turn with your own text', () => beginContextEdit(actions, body, card)));
  if (card.state !== 'dropped') {
    actions.append(button('Drop', 'ctx-danger', 'Omit this turn from what is sent', () => applyContextOverride(card.seq, 'drop', '')));
  }
  // Essential is independent of the surgery above: a turn can be edited/dropped and
  // still marked, and marking never rewrites the stored text.
  actions.append(button(card.essential ? '★ Essential' : '☆ Essential', card.essential ? 'ctx-essential on' : 'ctx-essential',
    card.essential ? 'Essential — never elided; the summary keeps it. Click to revoke.'
      : 'Mark essential: never elided; the summary keeps its content',
    () => setEssential(card.seq, !card.essential)));
  if (card.state === 'edited' || card.state === 'dropped') {
    actions.append(button('Reset', '', 'Restore the stored text', () => applyContextOverride(card.seq, 'reset', '')));
  }
}
function beginContextEdit(actions, body, card) {
  const seed = card.state === 'edited' ? card.sent : card.original;
  const area = document.createElement('textarea');
  area.className = 'ctx-edit';
  area.value = seed;
  area.rows = Math.min(24, Math.max(4, seed.split('\n').length + 1));
  const frozen = !selected || sessionBusy || contextApplying;
  area.disabled = frozen;
  const save = text('button', 'Save', 'ctx-btn ctx-primary');
  save.type = 'button';
  save.disabled = frozen || !seed.trim();
  save.onclick = () => applyContextOverride(card.seq, 'replace', area.value);
  // An empty replacement would silently blank the turn; Drop is the explicit way
  // to omit one, so Save stays off until there is something to save.
  area.oninput = () => { save.disabled = area.disabled || !area.value.trim(); };
  const cancel = text('button', 'Cancel', 'ctx-btn');
  cancel.type = 'button';
  cancel.onclick = () => loadContext();
  body.replaceChildren(area);
  actions.replaceChildren(save, cancel);
  area.focus();
}
async function applyContextOverride(seq, action, content) {
  if (!selected || sessionBusy || contextApplying) return;
  const name = selected;
  let version = generation;
  contextApplying = true;
  let ok = true;
  try {
    await api('context', {name, seq, action, content});
  } catch (e) {
    ok = false;
    if (name === selected && version === generation) error(e);
  }
  // Clear the guard before re-rendering, or the fresh controls render disabled.
  contextApplying = false;
  if (!ok || version !== generation) return;
  // Applying surgery retires the runtime, which closes SSE: drop the dead stream
  // and reload what the session now would send (like a model or role change).
  disconnect(); version = ++generation;
  toast(action === 'reset' ? 'Restored the stored turn.' : action === 'drop' ? 'This turn will be dropped on the next send.' : 'This turn will be replaced on the next send.');
  await loadContext(); if (version !== generation) return;
  await loadSnapshot(); if (version === generation) connect();
}
function contextSystemCard(title, content, note) {
  const node = text('article', '', 'ctx-card ctx-system');
  const head = text('div', '', 'ctx-head');
  head.append(text('span', title, 'ctx-kind'), text('span', byteSize(content), 'ctx-size'));
  const body = text('div', '', 'ctx-body');
  const detail = document.createElement('details');
  detail.append(text('summary', note), text('pre', content));
  body.append(detail);
  node.append(head, body);
  return node;
}
// The strip that heads the window: it names the loaded slice and is the explicit
// way to pull in the page above it (reaching the top scrolls it in too).
function contextStrip() {
  const strip = text('div', '', 'ctx-earlier');
  if (contextOffset > 0) {
    const more = text('button', 'Load ' + contextOffset + ' earlier message' + (contextOffset === 1 ? '' : 's'), 'ctx-btn');
    more.type = 'button';
    more.disabled = contextLoading;
    more.onclick = () => loadEarlierContext().catch(error);
    strip.append(more);
  } else {
    strip.append(text('span', 'start of the conversation', 'ctx-hint'));
  }
  return strip;
}
function contextRange() {
  if (!contextCards.length) return contextTotal + ' stored messages';
  return 'messages ' + (contextOffset + 1) + '–' + (contextOffset + contextCards.length) + ' of ' + contextTotal;
}
// The window container holds the strip then the cards, and is replaced wholesale
// when a page is added, so cards never need inserting between existing ones.
function contextWindowNode() {
  const box = text('div', '', 'ctx-window');
  box.append(contextStrip());
  for (const card of contextCards) box.append(contextCard(card));
  return box;
}
function renderContext(view) {
  const cfg = view.config || {};
  const cards = view.cards || [];
  const offset = Number(view.offset) || 0;
  contextCards = cards;
  contextOffset = offset;
  contextTotal = Number.isFinite(view.total) ? view.total : offset + cards.length;
  const elide = cfg.elide_after_tokens > 0
    ? 'elide >' + cfg.elide_min_bytes + 'B above ' + tokenCount(cfg.elide_after_tokens) + ' tokens'
    : 'elision off';
  $('context-meta').textContent = (view.model || '') + ' · keep ' + cfg.keep_turns + ' user turns · max ' + (cfg.max_turns || '∞') +
    ' turns · ' + elide;
  $('context-meta').title = cfg.elide_after_tokens > 0
    ? 'Old tool output is elided to its first ' + cfg.elide_head_lines + ' and last ' + cfg.elide_tail_lines +
      ' lines once the history reaches ' + tokenCount(cfg.elide_after_tokens) + ' estimated tokens (elide_after_tokens; half of summarize_after_tokens when unset).'
    : 'No elision: set summarize_after_tokens or elide_after_tokens to trim old tool output.';
  $('context-meta').title += ' Rewriting a message invalidates the provider\'s cached prompt prefix, so the trigger is context size rather than turn age.';
  contextBox = contextWindowNode();
  const body = $('context-body');
  body.replaceChildren(
    contextSystemCard('system head', view.head || '', 'The role, tools and output contract, sent first.'),
    text('p', contextRange(), 'ctx-config'),
    contextBox,
    contextSystemCard('system tail', view.tail || '', 'The per-turn reminder, sent last.'),
  );
  // Open at the newest end, which is what "what would the next send look like"
  // usually means; older pages are one scroll away.
  body.scrollTop = body.scrollHeight;
  updateContextJumpButtons();
}
async function loadContext(full = true) {
  const body = $('context-body');
  if (!selected) {
    $('context-meta').textContent = '';
    contextCards = []; contextOffset = 0; contextTotal = 0; contextBox = null; contextEstimate = null;
    paintTokens();
    controls();
    body.replaceChildren(text('p', 'Open a session to inspect its context.', 'ctx-config'));
    return;
  }
  const version = generation, name = selected;
  // Show the spinner only when there is nothing yet; a refresh keeps the current
  // view until the new one arrives instead of flashing.
  if (full && !body.children.length) body.replaceChildren(loadingNote('Loading the context…'));
  try {
    // Probe the length, then load the newest page: like history(), the window is
    // anchored to the tail rather than the start. The probe also carries the
    // estimate, which is all a closed inspector needs.
    const probe = await api(contextURL(name, 0, 1));
    if (version !== generation || selected !== name) return;
    const total = Number.isFinite(probe.total) ? probe.total : (probe.cards || []).length;
    const probeConfig = probe.config || {};
    // The size alone is not enough: a compress needs to know whether anything is
    // older than the keep_turns window, which the same projection already computed.
    contextEstimate = {
      tokens: Number(probe.estimated_tokens) || 0,
      turns: total,
      compact: Number(probe.compact_turns) || 0,
      userTurns: Number(probe.user_turns) || 0,
      keepTurns: Number(probeConfig.keep_turns) || 0,
      scale: Number(probe.estimate_scale) || 0,
    };
    paintTokens();
    controls();
    if (!full) return;
    const offset = Math.max(0, total - contextPage);
    const view = await api(contextURL(name, offset, contextPage));
    if (version !== generation || selected !== name) return;
    renderContext(view);
  } catch (e) {
    if (version !== generation || selected !== name) return;
    if (!full) return;
    body.replaceChildren(text('p', 'Could not load the context: ' + e.message, 'ctx-config'));
  }
}
// loadEarlierContext pulls in the page just above the window and keeps the reader
// where they were by holding the distance from the bottom across the prepend.
async function loadEarlierContext() {
  if (!selected || contextLoading || contextOffset <= 0) return;
  const version = generation, name = selected;
  const offset = Math.max(0, contextOffset - contextPage);
  const limit = contextOffset - offset;
  const body = $('context-body');
  contextLoading = true;
  try {
    const view = await api(contextURL(name, offset, limit));
    if (version !== generation || selected !== name) return;
    const fromBottom = body.scrollHeight - body.scrollTop;
    contextCards = [...(view.cards || []), ...contextCards];
    contextOffset = Number.isFinite(view.offset) ? view.offset : offset;
    contextTotal = Number.isFinite(view.total) ? view.total : contextTotal;
    if (contextBox) contextBox.replaceChildren(contextStrip(), ...contextCards.map(contextCard));
    else renderContext(view);
    body.scrollTop = body.scrollHeight - fromBottom;
  } catch (e) {
    if (version === generation && selected === name) error(e);
  } finally {
    contextLoading = false;
  }
  updateContextJumpButtons();
}
// Scrolling to the top of the panel loads the next older page, so walking back
// through a long transcript needs no clicks.
function onContextScroll() {
  updateContextJumpButtons();
  if (!contextOpen() || contextLoading || contextOffset <= 0) return;
  if ($('context-body').scrollTop < 80) loadEarlierContext().catch(error);
}
// The inspector's own jump controls, mirroring the chat pane's: up to the previous
// instruction card, down to the newest message.
function updateContextJumpButtons() {
  const body = $('context-body');
  const queryable = body && typeof body.querySelectorAll === 'function';
  const prev = $('ctx-prev'), bottom = $('ctx-bottom');
  if (body && prev && bottom && queryable) {
    prev.hidden = body.querySelectorAll('.ctx-turn').length === 0;
    bottom.hidden = body.scrollHeight - body.clientHeight - body.scrollTop <= 80;
  }
  const prevEss = $('ctx-prev-essential'), nextEss = $('ctx-next-essential');
  if (body && prevEss && nextEss && queryable) {
    const count = body.querySelectorAll('.ctx-essential-card').length;
    prevEss.hidden = count === 0;
    nextEss.hidden = count === 0;
  }
}
function contextEssentialCards() {
  const body = $('context-body');
  if (!body || typeof body.querySelectorAll !== 'function') return [];
  return [...body.querySelectorAll('.ctx-essential-card')];
}
// Position of a card within the inspector's scroll content. Use the rendered box
// when available (cards live inside the window wrapper, not the scroller itself),
// and fall back to offsetTop for minimal DOMs.
function contextCardTop(body, card) {
  if (typeof card.getBoundingClientRect === 'function' && typeof body.getBoundingClientRect === 'function') {
    return card.getBoundingClientRect().top - body.getBoundingClientRect().top + body.scrollTop;
  }
  return card.offsetTop || 0;
}
// Walk the loaded window to the previous (dir < 0) or next essential card. Pages are
// loaded lazily, so this only ranges over cards currently in the inspector.
function jumpContextEssential(dir) {
  const body = $('context-body');
  const cards = contextEssentialCards();
  if (!body || !cards.length) return;
  const top = body.scrollTop;
  const target = dir < 0
    ? [...cards].reverse().find(card => contextCardTop(body, card) < top - 4)
    : cards.find(card => contextCardTop(body, card) > top + 4);
  if (target && typeof target.scrollIntoView === 'function') target.scrollIntoView({block: 'start'});
  updateContextJumpButtons();
}
function jumpContextPrev() {
  const body = $('context-body');
  if (!body || typeof body.querySelectorAll !== 'function') return;
  const turns = [...body.querySelectorAll('.ctx-turn')];
  const above = turns.filter(card => (card.offsetTop || 0) < body.scrollTop - 4);
  const target = above.length ? above[above.length - 1] : turns[0];
  if (target && typeof target.scrollIntoView === 'function') target.scrollIntoView({block: 'start'});
  updateContextJumpButtons();
}
function jumpContextBottom() {
  const body = $('context-body');
  if (!body) return;
  body.scrollTop = body.scrollHeight;
  updateContextJumpButtons();
}
// ── Session actions ─────────────────────────────────────────
async function select(name, cwd, replaceURL = false) {
  if (groupName) closeGroup();
  disconnect(); generation++; const version = generation; selected = name; selectedMode = ''; historyOffset = 0; sessionBusy = false;
  setSessionURL(name, replaceURL);
  clearReasoning(); contextEstimate = null; usageSnapshot({}); liveModel = ''; modelDirty = false; roleDirty = false; cwdDirty = false; reasoningDirty = false; modelBlocked = true; sessionMetadata();
    $('title').textContent = name; $('title').title = name;
  durable = []; liveSteps = []; currentStep = null; thinking = ''; historyTotal = 0;
  liveCard = null; liveType = ''; liveText = '';
  serviceView = null; serviceError = ''; focusTrace = ''; paintService();
  closeServiceEdit();
  $('history').replaceChildren(); clearPending(); $('live-progress').replaceChildren(); $('error').textContent = '';
  updateJumpButtons();
  $('conversation').scrollTop = 0; autoScroll = false; lastScrollTop = 0; followTail = true; controls();
  loadTrustAll();
  loadReasoning();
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
  const path = name ? '/session/' + encodeURIComponent(name) : dashboardPath(sessionMode);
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
// A session URL does not carry the mode, so the lookup falls back to the other
// sidebar list before declaring the session gone.
async function findSession(name) {
  if (!name) return null;
  const modes = [sessionMode, sessionMode === 'service' ? 'chat' : 'service'];
  for (const mode of modes) {
    let list;
    if (mode === sessionMode) list = await sessions(true);
    else {
      try {
        const page = await api('sessions?offset=0&limit=100&mode=' + mode);
        list = page.sessions || [];
      } catch { continue; }
    }
    const meta = list.find(m => m.name === name);
    if (!meta) continue;
    if (mode !== sessionMode) { sessionMode = mode; applyModeUI(); await sessions(true); }
    return meta;
  }
  return null;
}
async function restoreSession(list) {
  if (selected) return;
  const route = routeFromURL();
  if (!route.name) {
    // A dashboard URL names the sidebar mode; a bare "/" is the chat dashboard.
    if (route.mode && route.mode !== sessionMode) setMode(route.mode, { url: false, load: true });
    return;
  }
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
    setMode(route.mode || 'chat', { url: false, load: false });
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
// Ask whether to snapshot the dropped turns before rewinding. Resolves to true
// (backup), false (plain truncate), or null (cancelled).
function rewindChoice(dropped) {
  return new Promise(resolve => {
    const box = text('div', '', 'rewind-confirm');
    box.append(
      text('p', `Rewind to here? ${dropped} later turn${dropped === 1 ? '' : 's'} will be dropped.`),
      text('p', 'Keep a backup session of the dropped turns?', 'rewind-note'),
    );
    const backup = text('button', 'Rewind + backup', 'primary'), plain = text('button', 'Rewind', 'secondary'), cancel = text('button', 'Cancel', 'caution');
    backup.type = plain.type = cancel.type = 'button';
    const close = value => { box.remove(); resolve(value); };
    backup.onclick = () => close(true);
    plain.onclick = () => close(false);
    cancel.onclick = () => close(null);
    box.append(backup, plain, cancel);
    document.body.append(box);
  });
}
// Rewind to just before the user instruction at persisted index. With a backup
// the dropped turns stay restorable from a rolling session; without, they are
// simply removed.
async function rewind(index, content) {
  if (!selected || sessionBusy) return;
  const backup = await rewindChoice(historyTotal - index);
  if (backup === null) return;
  const name = selected;
  try {
    await api('rewind', {name, keep: index, backup});
    if (selected !== name) return;
    $('message').value = content || '';
    controls();
    await loadSnapshot();
    await refreshHistory();
    sessions(true).catch(error);
  } catch (e) { error(e); }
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
  setSessionURL('', true);
  durable = []; liveSteps = []; currentStep = null; thinking = '';
  liveCard = null; liveType = ''; liveText = ''; historyOffset = 0; historyTotal = 0; followTail = true;
  sessionBusy = false; liveModel = ''; modelDirty = false; roleDirty = false; cwdDirty = false; reasoningDirty = false; modelBlocked = false;
  $('trust-all').checked = false;
  $('history').replaceChildren(); clearPending(); $('live-progress').replaceChildren(); $('error').textContent = '';
  clearReasoning(); contextEstimate = null; usageSnapshot({});
  reasoningMetadata('');
  $('title').textContent = sessionMode === 'service' ? 'Select or create a service' : 'Select or create a session';
  sessionMetadata();
  serviceView = null; serviceRequest++; $('service-panel').hidden = true;
  loadContext(contextOpen());
  paintEmpty();
  updateJumpButtons();
  controls();
}
// ── Activity feed ───────────────────────────────────────────
// The right panel logs only context-lifecycle events — what changes the prompt the
// model sees (reasoning, compaction, context notices). Tools and run progress
// drive the conversation and the run indicator instead of this panel.
const contextEventTypes = new Set(['output']);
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
    // Reasoning lives only in the dedicated preview while it streams; flushReasoning
    // hands the finished block to the activity log, so it is never shown in both
    // places at once.
    currentStep = null; thinking = (thinking + String(data)).slice(-liveTextLimit);
    $('reasoning-text').textContent = thinking; showReasoning();
    $('reasoning-text').scrollTop = $('reasoning-text').scrollHeight;
    return;
  }
  if (type !== 'notice' && type !== 'snapshot') flushReasoning();
  if (contextEventTypes.has(type)) {
    const streaming = ['tool_output','output'].includes(type);
    if (!streaming || liveType !== type || !liveCard) {
      liveCard = text('article', '', 'activity-card');
      liveCard.append(text('div', type.replaceAll('_', ' '), 'card-heading'), text('pre', ''));
      $('live-progress').append(liveCard); liveText = ''; liveType = type;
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
    if (diagnostic && (diagnostic.kind === 'activation' || diagnostic.kind === 'service')) scheduleSessionStateRefresh();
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
  // Append the finished reasoning block to the activity log once, in order, then
  // clear the live preview. Called when a step ends; a no-op when nothing streamed.
  if (thinking) {
    const card = text('article', '', 'activity-card');
    card.append(text('div', 'reasoning', 'card-heading'), text('pre', thinking));
    $('live-progress').append(card);
    while ($('live-progress').children.length > activityLimit) $('live-progress').firstElementChild.remove();
    activityScroll();
  }
  clearReasoning();
}
function clearReasoning() {
  thinking = ''; $('reasoning-text').textContent = ''; $('reasoning-preview').hidden = true;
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
  for (const option of $('session-role').children) if (option.children[0]) option.children[0].checked = option.children[0].value === role;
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
async function renameSession() {
  if (!selected || sessionBusy) return;
  const name = selected;
  const next = (prompt('Rename session to', name) || '').trim();
  if (!next || next === name) return;
  try {
    const meta = await api('rename', {name, new_name: next});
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
  const model = normalizeModel($('create-model').value), reasoning = $('create-reasoning').value;
  // Omit unset settings so the request stays the older {name, working_dir, role}
  // shape and the server keeps its configured defaults.
  const body = {name, working_dir:cwd, role:selectedRole()};
  if (model) body.model = model;
  if (reasoning) body.reasoning = reasoning;
  const version = generation;
  creating = true; $('create-session').disabled = true; $('error').textContent = '';
  try {
    const meta = await api('create', body);
    closeCreate();
    setMode('chat', {url:false, load:false});
    await sessions(true);
    if (version === generation) await select(meta.name, meta.cwd);
  } catch (err) { error(err); }
  finally { creating = false; $('create-session').disabled = false; }
}
// A service is created from the shared form/TOML editor. The server runs the
// same validation either way. Ticking the box pre-approves its command watchers;
// without it each probe waits for a grant in the panel.
async function createService(e) {
  e.preventDefault(); if (creating) return;
  const name = $('service-name').value.trim();
  let manifest;
  try { manifest = serviceEditorManifest(serviceEditors.create); }
  catch (err) { error(err); return; }
  if (!name) { error(new Error('Enter a service name')); return; }
  const version = generation;
  const body = {name, manifest, approve_commands: $('service-approve').checked};
  const model = normalizeModel($('create-service-model').value), reasoning = $('create-service-reasoning').value;
  if (model) body.model = model;
  if (reasoning) body.reasoning = reasoning;
  creating = true; $('create-service').disabled = true; $('error').textContent = '';
  try {
    const view = await api('service', body);
    closeCreate();
    setMode('service', {url:false, load:false});
    await sessions(true);
    if (version === generation) await select(view.name, view.cwd);
    await loadService();
  } catch (err) { error(err); }
  finally { creating = false; $('create-service').disabled = false; }
}
function composerKey(e) {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && e.keyCode !== 229) { e.preventDefault(); if (!$('send').disabled) action('send'); }
}
// ── Groups ─────────────────────────────────────────────────
// A group is a read-only inspector, not a session: it covers the conversation
// while it is open and changes no URL state, so a reload returns to the selected
// session. Its state lives with the other module state at the top of the file.
const GROUPS_COLLAPSED_KEY = 'pai.groupsCollapsed';

function groupsCollapsed() { return !!$('groups-body').hidden; }
function storedGroupsCollapsed() { try { return localStorage.getItem(GROUPS_COLLAPSED_KEY) === '1'; } catch (_) { return false; } }
function applyGroupsCollapsed(collapsed) {
  $('groups-body').hidden = collapsed;
  const toggle = $('toggle-groups-list');
  if (!toggle) return;
  toggle.setAttribute('aria-expanded', String(!collapsed));
  toggle.setAttribute('aria-label', collapsed ? 'Expand group list' : 'Collapse group list');
  try { localStorage.setItem(GROUPS_COLLAPSED_KEY, collapsed ? '1' : '0'); } catch (_) {}
}

// The sidebar list is the directory: name and roster size. The detail view is
// loaded on demand, so the list stays one request.
async function loadGroups() {
  try {
    const page = await api('group');
    paintGroupList(page.groups || []);
  } catch (e) {
    $('groups-status').textContent = e.status === 404 ? 'Groups unavailable on this server.' : 'Could not load groups.';
  }
}

function paintGroupList(groups) {
  const nav = $('groups');
  nav.replaceChildren();
  for (const g of groups) {
    const row = text('div', '', 'session-row group-row');
    row.dataset.name = g.name;
    row.classList.toggle('selected', g.name === groupName);
    row.title = g.goal || g.name;
    const button = text('button', g.name, 'session-open');
    button.type = 'button';
    button.title = g.goal || g.name;
    button.onclick = () => { openGroup(g.name).catch(error); };
    row.append(button);
    row.append(text('span', (g.members || 0) + '/' + (g.max_members || 0), 'session-state'));
    nav.append(row);
  }
  $('groups-status').textContent = groups.length ? '' : 'No groups yet. Use ＋ above to make one from your resident services.';
  $('groups-status').hidden = groups.length > 0;
}

async function openGroup(name) {
  groupName = name;
  groupError = '';
  groupActivityShown = groupActivityDefault;
  const request = ++groupRequest;
  $('group-panel').hidden = false;
  $('conversation').hidden = true;
  const dock = $('composer-dock');
  if (dock) dock.hidden = true;
  paintService();
  paintGroup();
  for (const row of $('groups').children) {
    const active = row.dataset && row.dataset.name === name;
    row.classList.toggle('selected', active);
  }
  try {
    // The roster picker needs the service list; both reads are independent, so
    // they share one round trip rather than delaying the panel on the second.
    const [view] = await Promise.all([
      api('group?name=' + encodeURIComponent(name)),
      loadGroupServices(),
    ]);
    if (request !== groupRequest) return;
    groupView = view;
    paintGroup();
  } catch (e) {
    if (request !== groupRequest) return;
    groupView = null;
    groupError = e.message || 'Could not load this group';
    paintGroup();
  }
}

function closeGroup() {
  groupName = '';
  groupView = null;
  groupError = '';
  groupRequest++;
  $('group-panel').hidden = true;
  $('conversation').hidden = false;
  const dock = $('composer-dock');
  if (dock) dock.hidden = false;
  for (const row of $('groups').children) row.classList.remove('selected');
  // The service bar was suppressed while the group covered it; put it back.
  paintService();
}

function paintGroup() {
  if (!groupName) { $('group-panel').hidden = true; return; }
  groupControls();
  $('group-name').textContent = groupName;
  $('group-error').textContent = groupError || '';
  $('group-error').hidden = !groupError;
  const view = groupView;
  if (!view) {
    $('group-lead').textContent = '';
    $('group-goal').textContent = '';
    $('group-goal').hidden = true;
    $('group-members-count').textContent = '';
    $('group-members').replaceChildren();
    $('group-board').replaceChildren();
    $('group-activity').replaceChildren();
    $('group-add').hidden = true;
    return;
  }
  const g = view.group || {};
  $('group-lead').textContent = g.lead_name ? 'lead ' + g.lead_name : 'no lead';
  $('group-goal').textContent = g.goal || '';
  $('group-goal').hidden = !g.goal;
  const members = view.members || [];
  // The count belongs to the roster head, next to the add control, so the two
  // facts a reader needs (how big is this team, can I add to it) sit together.
  $('group-members-count').textContent = members.length + (g.max_members ? '/' + g.max_members : '') + ' member(s)';
  paintGroupMembers(members);
  paintGroupAdd(members);
  paintGroupBoard(view.tasks || []);
  paintGroupActivity(view.activity || []);
}

// The timeline merges what the host delivered to members (mail, instructions,
// escalations) with what they reported back (inform/done). Rows are newest
// first; the store keeps the durable material, this is a view of it.
function paintGroupActivity(items) {
  const box = $('group-activity');
  box.replaceChildren();
  // A refresh shows the newest rows: the list is newest-first, so that is the top.
  box.scrollTop = 0;
  // There may be more than the view carried; the button grows the window by one
  // read rather than fetching everything on every refresh.
  $('group-activity-more').hidden = items.length < groupActivityShown || groupActivityShown >= groupActivityMax;
  if (!items.length) {
    box.append(text('p', 'Nothing yet: mail, instructions, and reports appear here.', 'muted'));
    $('group-activity-more').hidden = true;
    return;
  }
  const head = text('div', '', 'group-activity-head');
  for (const label of ['When', 'Kind', 'From → To', 'Detail']) head.append(text('span', label));
  box.append(head);
  for (const a of items) {
    const row = text('div', '', 'group-activity-row');
    row.append(text('span', formatTimeExact(a.at) || '—', 'group-activity-time'));
    const kind = text('span', a.kind || 'event', 'group-activity-kind');
    kind.dataset.kind = a.kind || '';
    if (a.state && a.state !== 'done') { kind.textContent = (a.kind || 'event') + ' · ' + a.state; }
    if (a.trace) kind.title = 'trace ' + a.trace + (a.state ? ', ' + a.state : '');
    row.append(kind);
    const route = a.to ? (a.from ? a.from + ' → ' + a.to : '→ ' + a.to) : (a.from || '—');
    row.append(text('span', route, 'group-activity-route'));
    const detail = String(a.detail || '').replace(/\s+/g, ' ').trim() || '—';
    const tail = text('span', detail.length > 140 ? detail.slice(0, 139) + '…' : detail, 'group-activity-detail');
    if (detail.length > 140) tail.title = detail;
    row.append(tail);
    box.append(row);
  }
}

// The add-member control offers only resident services that are not already here.
// The list is loaded separately from the view (one extra read), so a failure to
// list sessions hides the control rather than breaking the panel.
function paintGroupAdd(members) {
  const select = $('group-new-member');
  select.replaceChildren();
  const present = members.map(m => m.name);
  const candidates = groupServices.filter(name => !present.includes(name));
  for (const name of candidates) {
    const option = text('option', name);
    option.value = name;
    select.append(option);
  }
  $('group-add').hidden = !candidates.length;
  $('group-add-member').disabled = !candidates.length;
}

function paintGroupMembers(members) {
  const box = $('group-members');
  box.replaceChildren();
  if (!members.length) { box.append(text('p', 'No members.', 'muted')); return; }
  const head = text('div', '', 'group-row-head');
  for (const label of ['Member', 'Role', 'State', 'Next wake', '']) head.append(text('span', label));
  box.append(head);
  for (const m of members) {
    const row = text('div', '', 'group-member');
    row.append(text('span', m.name + (m.lead ? ' (lead)' : ''), 'group-member-name'));
    row.append(text('span', m.role || '—', 'group-member-meta'));
    row.append(text('span', serviceStateLabel(m.state || 'stored'), 'session-state'));
    row.append(text('span', m.next_wake ? formatWakeShort(m.next_wake) : '—', 'group-member-meta'));
    // Two row actions in one cell: describe what the member does here, and remove
    // it. The lead is the group's escalation address, so the store refuses to
    // remove it; say so on the control instead of letting the click fail.
    const actions = text('span', '', 'group-member-actions');
    const describe = text('button', '✎', 'group-member-edit');
    describe.type = 'button';
    describe.title = m.intro ? 'Edit the in-group description' : 'Describe what this member does in this group';
    describe.onclick = () => editGroupIntro(m).catch(error);
    const remove = text('button', '✕', 'group-member-remove');
    remove.type = 'button';
    remove.disabled = !!m.lead;
    remove.title = m.lead ? 'The lead cannot be removed; delete the group or make another member the lead' : 'Remove ' + m.name + ' from this group';
    remove.onclick = () => removeGroupMember(groupName, m.name).catch(error);
    actions.append(describe, remove);
    row.append(actions);
    // The description is the operator's own text about this team, so it reads as a
    // note under the row rather than as another column.
    if (m.intro) {
      const note = text('span', m.intro, 'group-member-intro');
      note.title = m.intro;
      row.append(note);
    }
    box.append(row);
  }
}

function paintGroupBoard(tasks) {
  const box = $('group-board');
  box.replaceChildren();
  if (!tasks.length) { box.append(text('p', 'No tasks on the board.', 'muted')); return; }
  const head = text('div', '', 'task-head');
  for (const label of ['Task', 'Status', 'Owner', 'Version']) head.append(text('span', label));
  box.append(head);
  for (const t of tasks) {
    const row = text('div', '', 'task-row');
    const title = text('span', t.title || t.id, 'task-title');
    title.title = t.detail || t.title || t.id;
    row.append(title);
    const status = text('span', t.status, 'task-status');
    status.dataset.status = t.status;
    row.append(status);
    row.append(text('span', t.owner_name || '—', 'task-meta'));
    row.append(text('span', 'v' + t.version, 'task-meta'));
    box.append(row);
  }
}

// ── Group writes ────────────────────────────────────────────
// The browser writes the same directory `pai group` does. A write is applied to a
// member's prompt at its next wake (the host re-prepares a worker whose
// membership changed), so none of this needs the store lock or a restart.
let groupBusy = false;
let groupServices = [];

async function loadGroupServices() {
  try {
    const page = await api('sessions?offset=0&limit=100&mode=service');
    groupServices = (page.sessions || []).map(m => m.name);
  } catch (_) { groupServices = []; }
  return groupServices;
}

async function openGroupCreate() {
  $('group-create-panel').hidden = false;
  $('group-new-name').focus();
  const services = await loadGroupServices();
  paintGroupCreateMembers(services);
  paintGroupCreateLeads([]);
}

function closeGroupCreate() { $('group-create-panel').hidden = true; }

// The picker is rebuilt from the service list each time the dialog opens, so a
// session created a minute ago is already selectable.
function paintGroupCreateMembers(services) {
  const box = $('group-new-members');
  box.replaceChildren();
  $('group-new-members-hint').textContent = services.length ? services.length + ' resident service(s)' : '';
  if (!services.length) {
    box.append(text('p', 'No resident services on this host yet. A group is made of services, so create one first.', 'muted'));
    return;
  }
  for (const name of services) {
    const label = text('label', '', 'check');
    const input = document.createElement('input');
    input.type = 'checkbox';
    input.value = name;
    // The lead must also be a member, so the lead choices follow the ticks.
    input.onchange = () => paintGroupCreateLeads(groupCreateMembers());
    label.append(input, text('span', name));
    box.append(label);
  }
}

function groupCreateMembers() {
  const names = [];
  for (const label of $('group-new-members').children) {
    const input = label.firstElementChild;
    if (input && input.type === 'checkbox' && input.checked) names.push(input.value);
  }
  return names;
}

function paintGroupCreateLeads(members) {
  const select = $('group-new-lead');
  const previous = select.value;
  select.replaceChildren();
  const none = text('option', 'No lead');
  none.value = '';
  select.append(none);
  for (const name of members) {
    const option = text('option', name);
    option.value = name;
    select.append(option);
  }
  select.value = members.includes(previous) ? previous : '';
}

async function createGroup(e) {
  e.preventDefault();
  if (groupBusy) return;
  const name = $('group-new-name').value.trim();
  const members = groupCreateMembers();
  if (!name) { error(new Error('Enter a group name')); return; }
  if (!members.length) { error(new Error('Pick at least one member')); return; }
  const body = {action:'create', name, goal:$('group-new-goal').value.trim(), lead:$('group-new-lead').value, members};
  const max = parseInt($('group-new-max').value, 10);
  if (max > 0) body.max_members = max;
  groupBusy = true;
  $('create-group').disabled = true;
  try {
    await api('group', body);
    closeGroupCreate();
    await loadGroups().catch(() => {});
    await openGroup(name);
    toast('created group ' + name);
  } catch (err) { error(err); }
  finally { groupBusy = false; $('create-group').disabled = false; groupControls(); }
}

async function showMoreGroupActivity() {
  if (!groupName) return;
  const limit = Math.min(groupActivityShown + groupActivityStep, groupActivityMax);
  const data = await api('group/activity?name=' + encodeURIComponent(groupName) + '&limit=' + limit);
  if (!groupName) return;
  groupActivityShown = limit;
  if (groupView) groupView.activity = data.activity || [];
  paintGroup();
}

// The in-group description is operator text rendered into every member's prompt
// head, so the panel edits it where the roster is: one line, bounded server-side.
// An empty answer clears it; a cancelled prompt changes nothing.
async function editGroupIntro(member) {
  if (!groupName || !member) return;
  const answer = prompt('What does "' + member.name + '" do in group "' + groupName +
    '"? One line, up to 200 characters. Leave empty to clear.', member.intro || '');
  if (answer === null) return;
  const view = await api('group', {action:'intro', name:groupName, session:member.name, intro:answer});
  groupView = view;
  paintGroup();
}

// Start or stop every member. A group schedules nothing itself, so this is a loop
// over the roster: the host counts the members that actually changed and names
// the ones that refused, and the others still apply.
async function groupStateChange(running) {
  if (!groupName || groupBusy) return;
  const name = groupName;
  groupBusy = true;
  groupControls();
  try {
    const out = await api('group', {action: running ? 'start' : 'stop', name});
    const failed = Object.keys(out.failed || {});
    const verb = running ? 'started ' : 'stopped ';
    toast(failed.length
      ? verb + out.changed + ' member(s); failed: ' + failed.join(', ')
      : verb + out.changed + ' member(s)');
    if (groupName === name) await openGroup(name);
  } catch (err) { error(err); }
  finally { groupBusy = false; groupControls(); }
}

function groupControls() {
  const disabled = !groupName || groupBusy;
  $('group-start').disabled = disabled;
  $('group-stop').disabled = disabled;
}

async function addGroupMember() {
  const member = $('group-new-member').value;
  if (!groupName || !member) return;
  if (!confirm('Add "' + member + '" to group "' + groupName + '"?')) return;
  const view = await api('group', {action:'add', name:groupName, session:member});
  groupView = view;
  paintGroup();
  await loadGroups().catch(() => {});
}

async function removeGroupMember(group, member) {
  if (!group || !member) return;
  if (!confirm('Remove "' + member + '" from group "' + group + '"? The session and its history are kept.')) return;
  const view = await api('group', {action:'remove', name:group, session:member});
  if (group === groupName) { groupView = view; paintGroup(); }
  await loadGroups().catch(() => {});
}

async function deleteGroup() {
  if (!groupName) return;
  const name = groupName;
  if (!confirm('Delete group "' + name + '"? Its member sessions and transcripts are kept.')) return;
  await api('group', {action:'delete', name});
  closeGroup();
  await loadGroups().catch(() => {});
  toast('deleted group ' + name);
}

// ── Event wiring ────────────────────────────────────────────
wireServiceEditor(serviceEditors.create);
wireServiceEditor(serviceEditors.edit);
$('login-form').onsubmit = async e => { e.preventDefault(); try { await api('login', {token:$('token').value}); $('token').value = ''; showApp(); const list = await sessions(true); await Promise.all([roles(), models(), loadReasoning(), info().catch(() => {})]); restoreSession(list); if (selected) connect(); } catch (err) { error(err); } };
$('model-form').onsubmit = applyModel;
$('reasoning-form').onsubmit = applyReasoning;
$('reasoning-select').onchange = () => { reasoningDirty = true; reasoningControls(); };
$('role-form').onsubmit = applyRole;
$('working-dir-form').onsubmit = applyWorkingDir;
$('session-working-dir').oninput = () => { cwdDirty = true; workingDirControls(); };
$('rename-session').onclick = renameSession;
$('session-model').oninput = () => { modelDirty = true; renderModelOptions($('session-model').value, true); modelControls(); };
$('session-model').onfocus = () => renderModelOptions($('session-model').value, true);
$('session-model').onblur = () => setTimeout(closeModelOptions, 120);
$('session-model').onkeydown = event => { if (event.key === 'Escape') closeModelOptions(); };
$('session-role-select').onchange = () => { roleDirty = true; controls(); };
$('new-session').onsubmit = createSession;
$('new-service').onsubmit = createService;
$('open-create').onclick = () => openCreate();
$('close-create').onclick = closeCreate;
$('tab-chat').onclick = () => setMode('chat');
$('tab-service').onclick = () => setMode('service');
$('create-tab-chat').onclick = () => switchCreateMode('chat');
$('create-tab-service').onclick = () => switchCreateMode('service');
$('refresh-service').onclick = () => { loadService().catch(error); };
$('service-collapse').onclick = () => applyServiceExpanded(!serviceExpanded);
$('service-edit').onclick = openServiceEdit;
$('close-edit').onclick = closeServiceEdit;
$('cancel-edit').onclick = closeServiceEdit;
$('edit-service').onsubmit = saveServiceManifest;
$('activity-tab-context').onclick = () => applyActivityPane('context');
$('activity-tab-logs').onclick = () => applyActivityPane('logs');
$('service-toggle').onclick = () => {
  const actionName = $('service-toggle').dataset.action;
  if (selected && actionName) serviceControl(actionName);
};
$('composer').onsubmit = e => { e.preventDefault(); action('send'); };
$('steer').onclick = () => action('steer'); $('cancel').onclick = () => action('cancel');
$('apply-plan').onclick = () => action('send', AUTO_REPLY);
$('trust-all').onchange = () => setTrustAll($('trust-all').checked);
$('trust-sudo').onchange = () => setCommandTrust('sudo', $('trust-sudo').checked);
$('more-sessions').onclick = () => sessions().catch(error);
$('toggle-sessions-list').onclick = () => applySessionsCollapsed(!sessionsCollapsed());
$('toggle-groups-list').onclick = () => applyGroupsCollapsed(!groupsCollapsed());
$('refresh-group').onclick = () => { if (groupName) openGroup(groupName).catch(error); };
$('close-group').onclick = () => closeGroup();
$('open-group-create').onclick = () => { openGroupCreate().catch(error); };
$('close-group-create').onclick = closeGroupCreate;
$('new-group').onsubmit = createGroup;
$('group-add-member').onclick = () => { addGroupMember().catch(error); };
$('group-start').onclick = () => { groupStateChange(true).catch(error); };
$('group-stop').onclick = () => { groupStateChange(false).catch(error); };
$('group-activity-more').onclick = () => { showMoreGroupActivity().catch(error); };
$('delete-group').onclick = () => { deleteGroup().catch(error); };
$('theme-toggle').onclick = toggleTheme;
$('show-context').onchange = () => setContextOpen($('show-context').checked);
$('context-close').onclick = () => setContextOpen(false);
$('compress-now').onclick = () => { compressNow().catch(error); };
$('toggle-config').onclick = () => applyConfigCollapsed(!configCollapsed());
$('context-body').onscroll = onContextScroll;
globalThis.onpopstate = () => { onPopState().catch(error); };
$('prev-input').onclick = jumpToPrevInput;
$('to-bottom').onclick = jumpToBottom;
if ($('ctx-prev')) $('ctx-prev').onclick = jumpContextPrev;
if ($('ctx-bottom')) $('ctx-bottom').onclick = jumpContextBottom;
if ($('ctx-prev-essential')) $('ctx-prev-essential').onclick = () => jumpContextEssential(-1);
if ($('ctx-next-essential')) $('ctx-next-essential').onclick = () => jumpContextEssential(1);
$('conversation').onscroll = onConversationScroll;
$('message').oninput = controls;
$('message').onkeydown = composerKey;
$('toggle-sessions').onclick = () => {
  const open = $('app').classList.toggle('sessions-open');
  $('toggle-sessions').setAttribute('aria-expanded', String(open));
  if (open) { $('app').classList.remove('activity-open'); $('toggle-activity').setAttribute('aria-expanded', 'false'); }
};
$('toggle-activity').onclick = () => {
  const open = $('app').classList.toggle('activity-open');
  $('toggle-activity').setAttribute('aria-expanded', String(open));
  if (open) { $('app').classList.remove('sessions-open'); $('toggle-sessions').setAttribute('aria-expanded', 'false'); }
  activityScroll();
};
$('scrim').onclick = closeDrawers;
$('composer-options').onclick = () => applyComposerCollapsed(!composerCollapsed());
// Escape closes a drawer, the same way it closes a model suggestion list. The
// scrim is the touch affordance; this is the keyboard one.
if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && drawerOpen()) { closeDrawers(); event.preventDefault(); }
  });
}
// Rotating a phone (or resizing a window across the breakpoint) has to re-apply the
// layout: a desktop dock left visible in a phone-height viewport is the bug this
// whole change is about. A listener is optional in the test double, so guard it.
if (phoneQuery && typeof phoneQuery.addEventListener === 'function') {
  phoneQuery.addEventListener('change', () => { applyLayoutDefaults(); if (!phoneLayout()) closeDrawers(); });
}

controls();
applyTheme(initialTheme());
applyLayoutDefaults();
applySessionsCollapsed(storedSessionsCollapsed());
applyServiceExpanded(storedServiceExpanded());
applyActivityPane(storedActivityPane());
initPendingDrag();
initReasoningDrag();
updateJumpButtons();
// The dashboard URL decides the initial sidebar mode before the first list load,
// so a service bookmark does not briefly show the chat list.
sessionMode = routeFromURL().mode || 'chat';
applyModeUI();
sessions(true).then(list => { showApp(); return restoreSession(list); }).catch(bootFailed);
roles().catch(bootFailed);
models().catch(bootFailed);
loadReasoning();
info().catch(() => {});
