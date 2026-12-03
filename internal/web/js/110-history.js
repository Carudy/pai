// 110-history — history pagination and session metadata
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