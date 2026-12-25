// 100-tools — tool cards: the payload renderers and the observation chips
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
  const m = /^\[(exec|execute|read|edit|write|remote|mail|tool|websearch|fetch|papersearch)(?: result| skipped| error)?\]\s*:?\s*(.*)$/i.exec(head);
  if (!m) return {chip: '', body: text, ok: true};
  const kind = m[1].toLowerCase();
  const status = m[2].trim();
  // Keys the tools write on their own lines, before the body proper. The scan
  // ends at a blank line or at the first key that repeats: a multi-file result has
  // one `FILE:`/`FIRST_CHANGED_LINE:` per file, and those belong to the body where
  // they read as per-file blocks, not to a field map that can hold only the first.
  const fields = {};
  const body = [];
  let scanning = true;
  for (const line of rest.split('\n')) {
    if (scanning && line.trim() === '') { scanning = false; body.push(line); continue; }
    const kv = scanning && /^([A-Z][A-Z_ ]{2,}):\s*(.*)$/.exec(line);
    if (kv && !Object.prototype.hasOwnProperty.call(fields, kv[1])) { fields[kv[1]] = kv[2]; continue; }
    if (kv) scanning = false;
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
    else if (fields.FILES) {
      // A batch reports the file count first; the per-file line lives in its block.
      const files = Number(fields.FILES) || 0;
      chip = files + (files === 1 ? ' file' : ' files') + (fields.REPLACED ? ' · ' + fields.REPLACED : '');
    } else if (fields.REPLACED) chip = fields.REPLACED;
    if (!fields.FILES && fields.FIRST_CHANGED_LINE && fields.FIRST_CHANGED_LINE !== '0') chip += ' · line ' + fields.FIRST_CHANGED_LINE;
  } else if (kind === 'write') {
    if (/DECLINED/i.test(rest)) { chip = 'skipped'; good = false; }
    else if (fields.CREATED) chip = 'new file · ' + fields.CREATED;
  } else if (kind === 'tool') {
    // "[tool error]\nTOOL: x\nERROR: y": the error line is the whole story.
    chip = fields.ERROR ? 'error' : (head.replace(/^\[/, '').replace(/\].*/, '') || 'error');
    good = false;
  } else if (kind === 'fetch') {
    // Fetch errors are observations ("[fetch error]"): a chip saying so, not a
    // successful result with an empty body.
    if (/\berror\b/i.test(head) || fields.ERROR) { chip = 'error'; good = false; }
    else if (fields.TYPE) chip = fields.TYPE.split('·')[0].trim();
    else chip = 'fetched';
  }
  let cleaned = joined.replace(/^\n+/, '').replace(/\n+$/, '');
  // An error observation's whole story is its ERROR/FIELDS lines: when the field
  // scan consumed them all, show the remainder instead of hiding the reason.
  if (!cleaned && (kind === 'tool' || kind === 'fetch') && /\berror\b/i.test(head)) cleaned = rest.trim();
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
// Copy the reply text (the Markdown source the model wrote, not the rendered
// DOM) to the clipboard. The async Clipboard API is used when the page has it;
// a hidden textarea is the fallback for plain-HTTP or older browsers.
async function copyReplyText(value) {
  if (typeof navigator !== 'undefined' && navigator.clipboard && navigator.clipboard.writeText) {
    await navigator.clipboard.writeText(value);
    return;
  }
  const area = document.createElement('textarea');
  area.value = value;
  area.setAttribute('readonly', '');
  area.style.position = 'fixed';
  area.style.opacity = '0';
  document.body.append(area);
  if (typeof area.select === 'function') area.select();
  const ok = typeof document.execCommand === 'function' && document.execCommand('copy');
  area.remove();
  if (!ok) throw new Error('copy failed');
}
// A done answer or a report is what a reader takes out of the page: a quiet
// glyph at the card's lower-left corner copies its text. It is deliberately
// small and only a symbol — the tooltip names it — so it never competes with
// the prose it sits beside.
function copyReply(node, value) {
  const content = typeof value === 'string' ? value : (value === undefined ? '' : JSON.stringify(value));
  if (!content) return;
  const button = text('button', '⧉', 'turn-copy');
  button.type = 'button';
  button.title = 'Copy this reply as Markdown';
  button.setAttribute('aria-label', 'Copy this reply as Markdown');
  let reset = null;
  button.onclick = async () => {
    try {
      await copyReplyText(content);
      button.textContent = '✓';
      clearTimeout(reset);
      reset = setTimeout(() => { button.textContent = '⧉'; reset = null; }, 1500);
    } catch (e) { error(e); }
  };
  node.append(button);
}
// callBody renders one tool call's arguments: a read window on its path, a
// numbered chained command, or the labelled payload. Shared by the single-call
// card and every call of a batch, so both shapes look the same.
function callBody(node, toolname, value) {
  if (toolname === 'read' && value && typeof value === 'object' && !Array.isArray(value)) readPayload(node, value);
  else if (['execute','remote'].includes(toolname) && typeof value === 'string') node.append(commandList(value));
  else payload(node, value);
}
// A reason is model prose like the payload, so it gets the same sanitized
// Markdown rendering (and the same literal fallback) rather than plain text.
// Inline: it rides on the badge/heading row after the emoji, so the "why" reads
// with the "what" instead of taking a row of its own.
function reasonInline(value) {
  const node = completeProse(value);
  node.className += ' reason-text reason-inline';
  return node;
}
function response(node, data) {
  const tool = data.action === 'tool';
  const batch = tool && Array.isArray(data.calls) && data.calls.length > 0;
  // A batch is several tools in one step: a package/box glyph. It used to be a gear
  // (looked like settings) and the toolbox 🧰 read too loud in red on some platforms.
  const badge = text('div', (tool ? (batch ? '📦 ' + data.calls.length + ' calls' : (icons[data.toolname] || '📃') + ' ' + (data.toolname || 'Tool')) : ({done:'✅ Complete',ask:'🙋 Question',terminate:'🤚 Stopped',inform:'Report',yield:'Yield'}[data.action] || data.action)), data.action === 'done' ? 'badge complete' : 'badge');
  // A tool's status chip sits on the badge line and is filled in when the result
  // arrives: one small fact next to the name, instead of a heading inside the body.
  if (tool && !batch) badge.append(text('span', '', 'tool-status'));
  // A reply's badge rides on the heading row beside the speaker mark: the card
  // already says who spoke, and a second line for one word wasted a row.
  let heading = null;
  if (!tool) {
    // node.children is an HTMLCollection, not an array: no .find().
    for (const child of node.children) {
      if (typeof child.className === 'string' && child.className.split(/\s+/).includes('turn-heading')) { heading = child; break; }
    }
  }
  if (heading) heading.append(badge);
  let toolHead = null;
  if (tool) {
    toolHead = text('div', '', 'tool-head');
    toolHead.append(badge);
    node.append(toolHead);
  }
  const topReason = data.reason ? String(data.reason).trim() : '';
  if (data.reason) {
    const reason = reasonInline(data.reason);
    if (tool) toolHead.append(reason);
    else { heading.append(reason); node.append(text('hr', '', 'response-divider')); }
  }
  // The corner actions (essential / retry) belong at the row's right edge, after
  // the badge and the inline reason, which wrap in the space they leave. The
  // actions were built before the response, so move the group to the end here:
  // a reply card's heading row already holds it, a tool card's bare actions row
  // is folded into the tool-head row.
  if (tool) {
    for (const child of [...node.children]) {
      if (typeof child.className === 'string' && child.className.split(/\s+/).includes('turn-actions-row')) {
        const group = child.firstElementChild;
        if (group) toolHead.append(group);
        child.remove();
      }
    }
  }
  if (heading) {
    for (const child of [...heading.children]) {
      if (typeof child.className === 'string' && child.className.split(/\s+/).includes('turn-actions')) {
        child.remove();
        heading.append(child);
      }
    }
  }
  if (batch) {
    // One block per call, in the order they ran, so the result that follows can be
    // read against the call it belongs to. The card is one step: a batch is one
    // decision to act.
    node.className += ' tool-card';
    data.calls.forEach((call, i) => {
      const item = text('div', '', 'call-item');
      const head = text('div', '', 'call-head');
      head.append(text('span', (icons[call.toolname] || '📃') + ' ' + (call.toolname || 'Tool'), 'call-name'));
      head.append(text('span', '', 'tool-status call-status'));
      // The reply-level reason already rides the card's top row. A call's own
      // reason appears on its row; one inherited from the reply is not repeated
      // under every call.
      const why = call.reason ? String(call.reason).trim() : '';
      if (why && why !== topReason) head.append(reasonInline(why));
      head.append(text('span', String(i + 1) + '/' + data.calls.length, 'call-index'));
      item.append(head);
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
  // Only the outcomes a reader copies out (a done answer, a service report)
  // carry the copy pill; tool cards and questions do not.
  if (data.action === 'done' || data.action === 'inform') copyReply(node, data.payload);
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
        const head = text('div', '📦 Tool result', 'badge');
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
    if (parsed && (parsed.action === 'inform' || parsed.action === 'yield' || parsed.action === 'done')) article.classList.toggle('action-' + parsed.action, true);
    // The heading row carries the speaker (or action) mark, the badge and the
    // model's inline reason, and its own corner actions. Keeping the actions on
    // this row instead of absolutely positioned over the card means a long reason
    // wraps inside the space left of them rather than sliding underneath them;
    // absolute pills over a wrapping heading cannot know where the text is.
    const actions = text('div', '', 'turn-actions');
    let row = null;
    if (!parsed || parsed.action !== 'tool') {
      const heading = mail ? (letter ? '✉️ ' + letter.heading : '✉️ Mail') : summary !== null ? '🗜️ Summary' : turn.Role === 'user' ? 'You' : actionHeading(parsed && parsed.action);
      row = text('div', heading, 'turn-heading');
      row.append(actions);
      article.append(row);
    }
    // Only a plain user instruction is a rewind point; ask-answers and tool
    // results share the user role but are not instructions. The control edits in
    // place rather than throwing a modal: branching is a small edit, and a
    // confirm dialog asked for a decision before showing what would be changed.
    if (turn.Role === 'user' && turn.Kind === 'input') {
      const button = text('button', '✍️', 'rewind');
      button.type = 'button';
      button.title = 'Edit and resend this instruction (later turns are dropped)';
      button.onclick = () => openTurnEditor(article, historyOffset + i, turn.Content);
      actions.append(button);
    }
    // Essential is a per-turn, revocable flag: an essential turn is never elided and
    // the summarizer keeps its content. Only a stored turn has a Seq to key on, so a
    // just-streamed card gets the control once it appears in history.
    if (turn.Seq) {
      const essential = text('button', turn.essential ? '★ Essential' : '☆ Essential', 'essential-toggle' + (turn.essential ? ' on' : ''));
      essential.type = 'button';
      essential.title = turn.essential ? 'Essential — never elided; the summary keeps it. Click to revoke.'
        : 'Mark essential: never elided; the summary keeps its content';
      essential.onclick = () => setEssential(turn.Seq, !turn.essential);
      actions.append(essential);
    }
    // Retry regenerates a reply without retyping the instruction: the server
    // drops this reply and every later turn, then asks the model again. On a
    // user instruction the instruction itself is kept and only the answer is
    // dropped — that is also the control for a run stuck waiting on the model.
    const retrySeq = parsed ? historyOffset + i
      : (turn.Role === 'user' && turn.Kind === 'input') ? historyOffset + i + 1 : null;
    if (retrySeq !== null) {
      const retry = text('button', '↻ Retry', 'retry-btn');
      retry.type = 'button';
      retry.title = parsed
        ? 'Drop this reply and every later turn, then ask the model to answer again'
        : 'Drop the answer to this instruction and ask the model again';
      retry.onclick = () => retryFrom(retrySeq);
      actions.append(retry);
    }
    // Tool cards have no heading row; their actions (rare: only the essential
    // toggle) still need a home, so give them a bare row that keeps the same
    // right-edge alignment and lets the tool-head wrap clear of them.
    if (!row && actions.children.length) {
      row = text('div', '', 'turn-actions-row');
      row.append(actions);
      article.append(row);
    }
    // A reply card remembers the parsed envelope on the element, so the reply
    // index can point at cards without re-deriving them (a tool result shares the
    // card of its call, so positions in the cards array are not turn indices).
    if (parsed) {
      article.dataset.reply = parsed.reason || '';
      article.dataset.action = parsed.action || '';
      article.dataset.tool = parsed.toolname || '';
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
  paintReplyNav();
  return cards;
}