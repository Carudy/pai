// 90-render — turn cards: headings, prose, and the action badge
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
const icons = {execute:'💻', remote:'🔐', read:'📖', write:'✍️', edit:'📝', scan:'🔍', websearch:'🔎', papersearch:'🧑‍🎓', mail:'✉️'};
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
    // A path may be a list, and the range applies to every entry: one line per
    // file keeps each path readable rather than joining them into "a.go,b.go".
    const paths = Array.isArray(value.path) ? value.path.map((p) => String(p)) : [String(value.path)];
    node.append(text('div', 'path', 'field-label'), text('pre', paths.map((p) => p + (range ? ' ' + range : '')).join('\n')));
  } else if (range) {
    node.append(text('div', 'Lines', 'field-label'), text('pre', range));
  }
  const extra = Object.fromEntries(Object.entries(value).filter(([key]) => !['path', 'offset', 'limit'].includes(key)));
  if (Object.keys(extra).length) rawDetails(node, extra);
}
// editEntries normalizes edit's three payload shapes into one list of
// {path, edits:[{old_string,new_string}]}. The shapes exist so one replacement
// needs no ceremony, but the card should not care which was sent: a reader wants
// to know which file changed and how, and only the single-replacement shape used
// to say so — the two array shapes (several edits in one file, several files in
// one call) showed nothing but a folded JSON block.
function editEntries(value) {
  const entry = (e) => ({
    old_string: e && e.old_string !== undefined ? String(e.old_string) : '',
    new_string: e && e.new_string !== undefined ? String(e.new_string) : '',
  });
  if (Array.isArray(value.files)) return value.files.map((f) => ({path: f.path, edits: (f.edits || []).map(entry)}));
  if (Array.isArray(value.edits)) return [{path: value.path, edits: value.edits.map(entry)}];
  if (value.old_string !== undefined || value.new_string !== undefined) return [{path: value.path, edits: [entry(value)]}];
  return null;
}
// editPayload draws one caption per file and a tinted patch under each. Lines are
// sliced before they are joined, so a cap removes whole lines instead of cutting
// the patch mid-line and shifting the +/- markers.
function editPayload(node, entries, limit) {
  for (const file of entries) {
    if (file.path !== undefined) node.append(text('div', 'path', 'field-label'), text('pre', String(file.path)));
    const lines = [];
    for (const edit of file.edits) {
      for (const line of edit.old_string.split('\n')) lines.push('-' + line);
      for (const line of edit.new_string.split('\n')) lines.push('+' + line);
    }
    if (lines.length) node.append(diff(lines.slice(0, limit).join('\n')));
  }
}
function payload(node, value, limit = Infinity) {
  if (typeof value === 'string') { node.append(text('pre', value.slice(0, limit))); return; }
  if (!value || typeof value !== 'object') { if (value !== undefined) node.append(prose(String(value))); return; }
  // An edit is a change, so the card shows the change whatever shape carried it.
  const edits = editEntries(value);
  if (edits) {
    editPayload(node, edits, limit);
    const rest = Object.fromEntries(Object.entries(value).filter(([key]) => !['path','old_string','new_string','edits','files'].includes(key)));
    if (Object.keys(rest).length) rawDetails(node, rest, limit);
    return;
  }
  // `dir` used to fall through to "Raw details", where a whole execute card showed a
  // JSON block holding nothing but the working directory. It is a property of the
  // command, so it rides directly above it as one muted line.
  const known = ['dir','path','host','cmd','source','query','sort','match','content','year_from','year_to','offset','limit','replace_all'];
  for (const key of known) {
    if (value[key] === undefined) continue;
    // The directory captions the command rather than being a field of its own: one
    // muted line above the command block, with no label row of its own.
    if (key === 'dir') { node.append(text('div', 'in ' + String(value[key]).slice(0, limit), 'tool-dir')); continue; }
    node.append(text('div', key === 'cmd' ? 'CMD' : key.replaceAll('_', ' '), 'field-label'));
    if (key === 'content') logDetails(node, 'Content', String(value[key]).slice(0, limit));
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
