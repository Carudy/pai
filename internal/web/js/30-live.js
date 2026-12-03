// 30-live — run status, the streamed step list, and response parsing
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