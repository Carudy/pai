// 120-snapshot — the snapshot, prompts, and the live event stream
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
  queuedItems = Array.isArray(s.queued_items) ? s.queued_items : [];
  paintQueue();
  modelBlocked = ['busy','starting'].includes(s.state) || s.phase === 'starting' || s.queued > 0 || !!s.pending;
  sessionBusy = ['busy','starting'].includes(s.state);
  if (!trustAllApplying) $('trust-all').checked = !!s.trust_all;
  if (!acceptsMailApplying && $('accepts-mail')) $('accepts-mail').checked = !!s.accepts_mail;
  if (!commandTrustApplying) $('trust-sudo').checked = (s.trusted_cmds || []).includes('sudo');
  liveModel = typeof s.model === 'string' ? s.model.trim() : '';
  if (!modelDirty) $('session-model').value = liveModel || savedModel || defaultModel;
  modelControls();
  controls();
  runSnapshot(s);
  if (s.state !== 'busy' || s.pending) flushReasoning();
    else if (s.reasoning !== undefined) {
      thinking = String(s.reasoning).slice(-liveTextLimit);
      const reasoningEl = $('reasoning-text');
      const followReasoning = reasoningAtBottom(reasoningEl);
      reasoningEl.textContent = thinking;
      if (thinking) showReasoning(); else { $('reasoning-preview').hidden = true; $('reasoning-status').textContent = 'done'; }
      pinReasoning(reasoningEl, followReasoning);
    }
  const detail = s.active_tool ? statusText(s.active_tool.Detail) : '';
    $('state-icon').textContent = statusIcon(s);
    $('state-icon').className = 'status-icon' + (machineWorking(s) ? ' busy-indicator' : '');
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
    const headingNode = text('div', heading, 'confirmation-heading');
    // The model's reason rides the emoji row, before the command it explains.
    if (tool.Reason) headingNode.append(text('span', ' — ' + tool.Reason, 'confirmation-reason'));
    $('pending').append(headingNode);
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
  catch (e) { if (version !== generation) return; if (e.status === 404) { stopRunTimer(); resetToolTime(); usageSnapshot({}); $('state').textContent = 'Stored session · no live runtime'; clearPending(); liveModel = ''; modelBlocked = false; sessionBusy = false; modelControls(); controls(); await loadHistory(true); } else error(e); }
}
function disconnect() {
  stopRunTimer(); clearReasoning();
  if (stream) { const open = stream; stream = null; streamName = null; open.close(); }
  clearTimeout(retry); retry = null; retryDelay = 2500; clearTimeout(refreshTimer);
}
// One EventSource per page carries the open session's events and the global
// host diagnostics together. Two streams per page let a few open tabs exhaust
// a browser's six-connection-per-origin limit, queuing every other request
// behind the unused long-lived ones until the 20s API timeout. The server tags
// each frame {kind:'event'|'diagnostic', event|diagnostic}.
function connectStream(name) {
  name = name || '';
  if (!$('login').hidden || typeof EventSource !== 'function') return;
  if (stream && streamName === name) return;
  if (stream) { const old = stream; stream = null; old.close(); }
  clearTimeout(retry); retry = null;
  const version = generation, sub = name;
  streamName = name;
  stream = new EventSource('/api/stream' + (name ? '?name=' + encodeURIComponent(name) : ''));
  const connection = stream;
  lastEventAt = Date.now();
  stream.onopen = () => {
    if (version !== generation || stream !== connection) return;
    retryDelay = 2500;
    diagnosticNote('Connected. Host events appear here as they happen.');
  };
  stream.onmessage = e => {
    if (stream !== connection) return;
    lastEventAt = Date.now();
    retryDelay = 2500;
    let frame;
    try { frame = JSON.parse(e.data); } catch (_) { return; }
    if (frame.kind === 'diagnostic') { if (frame.diagnostic) receiveDiagnostic(frame.diagnostic); return; }
    if (frame.kind !== 'event' || !frame.event || version !== generation) return;
    const event = frame.event;
    if (!['reasoning','notice','snapshot'].includes(event.type)) flushReasoning();
    snapshot(event.snapshot);
    if (event.data !== undefined) {
      activity(event);
    }
    if (['snapshot','busy','awaiting','done','terminate','stopped','suspended','parked','prompt','prompt_replied','user','session'].includes(event.type)) scheduleHistory();
    // The service bar is a durable view, not a transcript card: refresh it on every
    // event so its state and next wake track the scheduler, not only history loads.
    if (selectedMode === 'service') scheduleService();
    scheduleContext();
  };
  stream.onerror = () => {
    if (stream !== connection) return;
    stopRunTimer();
    diagnosticNote('Host log connection lost; retrying…');
    stream = null; streamName = null;
    connection.close();
    // A missing/evicted runtime is normal. Polling also discovers later sends;
    // the delay grows while the server stays unreachable and resets on an open.
    const wait = retryDelay;
    retryDelay = Math.min(retryDelay * 2, RETRY_DELAY_MAX);
    retry = setTimeout(async () => {
      if (version !== generation) return;
      // Recover even if the snapshot fetch fails; a rejected callback would
      // otherwise skip the reconnect and leave the UI frozen on a stale phase.
      if (selected) { try { await loadSnapshot(); scheduleHistory(); } catch (_) {} }
      if (version === generation && !stream) connectStream(sub);
    }, wait);
  };
}
function connect() { connectStream(selected); }