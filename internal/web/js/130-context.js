// 130-context — the context inspector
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
// The last view's head/tail, kept for the Head dialog so reading the frozen
// prompt never needs scrolling to the top of a long transcript.
let contextHead = '', contextTail = '';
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
// The head dialog shows the same head and tail the inspector renders at its
// ends; the data is already in hand, so opening it costs no request.
function paintHeadDialog() {
  const head = $('head-text'), tail = $('tail-text');
  if (!head || !tail) return;
  head.textContent = contextHead;
  tail.textContent = contextTail;
  if ($('head-size')) $('head-size').textContent = byteSize(contextHead);
  if ($('tail-size')) $('tail-size').textContent = byteSize(contextTail);
}
function applyHeadOpen(open) {
  const dialog = $('head-panel');
  if (!dialog) return;
  if (open) { paintHeadDialog(); if (dialog.showModal) { if (dialog.open !== true) dialog.showModal(); } }
  else if (dialog.close && dialog.open === true) dialog.close();
}
function wireHeadDialog() {
  const dialog = $('head-panel');
  if (!dialog) return;
  dialog.onclick = event => { if (event.target === dialog) applyHeadOpen(false); };
}
function renderContext(view) {
  const cfg = view.config || {};
  contextHead = view.head || '';
  contextTail = view.tail || '';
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
    contextHead = ''; contextTail = '';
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