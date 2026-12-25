'use strict';
// Run with node internal/web/app_test.js; no DOM library or dependencies needed.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

// The UI is split into modules that share one global scope and load in the order
// the page names them. The harness reads the same set in the same order, so it
// exercises what a browser actually runs — and a module missing from index.html,
// or listed out of prefix order, fails here instead of in a browser.
const nameOrder = (a, b) => parseInt(a, 10) - parseInt(b, 10) || a.localeCompare(b);
const jsFiles = fs.readdirSync(__dirname + '/js').filter(f => f.endsWith('.js')).sort(nameOrder);
const pageScripts = [...fs.readFileSync(__dirname + '/index.html', 'utf8').matchAll(/<script src="\/js\/([^"]+)"/g)].map(m => m[1]);
assert.deepEqual(pageScripts, jsFiles, 'index.html must load every js/ module, in prefix order');
const cssFiles = fs.readdirSync(__dirname + '/css').filter(f => f.endsWith('.css')).sort(nameOrder);
const pageStyles = [...fs.readFileSync(__dirname + '/index.html', 'utf8').matchAll(/<link rel="stylesheet" href="\/css\/([^"]+)"/g)].map(m => m[1]);
assert.deepEqual(pageStyles, cssFiles, 'index.html must load every css/ module, in prefix order');
const moduleSource = name => fs.readFileSync(__dirname + '/js/' + name, 'utf8');
// The wiring module binds DOM events and belongs to a real page; the harness stops
// where it always did, before the login handler wires up the network.
const source = jsFiles.map(moduleSource).join('\n').split("$('login-form').onsubmit")[0];
class Element {
  constructor(tag) {
    this.tag = tag; this.tagName = tag.toUpperCase(); this.children = []; this._text = ''; this.value = ''; this.dataset = {}; this.attributes = {};
    // Mirror the DOM's defaults, so code that leaves a property untouched reads
    // false rather than undefined.
    this.hidden = false; this.checked = false; this.disabled = false;
    this.scrollTop = 0; this.scrollHeight = 1000; this.clientHeight = 400; this.offsetHeight = 20;
    this.style = {};
    this.classes = new Set();
    // classList.remove takes any number of tokens, like the real one: app.js closes
    // both drawers with one call and must not depend on which one is first.
    this.classList = {toggle: (name, force) => { const on = force === undefined ? !this.classes.has(name) : force; if (on) this.classes.add(name); else this.classes.delete(name); return on; }, remove: (...names) => { for (const name of names) this.classes.delete(name); }, contains: name => this.classes.has(name)};
  }
  set innerHTML(value) { throw new Error('innerHTML is forbidden'); }
    get textContent() { return this._text + this.children.map(node => node.textContent).join(''); }
  set textContent(value) { this._text = String(value); this.children = []; }
  get firstElementChild() { return this.children[0]; }
  get lastElementChild() { return this.children[this.children.length - 1]; }
  append(...nodes) { for (const node of nodes) { node.parent = this; this.children.push(node); } }
  replaceChildren(...nodes) { this._text = ''; this.children = []; this.append(...nodes); }
  setAttribute(key, value) { this.attributes[key] = value; }
  focus() { this.focused = true; }
  // A real textarea supports placing the caret; the double has no selection, so it
  // records the call and leaves the value alone. Code that seeds an editor with the
  // caret at the end must not depend on which of the two it is running in.
  setSelectionRange(start, end) { this.selection = [start, end]; }
  remove() { this.parent.children.splice(this.parent.children.indexOf(this), 1); }
  // The platform's dialog methods. The double cannot trap focus or paint a
  // backdrop, so it mirrors the one piece of state the UI reads: open. `onclose`
  // fires the way the browser fires it, because the header button's state depends
  // on that event rather than on who closed the dialog.
  showModal() { this.open = true; }
  close() { const was = this.open === true; this.open = false; if (was && typeof this.onclose === 'function') this.onclose({type: 'close'}); }
}
function browser(options = {}) {
  const html = fs.readFileSync(__dirname + '/index.html', 'utf8');
  // One Element per id, with hidden/disabled seeded from the markup so the double
  // matches the page it stands in for (#model-options ships hidden, #session-model
  // ships disabled, #app ships hidden until auth confirms).
  const elements = new Map([...html.matchAll(/<[a-z][a-z0-9-]*\b[^>]*>/gi)].map(tag => {
    const id = (tag[0].match(/id="([^"]+)"/) || [])[1];
    if (!id) return null;
    const node = new Element(id);
    node.hidden = /(^|\s)hidden(\s|>|\/)/.test(tag[0]);
    node.disabled = /(^|\s)disabled(\s|>|\/)/.test(tag[0]);
    // Attribute values matter too: aria-expanded is read back by tests and by the
    // platform's own semantics, so seed it from the markup like hidden/disabled
    // rather than leaving every attribute undefined until JS writes it.
    for (const m of tag[0].matchAll(/([a-z][a-z0-9-]*)="([^"]*)"/g)) node.attributes[m[1]] = m[2];
    return [id, node];
  }).filter(Boolean));
  let now = 0, timerID = 0;
    const intervals = new Map(), timeouts = new Map(), connections = [];
    class MockEventSource {
      constructor(url) { this.url = url; connections.push(this); }
      close() { this.closed = true; }
    }
    const storage = new Map();
    const tabStorage = new Map();
    // The session URL is a real path (/session/<name>), so the double records the
    // navigations and mirrors them onto location.pathname the way a browser does.
    const pushes = [], replaces = [];
    const location = {pathname: '/'};
    const history = {
      pushState: (_state, _title, url) => { pushes.push(url); location.pathname = url; },
      replaceState: (_state, _title, url) => { replaces.push(url); location.pathname = url; },
    };
    class MockDate extends Date { static now() { return now; } }
    // The layout helpers read the breakpoint through matchMedia. A test browser is
    // either a phone or not, fixed for its life; nothing here simulates a resize.
    const matchMedia = query => ({matches: !!options.phone && /max-width:\s*800px/.test(query), addEventListener() {}, removeEventListener() {}});
    const context = vm.createContext({URL, Date: MockDate, EventSource: MockEventSource, TextEncoder, location, history, matchMedia,
      localStorage: {getItem: key => (storage.has(key) ? storage.get(key) : null), setItem: (key, value) => storage.set(key, String(value)), removeItem: key => storage.delete(key)},
      sessionStorage: {getItem: key => (tabStorage.has(key) ? tabStorage.get(key) : null), setItem: (key, value) => tabStorage.set(key, String(value)), removeItem: key => tabStorage.delete(key)},
      confirm: () => true,
      prompt: () => 'renamed',
      setInterval: (callback, delay) => { assert.equal(delay, 1000); intervals.set(++timerID, callback); return timerID; },
      clearInterval: id => intervals.delete(id), setTimeout: callback => { timeouts.set(++timerID, callback); return timerID; }, clearTimeout: id => timeouts.delete(id), document: {
    body: new Element('body'),
    getElementById(id) { return elements.get(id) || null; },
    createElement(tag) { return new Element(tag); }
  }});
  vm.runInContext(source, context);
  return {tick: milliseconds => { now += milliseconds; for (const callback of intervals.values()) callback(); }, timers: () => intervals.size, connections, location, pushes, replaces,
        flush: async () => { const callbacks = [...timeouts.values()]; timeouts.clear(); for (const callback of callbacks) await callback(); },
      run: code => vm.runInContext(code, context), get: id => { vm.runInContext(`$('${id}')`, context); return elements.get(id); }, pending: () => elements.get('pending')};
}
const recovery = browser();
recovery.run("snapshot({state:'busy',phase:'reasoning',reasoning:'first second'});");
assert.equal(recovery.get('reasoning-text').textContent, 'first second');
assert.equal(recovery.get('reasoning-preview').hidden, false);
recovery.run("activity({type:'reasoning',data:' third'});");
assert.equal(recovery.get('reasoning-text').textContent, 'first second third');
recovery.run("snapshot({state:'awaiting',phase:'awaiting'});");
assert.equal(recovery.get('reasoning-preview').hidden, true);
// The finished block is kept in the transcript flow, collapsed, so the reader can
// open it where the step happened rather than hunting a floating box.
assert.equal(recovery.get('reasoning-log').hidden, false, 'the finished block is logged inline');
assert.equal(recovery.get('reasoning-log').children.length, 1);
assert.equal(recovery.get('reasoning-log').children[0].tag, 'details', 'a finished block is collapsible');
assert.match(recovery.get('reasoning-log').children[0].textContent, /first second third/, 'the block keeps the whole reasoning');
assert.ok(descendants(recovery.get('reasoning-log')).concat(recovery.get('reasoning-log').children[0].children.flatMap(n => n.children || [])).some(n => n.className === 'reasoning-clock'), 'the finished block carries a timestamp');
// A collapsed block is identifiable: its summary opens with the first words, so a
// list of closed blocks is not a column of empty rows with times.
const blockSummary = recovery.get('reasoning-log').children[0].children[0];
const snippet = blockSummary.children.find(n => n.className === 'reasoning-preview-text');
assert.equal(snippet.textContent, 'first second third', 'the summary shows the opening words');
assert.equal(recovery.run("reasoningPreview('  \\n  Let me verify the parser\\nmore')"), 'Let me verify the parser', 'the snippet skips blank lines and collapses whitespace');
assert.ok(recovery.run("reasoningPreview('x'.repeat(200))").endsWith('…'), 'a long first line is cut with an ellipsis');
assert.equal(recovery.run("reasoningPreview('   ')"), '(no text)', 'an empty block still has a label');
const progress = browser();
progress.run("selected='one'; $('login').hidden=true; snapshot({state:'starting',queued:0})");
assert.equal(progress.get('state-icon').textContent, '⏳', 'the one glyph while the machine works');
assert.equal(progress.get('state-icon').className.includes('busy-indicator'), true, 'and it spins');
assert.equal(progress.get('tool-time').hidden, true, 'no tool time before any tool ran');
assert.equal(progress.timers(), 1);
progress.run("snapshot({state:'starting',queued:1})");
assert.equal(progress.timers(), 1, 'repeated snapshots keep the single tick');
// Tool time is the host's cumulative figure; the browser interpolates between
// snapshots so it keeps moving while a tool runs.
progress.run("snapshot({state:'busy',phase:'tool',queued:0,tool_ms:2000,tool_calls:1,active_tool:{Name:'execute',Detail:'secret command'}})");
assert.equal(progress.get('tool-time').hidden, false, 'the tool time appears once a tool held the step');
assert.equal(progress.get('tool-time').textContent, '⏱ 2s · 1', 'time and call count');
assert.match(progress.get('tool-time').title, /1 call, 2s total/);
assert.ok(!progress.get('tool-time').title.includes('secret'));
progress.tick(3000);
assert.equal(progress.get('tool-time').textContent, '⏱ 5s · 1', 'the browser interpolates a running tool');
progress.run("snapshot({state:'busy',phase:'waiting_model',queued:0,tool_ms:5000,tool_calls:1})");
assert.equal(progress.get('tool-time').textContent, '⏱ 5s · 1', 'a reported figure replaces the interpolation');
progress.run("snapshot({state:'awaiting',queued:0,tool_ms:5000,tool_calls:1})");
assert.equal(progress.get('tool-time').textContent, '⏱ 5s · 1', 'the cumulative figure outlives the phase');
assert.equal(progress.timers(), 0, 'an idle session stops ticking');
progress.run("snapshot({state:'busy',queued:0})");
assert.equal(progress.get('tool-time').hidden, true, 'a fresh worker runtime reports no tool time');
// A prompt is the reader's turn: no spin, no tick, and it does not bill the wait.
progress.run("snapshot({state:'busy',phase:'tool',queued:0,tool_ms:5000,tool_calls:1,active_tool:{Name:'execute'},pending:{id:'p',kind:'confirm'}})");
assert.equal(progress.get('tool-time').textContent, '⏱ 5s · 1', 'the wait on the reader does not advance the tool clock');
assert.equal(progress.get('state-icon').textContent, '🙋');
assert.equal(progress.get('state-icon').className.includes('busy-indicator'), false, 'a prompt never spins');
assert.equal(progress.get('state').textContent, 'Waiting for approval');
assert.equal(progress.timers(), 0, 'a prompt stops the tick');
for (const state of ['awaiting','stopped']) {
  progress.run("snapshot({state:" + JSON.stringify(state) + ",queued:0})");
  assert.equal(progress.timers(), 0);
}
progress.run("snapshot({state:'busy',queued:0}); connect()");
const oldConnection = progress.connections[0];
oldConnection.onerror();
assert.equal(progress.timers(), 0, 'connection loss stops interval');
progress.tick(10000);
progress.run('connect()');
oldConnection.onmessage({data:JSON.stringify({kind:'event',event:{type:'snapshot',snapshot:{state:'busy',queued:0}}})});
assert.equal(progress.timers(), 0, 'obsolete connection cannot restart clock');
progress.connections[1].onmessage({data:JSON.stringify({kind:'event',event:{type:'snapshot',snapshot:{state:'busy',queued:0}}})});
assert.equal(progress.timers(), 1, 'reconnect resumes the tick');
for (const cleanup of ['disconnect()', 'loginNeeded()']) {
  progress.run("snapshot({state:'busy',queued:0}); " + cleanup);
  assert.equal(progress.timers(), 0);
}
progress.run("snapshot({state:'busy',queued:0}); loadHistory=async()=>{}; loadSnapshot=async()=>{}; select('two','/fixed')");
assert.equal(progress.timers(), 0, 'selection clears old timer immediately');
assert.equal(progress.get('tool-time').hidden, true, 'and the tool time with it');

const waiting = browser();
waiting.run("snapshot({state:'busy',queued:0,pending:{id:'answer',kind:'ask'}})");
waiting.tick(5000);
waiting.run("snapshot({state:'busy',queued:0,pending:{id:'answer',kind:'ask'}})");
assert.equal(waiting.get('state-icon').textContent, '❓', 'a question gets its own glyph');
assert.equal(waiting.get('state').textContent, 'Waiting for answer');
assert.equal(waiting.timers(), 0, 'waiting on the reader does not tick');

const phases = browser();
for (const [phase, label] of Object.entries({starting:'Starting…', waiting_model:'Waiting for model response', reasoning:'Receiving reasoning'})) {
  phases.run(`snapshot({state:'busy',phase:${JSON.stringify(phase)},queued:0})`);
  assert.equal(phases.get('state').textContent, label, 'the status line names the phase');
  assert.equal(phases.get('state-icon').textContent, '⏳', 'one rotating hourglass for every working phase');
  assert.equal(phases.get('state-icon').className.includes('busy-indicator'), true);
  phases.get('conversation').scrollTop = 17;
  phases.run(`snapshot({state:'busy',phase:${JSON.stringify(phase)},queued:0})`);
  assert.equal(phases.get('conversation').scrollTop, 17);
}
for (const name of ['execute','remote','read','write','edit','websearch','custom']) {
  const s = {state:'busy',phase:'tool',queued:0,active_tool:{Name:name,Target:'target',Detail:'<script>command</script> ' + 'x'.repeat(200)}};
  phases.run(`snapshot(${JSON.stringify(s)})`);
  assert.equal(phases.get('state').textContent.startsWith('Running ' + name + ' · target'), true, 'the state line names the tool');
  assert.equal(phases.get('state').textContent.length, 160);
  assert.ok(phases.get('state').title.includes(s.active_tool.Detail));
  phases.run(`snapshot(${JSON.stringify(s)}); activity({type:'output',data:'stale',snapshot:${JSON.stringify(s)}})`);
  assert.ok(!phases.get('state').textContent.includes('0 queued'));
}
for (const [kind, label] of [['confirm','Waiting for approval'],['ask','Waiting for answer']]) {
  phases.run(`snapshot({state:'busy',phase:'tool',queued:2,pending:{id:${JSON.stringify(kind)},kind:${JSON.stringify(kind)}}})`);
  assert.equal(phases.get('state').textContent, label + ' · 2 queued');
  assert.equal(phases.get('state-icon').textContent, kind === 'confirm' ? '🙋' : '❓');
  assert.equal(phases.get('state-icon').className.includes('busy-indicator'), false, 'a prompt never spins');
  assert.equal(phases.timers(), 0);
}
// Outside a running phase the state keeps its own still glyph (idle, stopped).
for (const [phase, icon] of [['awaiting','💤'],['stopped','⛔']]) {
  phases.run(`snapshot({state:${JSON.stringify(phase)},phase:${JSON.stringify(phase)},queued:0})`);
  assert.equal(phases.get('state-icon').textContent, icon, phase + ' has its own glyph');
  assert.equal(phases.get('state-icon').className.includes('busy-indicator'), false);
  assert.equal(phases.timers(), 0);
}

const page = browser();
page.run("selected = 'one'; snapshot({state:'busy',queued:0,pending:{id:'1',kind:'confirm',title:'Proceed?',tool:{Name:'edit',Target:'/f',Detail:'d',Reason:'r'}}})");
const promptTitle = page.pending().children[0];
for (let i = 0; i < 5; i++) {
  page.run("snapshot({state:'busy',queued:2,pending:{id:'1',kind:'confirm',title:'Proceed?',tool:{Name:'edit',Target:'/f',Detail:'d',Reason:'r'}}})");
  assert.equal(page.pending().children[0], promptTitle, 'same prompt keeps its card (focus/draft preserved)');
}
page.run("snapshot({state:'busy',queued:0,pending:{id:'2',kind:'confirm',title:'Next?',tool:{Name:'edit',Target:'/f',Detail:'d',Reason:'r'}}})");
assert.notEqual(page.pending().children[0], promptTitle, 'a new prompt rebuilds the card');
page.run("snapshot({state:'awaiting',queued:0})");
assert.equal(page.pending().children.length, 0);
const confirmation = {state:'busy',queued:0,pending:{id:'3',kind:'confirm',title:'Review edit',tool:{Name:'edit',Target:'/fixed/file',Detail:'replace text',Reason:'fix',Diff:'-old\n+new'}}};
function show(target) { target.run("selected = 'one'; snapshot(" + JSON.stringify(confirmation) + ')'); }
show(page);
assert.match(page.pending().textContent, /🔧 edit · \/fixed\/file/);
assert.match(page.pending().textContent, /-old\n\+new/);
const preview = page.pending().children.find(node => node.className === 'diff');
assert.match(preview.children[0].className, /diff-remove/);
assert.match(preview.children[1].className, /diff-add/);
page.run('snapshot(' + JSON.stringify(confirmation) + ')');
assert.equal(page.pending().children.find(node => node.className === 'diff'), preview);
page.run("clearPending(); selected = 'two'; snapshot({state:'awaiting',queued:0})");
show(page);
assert.match(page.pending().textContent, /-old\n\+new/, 'session switch recovers snapshot diff');
const reloaded = browser(); show(reloaded);
assert.match(reloaded.pending().textContent, /-old\n\+new/, 'fresh page recovers snapshot diff');
// A stored turn now carries the host's parsed envelope (runner.HistoryTurn), so
// the browser never parses protocol JSON itself. These fixtures are written the
// way the model spoke — the envelope inside Content — so this projects one the
// way the host does: parse the object and publish its fields beside the verbatim
// Content. A turn that is not one object stays raw prose, as the host sends it.
function historyTurn(turn) {
  if (typeof turn.Content !== 'string') return turn;
  let envelope = null;
  try { const value = JSON.parse(turn.Content); if (value && typeof value.action === 'string') envelope = value; } catch (_) {}
  if (!envelope) return turn;
  const out = {...turn, action: envelope.action};
  if (envelope.toolname) out.toolname = envelope.toolname;
  if (envelope.reason) out.reason = envelope.reason;
  if (envelope.payload !== undefined) out.payload = envelope.payload;
  return out;
}
const turns = [
  {Role:'assistant',At:'2026-01-02T03:04:05Z',Content:JSON.stringify({action:'done',payload:'All set.\n```sh\necho ok\n```'})},
  {Role:'assistant',Content:JSON.stringify({action:'tool',toolname:'edit',reason:'Fix typo',payload:{path:'/file',old_string:'old',new_string:'<script>alert(1)</script>'}})},
  {Role:'assistant',Content:'<img src=x onerror=alert(1)>'}
].map(t => historyTurn(t));
page.run('renderTurns(' + JSON.stringify(turns) + ')');
assert.match(page.get('history').textContent, /Complete/);
const doneHeading = descendants(page.get('history')).find(n => typeof n.className === 'string' && /\bturn-heading\b/.test(n.className));
assert.ok(doneHeading.children.some(n => /\bbadge\b/.test(n.className) && /Complete/.test(n.textContent)), 'the Complete badge shares the heading row');
assert.match(page.get('history').textContent, /Fix typo/);
assert.match(page.get('history').textContent, /\+<script>alert\(1\)<\/script>/);
function descendants(node) { return [node, ...node.children.flatMap(descendants)]; }
assert.match(page.get('history').textContent, /echo ok/);
assert.ok(!descendants(page.get('history')).some(node => ['script','img'].includes(node.tag)), 'hostile text never becomes markup');
// A turn's timestamp is rendered from turn.At; a turn without one gets none.
const stamps = descendants(page.get('history')).filter(node => node.tag === 'time' && node.className === 'turn-time');
assert.equal(stamps.length, 1, 'only the turn carrying At gets a timestamp');
assert.match(stamps[0].textContent, /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/, 'the timestamp is a formatted date/time');
// A stored turn offers a revocable Essential toggle; a just-streamed one (no Seq)
// cannot be marked yet, so its toggle is disabled.
const flagged = browser();
flagged.run('renderTurns(' + JSON.stringify([
  {Role:'user', Kind:'input', Seq:3, essential:true, Content:'keep me'},
]) + ')');
const flagButtons = descendants(flagged.get('history')).filter(n => n.tag === 'button' && /Essential/.test(n.textContent));
assert.equal(flagButtons.length, 1, 'a stored card offers an Essential toggle');
assert.match(flagButtons[0].textContent, /★/, 'an essential turn is marked');
assert.equal(flagButtons[0].disabled, false, 'a persisted turn can be toggled');
const unstored = browser();
unstored.run('renderTurns(' + JSON.stringify([{Role:'user', Kind:'input', Content:'fresh'}]) + ')');
const unstoredToggle = descendants(unstored.get('history')).find(n => n.tag === 'button' && /Essential/.test(n.textContent));
assert.equal(unstoredToggle, undefined, 'an unpersisted turn has no Essential toggle');
// Token totals compact large numbers (k/M).
page.run("usageSnapshot({usage_calls:2, usage:{Prompt:1500,Completion:20,Total:1520}, total_usage:{Prompt:2500000,Completion:1200,Total:2501200}, context_tokens:512000})");
assert.match(page.get('token-total').textContent, /total 2\.5M/, 'large totals use M');
assert.match(page.get('token-total').textContent, /out 1\.2k/, 'thousands use k');
assert.equal(page.get('token-round').textContent, 'Round · in 1.5k · out 20', 'the header line reports spend, never context');
// A provider that accounts for its prefix cache shows the hit share; one that says
// nothing shows no figure at all, because a silent 0 is unknown, not a miss.
page.run("usageSnapshot({usage_calls:2, usage:{Prompt:1000,Completion:20,Total:1020,Cached:940}, total_usage:{Prompt:1000,Completion:20,Total:1020,Cached:940}, context_tokens:512000})");
assert.equal(page.get('token-round').textContent, 'Round · in 1k · cache 94% · out 20', 'a reported cache share lands in the round line');
assert.match(page.get('token-usage').title, /940 of the prompt \(94%\) came from the provider's prefix cache/, 'the tooltip names the cached tokens');
page.run("usageSnapshot({usage_calls:2, usage:{Prompt:1000,Completion:20,Total:1020,Cached:0}, total_usage:{Prompt:1000,Completion:20,Total:1020,Cached:0}, context_tokens:512000})");
assert.equal(page.get('token-round').textContent, 'Round · in 1k · out 20', 'an unreported cache stays out of the line');
// The context figure belongs to the panel, where it is the projection's estimate
// measured against the compaction budget.
page.run("contextEstimate = {tokens: 331100, turns: 3531}; paintTokens()");
assert.equal(page.get('context-size').textContent, 'Context · ~331.1k / 512k (65%)', 'the panel carries the context figure with its budget');
assert.equal(page.get('context-detail').textContent, 'estimated · 3531 turns', 'the qualifiers sit on their own row');
page.run("usageSnapshot({})");
page.run("activity({type:'reasoning',data:'first '}); activity({type:'reasoning',data:'second'})");
assert.ok(!page.get('live-progress').textContent.includes('first second'), 'live reasoning stays out of the activity log');
assert.equal(page.get('reasoning-preview').hidden, false);
assert.equal(page.get('reasoning-text').textContent, 'first second');
assert.equal(page.get('reasoning-text').scrollTop, 1000);
// Reading earlier thinking must not be yanked back to the tail by the next
// delta; scrolling back to the bottom re-arms the follow.
page.run("$('reasoning-text').scrollTop = 200; activity({type:'reasoning',data:' third'})");
assert.equal(page.get('reasoning-text').textContent, 'first second third', 'the text still grows while scrolled up');
assert.equal(page.get('reasoning-text').scrollTop, 200, 'scrolled-up reasoning does not jump to the tail');
page.run("$('reasoning-text').scrollTop = 1000; activity({type:'reasoning',data:' fourth'})");
assert.equal(page.get('reasoning-text').scrollTop, 1000, 'at the bottom the follow resumes');
assert.equal(page.run('reasoningAtBottom(null)'), true, 'a missing element never blocks');
assert.equal(page.run("$('reasoning-text').scrollHeight = 400; $('reasoning-text').scrollTop = 0; reasoningAtBottom($('reasoning-text'))"), true, 'content that does not overflow is always at the bottom');
page.run("$('reasoning-text').scrollHeight = 1000; $('reasoning-text').scrollTop = 1000");
page.run("historyTotal=0; activity({type:'tool_call',data:{Name:'execute',Detail:'echo ok'}}); activity({type:'tool_output',data:'ok\\n'}); activity({type:'tool_result',data:{OK:true,Message:'finished'}})");
assert.equal(page.get('reasoning-preview').hidden, true);
assert.equal(page.get('reasoning-text').textContent, '');
assert.equal(page.get('live-progress').children.length, 0, 'tools are not logged in the context panel');
assert.equal(page.get('reasoning-log').children.length, 1, 'the finished reasoning block lands in the reasoning widget');
assert.match(page.get('reasoning-log').textContent, /first second/, 'finished reasoning is kept newest-first');
assert.ok(!page.get('live-progress').textContent.includes('echo ok'), 'tool calls and output are not logged in the context panel');
// The stored observation is written by the loop as "[exec result]: exit code N"
// followed by the output; the fixture uses that shape so the card is what a
// served transcript actually produces.
page.run('durable=' + JSON.stringify([{Role:'assistant',Kind:'output',Content:JSON.stringify({action:'tool',toolname:'execute',payload:'echo ok'})},{Role:'user',Kind:'tool_result',Content:'[exec result]: exit code 0\nok'}].map(t => historyTurn(t))) + '; paintConversation()');
assert.equal(page.get('history').children.length, 1, 'persisted tool result nests under its call');
assert.equal(page.get('live-progress').children.length, 0, 'durable refresh preserves the independent context log');
// One Output per card: the stored result is the record, the streamed copy is not
// drawn beside it, and the outcome rides on the badge line as a chip.
assert.match(page.get('history').textContent, /Output/, 'the result is one disclosure');
assert.ok(!page.get('history').textContent.includes('Execution log'), 'the streamed copy is not duplicated next to the stored one');
assert.equal(descendants(page.get('history')).filter(n => n.tag === 'summary' && n.textContent === 'Output').length, 1, 'one Output disclosure, not Result plus Execution log');
assert.equal(descendants(page.get('history')).find(n => /\btool-status\b/.test(n.className)).textContent, 'exit 0', 'the outcome is a chip on the badge line');
page.run('paintConversation()');
assert.equal(page.get('history').children.length, 1, 'repeat refresh remains idempotent');
assert.equal(descendants(page.get('history')).filter(n => n.tag === 'summary' && n.textContent === 'Output').length, 1, 'and does not stack a second Output');
page.run("historyTotal=2; activity({type:'tool_call',data:{Name:'execute',Detail:'echo ok'}})");
assert.equal(page.get('live-progress').children.length, 0, 'tool calls are not logged in the context panel');
assert.equal(page.get('conversation').scrollTop, 0, 'tool activity does not scroll chat');
page.get('conversation').scrollTop = 123;
page.run("activity({type:'output',data:'new response'})");
assert.equal(page.get('events').scrollTop, 1000, 'activity always follows latest');
assert.equal(page.get('conversation').scrollTop, 123, 'received activity preserves reading position');
assert.equal(page.pending().children[0].id, 'pending-title', 'floating prompt has an accessible heading');
assert.deepEqual(descendants(page.pending()).filter(n => n.tag === 'button').map(n => n.textContent), ['Approve', 'Decline'], 'approval has no accidental dismiss action');
page.run("selected='one'; snapshot(" + JSON.stringify({state:'busy',queued:0,pending:{id:'cmd',kind:'confirm',title:'Execute this command?',tool:{Name:'execute',Target:'bash',Detail:'ls && sudo rm x',CommandSegments:['ls &&','sudo rm x'],UntrustedSegments:[1]},untrusted:['sudo']}}) + ')');
assert.deepEqual(descendants(page.pending()).filter(n => n.tag === 'button').map(n => n.textContent), ['Once', 'Trust session', 'Always', 'Decline'], 'command approval offers trust choices');
assert.match(page.pending().textContent, /not trusted: sudo/);
const marked = descendants(page.pending()).filter(n => n.tag === 'span' && n.className === 'cmd-untrusted');
assert.equal(marked.length, 1, 'only the untrusted segment is marked');
assert.match(marked[0].textContent, /sudo rm x/);
page.run("selected='one'; snapshot(" + JSON.stringify({state:'busy',queued:0,pending:{id:'pth',kind:'confirm',title:'Create /etc/x?',tool:{Name:'write',Target:'/etc/x'},untrusted:['/etc'],trust_target:'path'}}) + ')');
assert.match(page.pending().textContent, /outside trusted paths: \/etc/, 'a path confirmation is worded as a path, not a command');
page.run("selected='one'; snapshot(" + JSON.stringify({state:'busy',queued:0,pending:{id:'dir',kind:'confirm',title:'Execute this command?',tool:{Name:'execute',Target:'bash',Dir:'/var/log',Detail:'df -h'}}}) + ')');
assert.match(page.pending().textContent, /\(in \/var\/log\)/, 'the confirmation shows the working directory');
// Tools are not logged; distinct context cards (a flushed reasoning block each)
// bound the panel, and consecutive output coalesces into one capped card.
page.run("$('live-progress').replaceChildren(); clearReasoningLog(); liveCard=null; liveText=''; liveType=''; for(let i=0;i<120;i++){ activity({type:'reasoning',data:'consideration '+i}); activity({type:'tool_call',data:{Name:'execute',Detail:'x'}}) }");
assert.equal(page.get('reasoning-log').children.length, 60, 'the inline reasoning log is bounded');
page.run("$('live-progress').replaceChildren(); liveCard=null; liveText=''; liveType=''; activity({type:'output',data:'x'.repeat(20000)}); activity({type:'output',data:'tail'})");
assert.equal(page.get('live-progress').children.length, 1, 'consecutive output coalesces into one card');
assert.equal(page.get('live-progress').lastElementChild.lastElementChild.textContent.length, 16000, 'streamed text is capped');
assert.ok(page.get('live-progress').lastElementChild.textContent.endsWith('tail'), 'stream chunks coalesce');
assert.equal(page.get('notes-widget').hidden, false, 'a context note reveals the notes widget');
assert.equal(page.get('live-progress').lastElementChild.firstElementChild.textContent, 'Note', 'an ordinary output is labelled as a note');
page.run("$('live-progress').replaceChildren(); liveCard=null; liveText=''; liveType=''; activity({type:'output',data:'compacted older turns into a summary'})");
assert.equal(page.get('live-progress').lastElementChild.firstElementChild.textContent, 'Compaction', 'a compaction note is labelled Compaction');
page.run("activity({type:'notice',data:'trusted from now on: /srv'}); toast('b'); toast('c')");
assert.equal(page.run('toastHost.children.length'), 3, 'toasts are bounded');
assert.equal(page.run("toastHost.firstElementChild.className"), 'toast');
assert.equal(page.run("toastHost.firstElementChild.textContent"), 'trusted from now on: /srv', 'a notice is toasted, not only logged');
page.run("selected=''; location.pathname='/'; localStorage.setItem('pai.session','two'); restoreSession([{name:'one',cwd:'/a'},{name:'two',cwd:'/b'}])");
assert.equal(page.run('selected'), '', 'a bare page does not reopen the remembered session');
page.run("selected=''; location.pathname='/'; localStorage.setItem('pai.session','ghost'); restoreSession([{name:'one',cwd:'/a'}])");
assert.equal(page.run('selected'), '', 'a remembered name is ignored');
page.run("selected=''; controls()"); assert.equal(page.get('send').disabled, true);
page.run("selected='one'; $('message').value='  '; controls()"); assert.equal(page.get('send').disabled, true);
page.run("$('message').value='next'; snapshot({state:'busy',queued:1}); controls()");
assert.equal(page.get('send').disabled, false, 'busy runtime accepts queued sends');
page.run("action = kind => { globalThis.sent = kind; }; globalThis.sent = null; globalThis.prevented = false; composerKey({key:'Enter',isComposing:true,preventDefault(){globalThis.prevented=true}})");
assert.equal(page.run('sent'), null); assert.equal(page.run('prevented'), false);
page.run("composerKey({key:'Enter',shiftKey:true,preventDefault(){globalThis.prevented=true}})"); assert.equal(page.run('sent'), null);
page.run("composerKey({key:'Enter',preventDefault(){globalThis.prevented=true}})"); assert.equal(page.run('sent'), 'send');

function completion(content, action = 'done') {
  const p = browser();
  const turn = historyTurn({Role:'assistant', Content:JSON.stringify({action, payload:content})});
  p.run('renderTurns(' + JSON.stringify([turn]) + ')');
  return p.get('history');
}
// The minimal DOM does not pretend to implement DOMPurify. Test fail-closed
// behavior here; an optional real DOM runner below exercises the actual bundles.
for (const content of ['# Heading\n**bold**', '<img src=x onerror=alert(1)>', 'x'.repeat(100001)]) {
  assert.equal(descendants(completion(content)).find(n => n.className === 'prose').textContent, content);
}
for (const url of ['javascript:alert(1)','data:text/html,evil','/relative','//example.com','mailto:a@example.com','https://','https://exa\tmple.com']) assert.equal(page.run('safeMarkdownURL(' + JSON.stringify(url) + ')'), false);
for (const url of ['https://example.com','HTTP://example.com/path']) assert.equal(page.run('safeMarkdownURL(' + JSON.stringify(url) + ')'), true);
const wiring = browser();
wiring.run(`globalThis.marked = {Renderer: class {}, parse(value, options) { globalThis.options = options; return 'untrusted parser output'; }};
  globalThis.DOMPurify = {isSupported:true, sanitize(value, config) {
    if (value !== 'untrusted parser output' || !config.RETURN_DOM_FRAGMENT || config.ALLOWED_TAGS.includes('img')) throw Error('unsafe configuration');
    const fragment = document.createElement('fragment'); fragment.textContent = 'sanitized'; fragment.querySelectorAll = () => []; return fragment;
  }};`);
assert.equal(wiring.run("completeProse('**bold**').textContent"), 'sanitized');
assert.equal(wiring.run("options.renderer.html({text:'<img src=x>'})"), '&lt;img src=x&gt;');
// The model's reason is Markdown too: it must go through the same renderer as
// the payload, keep its muted styling, and never be left as a plain-text span.
wiring.run("renderTurns(" + JSON.stringify([historyTurn({Role:'assistant', Content:JSON.stringify({action:'done', payload:'**answer**', reason:'checked **disk**'})})]) + ")");
const reasonNodes = descendants(wiring.get('history')).filter(n => /\breason-text\b/.test(n.className));
assert.equal(reasonNodes.length, 1);
assert.match(reasonNodes[0].className, /\bmarkdown\b/, 'reason is rendered as Markdown');
assert.equal(reasonNodes[0].textContent, 'sanitized');
assert.ok(!descendants(reasonNodes[0]).some(n => n.tag === 'span'), 'no plain-text span fallback for a rendered reason');
// Every non-tool action's payload is prose the reader reads, so all of them take
// the Markdown renderer. An `ask` reply used to bypass it and show its raw "###"
// and "**" while identical text in a `done` reply rendered.
for (const action of ['done', 'ask', 'terminate']) {
  wiring.run("$('history').replaceChildren(); renderTurns(" + JSON.stringify([historyTurn({Role:'assistant', Content:JSON.stringify({action, payload:'## Heading\n\n**bold**'})})]) + ")");
  const marked = descendants(wiring.get('history')).filter(n => n.className === 'markdown');
  assert.equal(marked.length, 1, action + ' payload is rendered as Markdown');
  assert.equal(marked[0].textContent, 'sanitized');
  assert.ok(!descendants(wiring.get('history')).some(n => n.className === 'prose'), action + ' payload is not left as plain text');
}
// A service's report and its "nothing to do" yield get their own heading and
// card treatment, so they stand out from an ordinary chat answer.
for (const [action, heading] of [['inform', '📢 PAI'], ['yield', '⏸️ PAI']]) {
  wiring.run("$('history').replaceChildren(); renderTurns(" + JSON.stringify([historyTurn({Role:'assistant', Content:JSON.stringify({action, payload:'notice'})})]) + ")");
  const card = wiring.get('history').children[0];
  assert.ok(card.classes.has('action-' + action), action + ' has its own card class');
  const title = descendants(card).find(n => /\bturn-heading\b/.test(n.className));
  assert.ok(title.textContent.startsWith(heading), action + ' heading names the action');
  assert.ok(title.children.some(n => typeof n.className === 'string' && /\bbadge\b/.test(n.className)), action + ' badge shares the heading row');
}
// The host trims an over-run for replay, but the stored Content still carries it
// and the projection names the first accepted action. Shown partly projected —
// exactly what the wire sends — a trailing second action must not turn the card
// into raw protocol JSON.
wiring.run("$('history').replaceChildren(); renderTurns(" + JSON.stringify([
  {Role:'assistant', Kind:'output', Content:'{"action":"inform","payload":"level 4.4"}{"action":"inform","payload":"again"}', action:'inform', payload:'level 4.4', reason:''},
]) + ")");
const overrun = wiring.get('history').children[0];
assert.ok(overrun.classes.has('action-inform'), 'an over-run report keeps its card class');
assert.ok(!descendants(overrun).some(n => n.className === 'prose'), 'protocol JSON is not printed for an over-run report');
assert.ok(descendants(overrun).some(n => n.className === 'markdown'), 'the accepted payload renders as prose');
assert.match(overrun.textContent, /Report/, 'the action is labelled');
// A tool payload is a command, not prose: it never becomes Markdown.
wiring.run("$('history').replaceChildren(); renderTurns(" + JSON.stringify([historyTurn({Role:'assistant', Content:JSON.stringify({action:'tool', toolname:'execute', payload:'echo **hi**'})})]) + ")");
assert.ok(!descendants(wiring.get('history')).some(n => n.className === 'markdown'), 'a tool payload stays a command');
wiring.run("DOMPurify.sanitize = () => { throw Error('failure'); }");
assert.equal(wiring.run("completeProse('**bold**').textContent"), '**bold**');

// A summary checkpoint is the model's stand-in for turns that are no longer
// replayed. Its internal label belongs in the heading, and its body is Markdown
// like any other model prose — it used to print the label and raw syntax.
const summarised = browser();
summarised.run('renderTurns(' + JSON.stringify([
  historyTurn({Role:'system', Kind:'summary', Content:'[conversation summary so far]\nCURRENT: the gate is closed; see `state.json`.'}),
]) + ')');
const summaryCard = summarised.get('history').children[0];
assert.match(summaryCard.className, /\bsummary\b/, 'a checkpoint gets its own quiet card');
const summaryHeading = descendants(summaryCard).find(n => /\bturn-heading\b/.test(n.className));
assert.match(summaryHeading.textContent, /Summary/, 'the internal label becomes a heading');
assert.ok(!summaryCard.textContent.includes('[conversation summary so far]'), 'the internal label is not left in the prose');
assert.match(summaryCard.textContent, /state\.json/, 'the summary body is shown');

// The browser never parses protocol JSON: a stored turn carries the host's
// parsed envelope, and a turn the host could not parse arrives without one and is
// shown exactly as stored rather than being guessed at locally.
const projected = browser();
projected.run('renderTurns(' + JSON.stringify([
  historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'done', payload:'**shipped**'})}),
  {Role:'assistant', Kind:'output', Content:'{"action":"done","payload":"half a re'},
]) + ')');
const projectedHistory = projected.get('history');
assert.match(projectedHistory.textContent, /Complete/, 'a projected reply keeps its action heading');
// The second turn has no projection because the host could not parse it, and the
// browser must not try: it stays the stored text. The contract is the projection
// itself — a turn with an action renders as that action, one without stays raw.
const projectedTurn = historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'done', payload:'**shipped**'})});
assert.equal(projected.run('turnResponse(' + JSON.stringify(projectedTurn) + ').action'), 'done', 'the host-projected turn renders as its action');
assert.equal(projected.run('turnResponse(' + JSON.stringify({Role:'assistant', Content:'{"action":"done","payload":"x"}'}) + ')'), null, 'a turn without a projection is not parsed locally');
assert.ok(descendants(projectedHistory).some(n => n.className === 'prose' && n.textContent.includes('half a re')), 'an unparsed turn is shown as stored');

// A payload whose fields are all known renders labelled fields rather than a raw
// JSON dump, which is what the search tools' object payloads depend on.
const search = browser();
search.run('renderTurns(' + JSON.stringify([historyTurn(
  {Role:'assistant', Content:JSON.stringify({action:'tool', toolname:'papersearch', payload:{source:'arxiv', query:'private decision tree', limit:5, sort:'relevance', year_from:2023}})})
]) + ')');
const searchHistory = search.get('history');
assert.match(searchHistory.textContent, /papersearch/, 'the tool name is shown');
assert.match(searchHistory.textContent, /private decision tree/, 'the query value is shown');
for (const label of ['source','query','sort','year from']) assert.match(searchHistory.textContent, new RegExp(label), 'papersearch field label ' + label);
assert.ok(!descendants(searchHistory).some(n => n.tag === 'summary' && n.textContent === 'Raw details'), 'known payload fields are not dumped as raw JSON');

// A read call shows its line window as one range, not separate offset/limit rows.
const reader = browser();
reader.run('renderTurns(' + JSON.stringify([historyTurn(
  {Role:'assistant', Content:JSON.stringify({action:'tool', toolname:'read', payload:{path:'/a/b.go', offset:100, limit:150}})})
]) + ')');
const readText = reader.get('history').textContent;
assert.match(readText, /\/a\/b\.go/, 'read shows the path');
// The range rides on the path rather than taking a labelled row of its own.
assert.match(readText, /\/a\/b\.go 100:249/, 'read appends the inclusive line range to the path');
assert.ok(!/Lines/.test(readText), 'read does not add a separate Lines row');
assert.ok(!/offset/.test(readText) && !/limit/.test(readText), 'read does not show offset/limit rows');

// One call can read several files. Each path gets its own line with the shared
// range, instead of the array collapsing to "a.go,b.go".
const readerList = browser();
readerList.run('renderTurns(' + JSON.stringify([historyTurn(
  {Role:'assistant', Content:JSON.stringify({action:'tool', toolname:'read', payload:{path:['/a/b.go', '/c/d.go'], offset:5, limit:10}})})
]) + ')');
const readList = readerList.get('history').textContent;
assert.match(readList, /\/a\/b\.go 5:14/, 'the first path keeps its own line');
assert.match(readList, /\/c\/d\.go 5:14/, 'the second path is shown too');
assert.ok(!/a\.go,c/.test(readList), 'a path list is not joined into one string');

// A tool result is one line of status on the badge and one Output disclosure. The
// old card repeated itself: the stored result under "Result" and the same bytes
// again under "Execution log", plus a "Raw details" JSON block for a payload that
// held nothing but the working directory.
const call = (toolname, payload) => historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'tool', toolname, payload})});
const result = content => ({Role:'user', Kind:'tool_result', Content:content});
const outcomes = browser();
outcomes.run('renderTurns(' + JSON.stringify([
  call('read', {path:'/a/b.go', offset:12, limit:29}), result('[read result]\nFILE: /a/b.go\nLINES: 12–40 of 213\npackage main'),
  call('edit', {path:'/a/b.go', old_string:'a', new_string:'b'}), result('[edit result]\nFILE: /a/b.go\nREPLACED: 2 occurrences\nFIRST_CHANGED_LINE: 7'),
  call('execute', 'false'), result('[exec result]: exit code 1\nboom'),
  call('write', {path:'/n.go', content:'x'}), result('[write result]\nFILE: /n.go\nCREATED: 3 lines'),
]) + ')');
const outcomeCards = [...outcomes.get('history').children];
const chipOf = card => descendants(card).find(n => /\btool-status\b/.test(n.className)).textContent;
assert.equal(outcomeCards.length, 4, 'each call and its result is one card');
assert.equal(chipOf(outcomeCards[0]), '12–40 of 213', 'a read states its window');
assert.match(outcomeCards[0].textContent, /package main/, 'and its body is the output');
assert.equal(chipOf(outcomeCards[1]), '2 occurrences · line 7', 'an edit states what changed and where');
assert.equal(chipOf(outcomeCards[2]), 'exit 1', 'a failed command states its exit code');
assert.ok(/\bfailed\b/.test(descendants(outcomeCards[2]).find(n => /\btool-status\b/.test(n.className)).className), 'and is marked failed');
assert.equal(chipOf(outcomeCards[3]), 'new file · 3 lines', 'a write states what it created');
// The result body is one Output, and only the calls whose result HAS a body get
// one: an edit or write observation is its header alone (the path and the diff
// already sit on the card), so it adds no empty disclosure to click.
for (const card of outcomeCards) {
  const outputs = descendants(card).filter(n => n.tag === 'summary' && n.textContent === 'Output');
  assert.ok(outputs.length <= 1, 'a card never stacks Output disclosures');
  assert.ok(!descendants(card).some(n => n.tag === 'summary' && n.textContent === 'Result'), 'the old Result heading is gone');
}
assert.match(outcomeCards[0].textContent, /package main/, 'the stored output is the Output body');
// fetch: the content type is the chip; an error observation is marked failed.
const fetched = browser();
fetched.run('renderTurns(' + JSON.stringify([
  call('fetch', 'https://example.com/doc'), result('[fetch result]\nURL: https://example.com/doc\nTITLE: Doc\nTYPE: text/html; charset=utf-8\nNOTE: UNTRUSTED EXTERNAL CONTENT\n\n# Body'),
  call('fetch', 'http://127.0.0.1/'), result('[fetch error]\nURL: http://127.0.0.1/\nERROR: refusing private address 127.0.0.1'),
]) + ')');
const fetchCards = [...fetched.get('history').children];
assert.equal(chipOf(fetchCards[0]), 'text/html; charset=utf-8', 'fetch chip is the content type');
assert.ok(!/\bfailed\b/.test(descendants(fetchCards[0]).find(n => /\btool-status\b/.test(n.className)).className));
assert.match(fetchCards[0].textContent, /Body/, 'the extracted article is the Output');
assert.equal(chipOf(fetchCards[1]), 'error', 'a fetch error is a chip, not a success');
assert.ok(/\bfailed\b/.test(descendants(fetchCards[1]).find(n => /\btool-status\b/.test(n.className)).className), 'fetch error chip is marked failed');
assert.match(fetchCards[1].textContent, /private address/, 'the reason is kept in the body');
assert.match(outcomeCards[2].textContent, /boom/, 'a failed command keeps its output');
assert.equal(descendants(outcomeCards[1]).filter(n => n.tag === 'summary' && n.textContent === 'Output').length, 0, 'an edit result with no body adds no empty disclosure');

// A working directory is a caption on the command, not a field: it used to be the
// entire content of a "Raw details" JSON block under every execute card that named
// one. A write shows its path and folds its content behind one disclosure.
const shaped = browser();
shaped.run('renderTurns(' + JSON.stringify([
  call('execute', {cmd:'go test ./...', dir:'/srv/app'}),
  call('write', {path:'/n.go', content:'package main'}),
  call('edit', {path:'/a.go', old_string:'old', new_string:'new'}),
]) + ')');
const shapedCards = [...shaped.get('history').children];
assert.match(shapedCards[0].textContent, /in \/srv\/app/, 'the working directory is one caption line');
assert.ok(!descendants(shapedCards[0]).some(n => n.tag === 'summary' && n.textContent === 'Raw details'), 'a named directory no longer produces a Raw details block');
assert.match(shapedCards[1].textContent, /\/n\.go/, 'a write shows the path it created');
assert.equal(descendants(shapedCards[1]).filter(n => n.tag === 'summary' && n.textContent === 'Content').length, 1, 'and folds its content into one disclosure');
// One diff, not two: the removed and added lines of an edit form a single patch
// rather than "old_string" and "new_string" blocks side by side.
const shapedDiff = descendants(shapedCards[2]).filter(n => n.tag === 'pre' && /\bdiff\b/.test(n.className));
assert.equal(shapedDiff.length, 1, 'an edit shows one diff');
const shapedLines = descendants(shapedCards[2]).filter(n => n.tag === 'span' && /diff-line/.test(n.className));
assert.deepEqual(shapedLines.map(n => n.textContent), ['-old\n', '+new'], 'removed then added, as a patch reads');
assert.ok(/-remove/.test(shapedLines[0].className) && /-add/.test(shapedLines[1].className), 'and each line is tinted by direction');

// A batch reply is one card with one block per call, and each result attaches to
// its own block: the whole point of the batch is that the model gets every
// observation in one reply, so a card must not merge them into one blob.
const batched = browser();
batched.run('renderTurns(' + JSON.stringify([
  {Role:'assistant', Kind:'output', At:'2026-01-02T03:04:05Z', action:'tool', reason:'read the two files that define the parser',
   Content: JSON.stringify({action:'tool', reason:'read the two files that define the parser', calls:[
     {toolname:'read', payload:'internal/chat/response.go'},
     {toolname:'read', payload:'internal/chat/schema.go'}]}),
   calls: [{toolname:'read', payload:'internal/chat/response.go'}, {toolname:'read', payload:'internal/chat/schema.go'}]},
  {Role:'user', Kind:'tool_result', Content:'[read result]\nFILE: /w/internal/chat/response.go\nLINES: 1–600 of 600\npackage chat'},
  {Role:'user', Kind:'tool_result', Content:'[read result]\nFILE: /w/internal/chat/schema.go\nLINES: 1–250 of 250\npackage chat'},
]) + ')');
const batchCard = batched.get('history').children[0];
assert.equal(batched.get('history').children.length, 1, 'a batch is one card');
assert.match(batchCard.textContent, /2 calls/, 'the badge states the batch size');
assert.match(descendants(batchCard).find(n => /\bbadge\b/.test(n.className)).textContent, /^📦 2 calls$/, 'a batch is a toolbox glyph, not a phone call');
// The reply's reason rides the card's first row beside the badge; an inherited
// reason is not repeated inside every call block.
const topRow = descendants(batchCard).find(n => /\btool-head\b/.test(n.className));
assert.ok(topRow && descendants(topRow).some(n => /\breason-inline\b/.test(n.className) && /read the two files/.test(n.textContent)), 'the reason shares the badge row');
assert.equal(descendants(batchCard).filter(n => /\breason-inline\b/.test(n.className)).length, 1, 'an inherited reason is shown once');
const blocks = descendants(batchCard).filter(n => /\bcall-item\b/.test(n.className));
assert.equal(blocks.length, 2, 'one block per call');
assert.match(blocks[0].textContent, /response\.go/, 'the first block names its own target');
assert.match(blocks[1].textContent, /schema\.go/, 'and the second its own');
const chips = blocks.map(b => descendants(b).find(n => /\btool-status\b/.test(n.className)));
assert.equal(chips[0].textContent, '1–600 of 600', 'the first result lands on the first block');
assert.equal(chips[1].textContent, '1–250 of 250', 'and the second on the second');
assert.equal(descendants(blocks[0]).filter(n => n.tag === 'summary' && n.textContent === 'Output').length, 1, 'each block holds its own Output');
assert.equal(descendants(blocks[1]).filter(n => n.tag === 'summary' && n.textContent === 'Output').length, 1);
// A single call keeps exactly the card it had: the batch path must not add a block.
const single = browser();
single.run('renderTurns(' + JSON.stringify([
  historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'tool', toolname:'read', payload:'/a/b.go'})}),
]) + ')');
assert.equal(descendants(single.get('history')).filter(n => /\bcall-item\b/.test(n.className)).length, 0, 'a single call is not wrapped in a batch block');
// A tool card's corner actions share its one header row with the badge.
const toolActions = browser();
toolActions.run('renderTurns(' + JSON.stringify([
  historyTurn({Role:'assistant', Kind:'output', Seq:3, Content:JSON.stringify({action:'tool', toolname:'execute', payload:'echo ok', reason:'check'})}),
]) + ')');
const toolHeadRow = descendants(toolActions.get('history')).find(n => /\btool-head\b/.test(n.className));
assert.ok(descendants(toolHeadRow).some(n => /\bturn-actions\b/.test(n.className)), 'tool card actions share the tool head row');
assert.equal(descendants(toolActions.get('history')).filter(n => /\bturn-actions-row\b/.test(n.className)).length, 0, 'no second actions row remains');
assert.match(single.get('history').textContent, /read/, 'and still shows its tool name');
// A single tool card with a reason keeps the reason on the badge row, not below it.
const withReason = browser();
withReason.run('renderTurns(' + JSON.stringify([
  historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'tool', toolname:'execute', payload:'echo ok', reason:'check the shell still answers'})}),
]) + ')');
const reasonHead = descendants(withReason.get('history')).find(n => /\btool-head\b/.test(n.className));
assert.ok(reasonHead && descendants(reasonHead).some(n => /\breason-inline\b/.test(n.className) && /check the shell/.test(n.textContent)), 'a tool reason rides the badge row');
assert.ok(!descendants(withReason.get('history')).some(n => n.className === 'badge' && n.textContent === 'Reason'), 'no separate Reason label');
// Long reasons wrap inside the heading, and the corner actions sit at the row's
// right edge after the reason instead of being absolutely positioned over it.
const laidOut = browser();
laidOut.run('renderTurns(' + JSON.stringify([
  historyTurn({Role:'assistant', Kind:'output', Seq:2, Content:JSON.stringify({action:'inform', payload:'notice', reason:'a very long reason that should wrap inside the heading instead of running under the corner buttons and squeezing the speaker label'})}),
]) + ')');
const headRow = descendants(laidOut.get('history')).find(n => /\bturn-heading\b/.test(n.className));
assert.ok(headRow, 'the reply keeps its heading row');
const order = headRow.children.map(n => n.className);
assert.ok(order.findIndex(c => /\bbadge\b/.test(c)) < order.findIndex(c => /\breason-inline\b/.test(c)), 'the reason follows the badge');
assert.ok(order.findIndex(c => /\breason-inline\b/.test(c)) < order.findIndex(c => /\bturn-actions\b/.test(c)), 'and the corner actions follow the reason at the right edge');
assert.ok(descendants(headRow).some(n => n.className === 'retry-btn') && descendants(headRow).some(n => /\bessential-toggle\b/.test(n.className)), 'retry and essential ride the heading row');

// A multi-file edit result is one card: the chip states how many files and how many
// replacements, and the per-file blocks (each with its own path and changed region)
// stay in the body rather than being flattened into the first file's fields.
const multi = browser();
multi.run('renderTurns(' + JSON.stringify([
  call('edit', {files: [{path: '/w/a.go', edits: []}, {path: '/w/b.go', edits: []}]}),
  result('[edit result]\nFILES: 2\nREPLACED: 3 occurrences\n\nFILE: /w/a.go\nFIRST_CHANGED_LINE: 4\nLINES: 20\nCHANGED:\n>     4\talpha\n\nFILE: /w/b.go\nFIRST_CHANGED_LINE: 9\nLINES: 30\nCHANGED:\n>     9\tbeta'),
]) + ')');
const multiCard = multi.get('history').children[0];
assert.equal(descendants(multiCard).find(n => /\btool-status\b/.test(n.className)).textContent, '2 files · 3 occurrences');
assert.ok(descendants(multiCard).some(n => n.tag === 'pre' && n.textContent.includes('/w/a.go')), 'the first file block is shown');
assert.ok(descendants(multiCard).some(n => n.tag === 'pre' && n.textContent.includes('/w/b.go')), 'and the second, not swallowed by a single-value field map');
assert.equal(descendants(multiCard).filter(n => n.tag === 'summary' && n.textContent === 'Output').length, 1, 'still one Output disclosure');

// The compaction threshold is a session setting: empty means "configured default",
// 0 means "never", and the hint must say which so an empty box is not read as zero.
const threshold = browser();
threshold.run('selected = "one"; generation++; compactAfterMetadata(200000, false);');
assert.equal(threshold.get('compact-after').value, '', 'the default leaves the box empty, not 0');
assert.equal(threshold.get('compact-after').placeholder, '200k', 'the default is shown greyed in the box');
threshold.run('compactAfterMetadata(0, true);');
assert.equal(threshold.get('compact-after').value, '0', 'an explicit zero is shown');
threshold.run('compactAfterMetadata(120000, true);');
assert.equal(threshold.get('compact-after').value, '120000', 'a set value is shown in the box');
assert.equal(threshold.get('apply-compact-after').disabled, true, 'Apply is disabled until the value changes');
// modelBlocked is set from the snapshot in the real page; an idle session is not
// blocked, which is the state this case is about.
threshold.run("modelBlocked = false; $('compact-after').value = '90000'; compactAfterDirty = true; compactAfterControls();");
assert.equal(threshold.get('apply-compact-after').disabled, false, 'a changed value enables Apply');

// A session's kind is a setting: the same control that edits a resident session's
// schedule offers to add one to a chat session, and says which it will do.
const schedule = browser();
schedule.run("selected = 'one'; selectedMode = 'chat'; modelBlocked = false; sessionMetadata({name:'one', mode:'chat'}); controls();");
assert.equal(schedule.get('edit-schedule').textContent, 'Add schedule', 'a chat session is offered a schedule');
assert.equal(schedule.get('edit-schedule').disabled, false, 'an idle session can be promoted');
schedule.run("sessionMetadata({name:'one', mode:'service'}); controls();");
assert.equal(schedule.get('edit-schedule').textContent, 'Edit schedule', 'a resident session edits the one it has');
schedule.run("modelBlocked = true; controls();");
assert.equal(schedule.get('edit-schedule').disabled, true, 'a busy session cannot change its kind');

// A chained command in a chat card is numbered at its operators, like the CLI,
// rather than arriving as one long wrapped line. A single command stays plain.
const commands = browser();
commands.run('renderTurns(' + JSON.stringify([
  {Role: 'assistant', Kind: 'output', Content: JSON.stringify({action: 'tool', toolname: 'execute', payload: 'cd /srv && go build ./... && go test ./...'})},
  {Role: 'assistant', Kind: 'output', Content: JSON.stringify({action: 'tool', toolname: 'execute', payload: 'ls -la'})},
].map(t => historyTurn(t))) + ')');
const cmdList = descendants(commands.get('history')).find(n => n.className === 'command-detail');
assert.ok(cmdList, 'a chained command renders as a command list');
assert.equal(cmdList.textContent, '   1 cd /srv &&\n   2 go build ./... &&\n   3 go test ./...\n', 'segments are numbered in order with their operators');
assert.equal(descendants(commands.get('history')).filter(n => n.className === 'command-detail').length, 1, 'a single command is not numbered');

// The context inspector renders the reconstructed message list: a head card, one
// card per turn with its state, the tail, and the settings strip. loadContext is
// async, so its synchronous renderer is what is exercised here.
const inspector = browser();
inspector.run("selected='one'");
inspector.run('renderContext(' + JSON.stringify({
  head: 'HEAD TEXT', tail: 'TAIL TEXT', model: 'deepseek:test', total: 3, offset: 0,
  config: {keep_turns: 3, max_turns: 20, elide_min_bytes: 8000, elide_after_tokens: 200000, elide_head_lines: 8, elide_tail_lines: 4},
  cards: [
    {seq: 1, role: 'user', kind: 'input', original: 'hello', sent: 'hello', state: 'sent'},
    {seq: 2, role: 'user', kind: 'tool_result', original: 'LONG BODY', sent: 'LONG', state: 'elided'},
    {seq: 3, role: 'user', kind: 'input', original: 'old words', sent: '', state: 'summarized_away'},
  ],
}) + ')');
const ctxText = inspector.get('context-body').textContent;
assert.match(ctxText, /HEAD TEXT/, 'the head is rendered');
assert.match(ctxText, /TAIL TEXT/, 'the tail is rendered');
assert.match(ctxText, /#1/, 'cards are numbered');
assert.match(ctxText, /elided/, 'an elided card shows its state');
assert.match(ctxText, /summarized away/, 'a not-sent card states why');
assert.match(inspector.get('context-meta').textContent, /keep 3/, 'the settings strip is rendered');
assert.match(ctxText, /messages 1–3 of 3/, 'the strip names the loaded slice');
assert.match(ctxText, /start of the conversation/, 'a whole-transcript view says so');
// A card's size is UTF-8 bytes, the unit the compaction knobs use, so multi-byte
// text is not under-reported by a code-unit length.
inspector.run("renderContext({head:'H', tail:'T', model:'m', total:1, offset:0, config:{keep_turns:3,max_turns:20,elide_min_bytes:8000,elide_after_tokens: 200000, elide_head_lines: 8, elide_tail_lines: 4}, cards:[{seq:1,role:'user',kind:'input',original:'x',sent:'日本語',state:'sent'}]})");
const ctxWindow = descendants(inspector.get('context-body')).find(n => n.className === 'ctx-window');
assert.match(descendants(ctxWindow).find(n => n.className === 'ctx-size').textContent, /^9 B$/, 'sizes count UTF-8 bytes');
const inspectorButtons = () => descendants(inspector.get('context-body')).filter(n => n.tag === 'button');
const inspectorNotes = () => descendants(inspector.get('context-body')).filter(n => n.className === 'ctx-note').map(n => n.textContent);
// Card bodies are raw text, never Markdown: this is the payload the model gets, so
// nothing may interpret or reformat it. A fenced block must survive verbatim.
inspector.run("renderContext({head:'H', tail:'T', model:'m', total:1, offset:0, config:{keep_turns:3,max_turns:20,elide_min_bytes:8000,elide_after_tokens: 200000, elide_head_lines: 8, elide_tail_lines: 4}, cards:[{seq:1,role:'user',kind:'input',original:'x',sent:'```js\\nlet a = 1;\\n```',state:'sent'}]})");
assert.equal(descendants(inspector.get('context-body')).filter(n => n.className === 'prose').length, 0, 'the inspector never renders Markdown');
assert.match(inspector.get('context-body').textContent, /```js\nlet a = 1;\n```/, 'code fences are shown verbatim');
// A windowed view offers the page above it and names its slice.
inspector.run('renderContext(' + JSON.stringify({
  head: 'H', tail: 'T', model: 'm', total: 90, offset: 60,
  config: {keep_turns: 3, max_turns: 20, elide_min_bytes: 8000, elide_after_tokens: 200000, elide_head_lines: 8, elide_tail_lines: 4},
  cards: [{seq: 61, role: 'user', kind: 'input', original: 'hi', sent: 'hi', state: 'sent'}],
}) + ')');
assert.match(inspector.get('context-body').textContent, /messages 61–61 of 90/, 'a window names its slice');
assert.deepEqual(inspectorNotes(), [], 'the window strip uses its own class, not the card reason');
// Surgery controls appear only where they can change the send: a card in the
// replay window offers Edit/Drop, one outside it explains why it cannot.
const loadEarlier = () => inspectorButtons().find(b => b.textContent.startsWith('Load '));
assert.equal(loadEarlier().textContent, 'Load 60 earlier messages', 'the strip offers the earlier page');
inspector.run('renderContext(' + JSON.stringify({
  head: 'HEAD TEXT', tail: 'TAIL TEXT', model: 'deepseek:test', total: 4, offset: 0,
  config: {keep_turns: 3, max_turns: 20, elide_min_bytes: 8000, elide_after_tokens: 200000, elide_head_lines: 8, elide_tail_lines: 4},
  cards: [
    {seq: 1, role: 'user', kind: 'input', original: 'hello', sent: 'hello', state: 'sent'},
    {seq: 2, role: 'user', kind: 'tool_result', original: 'LONG BODY', sent: 'LONG', state: 'elided'},
    {seq: 3, role: 'user', kind: 'input', original: 'old words', sent: '', state: 'summarized_away'},
    {seq: 4, role: 'assistant', kind: 'output', original: 'ACTION\n[cmd result]\nfake', sent: 'ACTION', state: 'trimmed'},
  ],
}) + ')');
assert.deepEqual(inspectorButtons().map(b => b.textContent), ['Edit…', 'Drop', '☆ Essential', 'Edit…', 'Drop', '☆ Essential', 'Edit…', 'Drop', '☆ Essential'], 'sent, elided and over-run cards are editable and can be marked essential');
assert.deepEqual(inspectorNotes(), ['not editable — before the last summary'], 'a summarized-away card says why it is frozen');
// A turn the model over-ran is sent as its action, with the invention one click away
// and its own badge, so it is not confused with aged-out tool output.
assert.match(inspector.get('context-body').textContent, /over-ran/, 'the over-run badge has its own label');
assert.ok(descendants(inspector.get('context-body')).some(n => n.className === 'ctx-badge state-trimmed'), 'the over-run card carries its own state');
assert.match(inspector.get('context-body').textContent, /show what the model wrote past its action/, 'the original is one click away');
inspector.run('renderContext(' + JSON.stringify({
  head: 'H', tail: 'T', model: 'deepseek:test', total: 3, offset: 0,
  config: {keep_turns: 3, max_turns: 20, elide_min_bytes: 8000, elide_after_tokens: 200000, elide_head_lines: 8, elide_tail_lines: 4},
  cards: [
    {seq: 1, role: 'user', kind: 'input', original: 'hello', sent: 'trimmed', state: 'edited', essential: true},
    {seq: 2, role: 'user', kind: 'tool_result', original: 'big body', sent: '', state: 'dropped'},
    {seq: 3, role: 'user', kind: 'input', original: 'old', sent: '', state: 'capped'},
  ],
}) + ')');
// An edited card also offers Reset and hides the stored original behind a detail;
// a dropped card offers Reset instead of a redundant Drop.
assert.deepEqual(inspectorButtons().map(b => b.textContent), ['Edit…', 'Drop', '★ Essential', 'Reset', 'Edit…', '☆ Essential', 'Reset'], 'overridden cards offer Reset and an Essential toggle');
assert.ok(descendants(inspector.get('context-body')).some(n => /ctx-essential-card/.test(n.className)), 'an essential card is marked for previous/next navigation');
assert.deepEqual(inspectorNotes(), ['not editable — beyond max_turns'], 'a capped card says why it is frozen');
// Clicking Edit… swaps the body for a textarea seeded from what is sent.
const editButton = inspectorButtons().find(b => b.textContent === 'Edit…');
editButton.onclick();
const editor = descendants(inspector.get('context-body')).find(n => n.tag === 'textarea');
assert.ok(editor, 'Edit… swaps in an editor');
assert.equal(editor.value, 'trimmed', 'the editor seeds from the sent text');
const editorLabels = inspectorButtons().map(b => b.textContent);
assert.ok(editorLabels.includes('Save') && editorLabels.includes('Cancel'), 'the editor offers Save and Cancel');
// Save is withheld while the box is empty, so a stray keystroke cannot blank a
// turn that Drop exists to remove outright.
const saveButton = inspectorButtons().find(b => b.textContent === 'Save');
assert.equal(saveButton.disabled, false, 'non-empty text can be saved');
editor.value = '   '; editor.oninput();
assert.equal(saveButton.disabled, true, 'a blank replacement cannot be saved');
// A capped/summarized card is not editable while the session runs either: busy
// disables every control rather than silently dropping the click.
inspector.run('sessionBusy=true; renderContext(' + JSON.stringify({
  head: 'H', tail: 'T', model: 'm',
  config: {keep_turns: 3, max_turns: 20, elide_min_bytes: 8000, elide_after_tokens: 200000, elide_head_lines: 8, elide_tail_lines: 4},
  cards: [{seq: 1, role: 'user', kind: 'input', original: 'hi', sent: 'hi', state: 'sent'}],
}) + ')');
assert.ok(inspectorButtons().every(b => b.disabled), 'a running session disables the surgery controls');
assert.match(inspectorNotes().join(' '), /paused while the session runs/, 'the reason for the pause is shown');
inspector.run('sessionBusy=false');
// The toggle drives the app class and aria; a never-settling api keeps the async
// loadContext out of the way, since the class flip is what is under test.
inspector.run('api=()=>new Promise(()=>{}); setContextOpen(true)');
assert.equal(inspector.get('app').classes.has('context-open'), true, 'opening adds the app class');
assert.equal(inspector.get('show-context').checked, true, 'the switch reflects the mode');
inspector.run('setContextOpen(false)');
assert.equal(inspector.get('app').classes.has('context-open'), false, 'closing removes it');
assert.equal(inspector.get('show-context').checked, false);

// Optional test-only dependency, installed outside the repository. No build or
// production dependency; do not count the minimal DOM above as sanitizer tests.
// A command's output streams into the live log as it arrives instead of waiting for
// the next history refresh, which may never come while the tool is still running:
// tool_output events do not schedule one, precisely because each refresh refetches.
const live = browser();
live.run("selected='one'; liveSteps=[]; currentStep=null; $('history').replaceChildren(); paintConversation = () => {}");
live.run("activity({type:'tool_call',data:{Name:'execute',Target:'bash',Detail:'sleep 5'}})");
assert.equal(live.run('currentStep.output'), '', 'a step starts with an empty log');
assert.equal(live.run('typeof currentStep.log'), 'undefined', 'and no log node until a paint creates it');
live.run("currentStep.log = text('pre'); "
  + "activity({type:'tool_output',data:'line1\\n'}); activity({type:'tool_output',data:'line2\\n'})");
assert.equal(live.run('currentStep.output'), 'line1\nline2\n');
assert.equal(live.run('currentStep.log.textContent'), 'line1\nline2\n', 'chunks stream into the log node as they arrive');
live.run("currentStep.log = null; activity({type:'tool_output',data:'late'})");
assert.equal(live.run('currentStep.output'), 'line1\nline2\nlate', 'a chunk without a node is still recorded');

// The session settings are a <dialog> card, not a standing block: it opens from
// the header button, reports its state on that button, and closes however the
// platform dismisses it (the close button, Escape, or the backdrop). The event
// wiring is outside the harness's source, so the controller is driven directly.
const settings = browser();
assert.equal(settings.run('configOpen()'), false, 'the settings card starts closed');
assert.equal(settings.get('toggle-config').attributes['aria-expanded'], 'false');
settings.run('applyConfigOpen(true)');
assert.equal(settings.run('configOpen()'), true, 'the button opens the card');
assert.equal(settings.get('toggle-config').attributes['aria-expanded'], 'true', 'and the button reports it');
settings.run('applyConfigOpen(false)');
assert.equal(settings.run('configOpen()'), false, 'the close button closes it');
assert.equal(settings.get('toggle-config').attributes['aria-expanded'], 'false', 'and the button reports that too');
// The dialog fires its own close event when the platform dismisses it (Escape or
// the backdrop); the button's state must follow that event, not the click that did
// not happen.
settings.run('applyConfigOpen(true); $("config-panel").close()');
assert.equal(settings.get('toggle-config').attributes['aria-expanded'], 'false', 'a native dismiss (Escape) still clears the button state');
// The card is not standing chrome: its markup is closed on every boot.
const boot = browser({phone: true});
boot.run('applyLayoutDefaults()');
assert.equal(boot.run('configOpen()'), false, 'a phone boot does not leave the settings card open');

// The sidebar shows one directory at a time, and the tab is remembered: a reader
// who works from the group list should not be put back on sessions by a reload.
const sidebar = browser();
assert.equal(sidebar.get('sessions-body').hidden, false, 'sessions is the default tab');
assert.equal(sidebar.get('identity').hidden, true, 'the identity line starts hidden');
assert.equal(sidebar.get('tab-sessions').attributes['aria-selected'], 'true');
assert.equal(sidebar.get('groups-body').hidden, true, 'groups starts hidden');
sidebar.run("applySidebarTab('groups')");
assert.equal(sidebar.get('sessions-body').hidden, true, 'switching hides the session list');
assert.equal(sidebar.get('groups-body').hidden, false, 'and shows the group list');
assert.equal(sidebar.get('tab-groups').attributes['aria-selected'], 'true');
assert.equal(sidebar.get('tab-sessions').attributes['aria-selected'], 'false');
assert.equal(sidebar.get('open-group-create').hidden, false, 'creating a group belongs to the group tab');
assert.equal(sidebar.run("sessionStorage.getItem('pai.sidebarTab')"), 'groups', 'the choice is remembered in this tab');
assert.equal(sidebar.run("localStorage.getItem('pai.sidebarTab')"), null, 'and does not leak into a new tab');
sidebar.run("applySidebarTab('sessions')");
assert.equal(sidebar.get('open-group-create').hidden, true, 'and the create button leaves with it');
sidebar.run("sessionStorage.setItem('pai.sidebarTab','groups'); applySidebarTab(storedSidebarTab())");
assert.equal(sidebar.get('groups-body').hidden, false, 'a remembered tab is restored on boot in the same tab');
// A newly opened page (fresh sessionStorage) starts on Sessions even when another
// tab is showing the group list.
const newTab = browser();
newTab.run("applySidebarTab(storedSidebarTab())");
assert.equal(newTab.get('sessions-body').hidden, false, 'a new page starts on sessions');
assert.equal(newTab.get('groups-body').hidden, true, 'not on the group list another tab was viewing');

// A phone has no height to spare, so the composer's trust switches and the two
// occasional replies start folded and the settings grid starts collapsed. A wide
// screen is unchanged: the same markup, nothing hidden.
// The harness stops before the boot block (it would issue API calls), so the boot
// step is invoked explicitly here — that is exactly what runs on a real page.
const phone = browser({phone: true});
assert.equal(phone.run('phoneLayout()'), true, 'the harness reports the phone breakpoint');
phone.run('applyLayoutDefaults()');
assert.equal(phone.run('composerCollapsed()'), true, 'a phone starts with the composer compact');
assert.equal(phone.run("$('composer').classes.has('composer-compact')"), true, 'compact is a class the stylesheet owns, not per-control hidden flags');
assert.equal(phone.run('configOpen()'), false, 'and the settings card starts closed');
assert.equal(phone.get('composer-options').attributes['aria-expanded'], 'false', 'the toggle reports the compact state');
// Send must never fold away: it is the only way to act. Cancel folds with the rest
// while idle, and comes back while a run is in flight.
assert.notEqual(phone.get('send').hidden, true, 'send stays reachable');
phone.run('applyComposerCollapsed(!composerCollapsed())');
assert.equal(phone.run('composerCollapsed()'), false, 'the toggle expands the composer');
assert.equal(phone.run("localStorage.getItem('pai.composer-collapsed')"), '0', 'an explicit choice is remembered');
const wide = browser();
assert.equal(wide.run('phoneLayout()'), false);
assert.equal(wide.run('composerCollapsed()'), false, 'a wide screen keeps the composer open');
wide.run('applyComposerCollapsed(true)');
assert.equal(wide.run('composerCollapsed()'), true, 'and can fold the optional controls too');
assert.equal(wide.run("localStorage.getItem('pai.composer-collapsed')"), '1', 'the fold is remembered');
wide.run('applyComposerCollapsed(false)');
assert.equal(wide.get('send').hidden, false, 'send never folds at either width');
// While a run is in flight the compact row keeps a way to stop it.
wide.run("sessionBusy = true; applyComposerCollapsed(true); controls()");
assert.equal(wide.run("$('composer').classes.has('composer-busy')"), true, 'a busy run marks the composer so its stop button stays');
wide.run("sessionBusy = false; applyComposerCollapsed(false); controls()");
assert.equal(wide.run("$('composer').classes.has('composer-busy')"), false, 'and the mark clears when the run ends');
assert.equal(wide.run('configOpen()'), false, 'the settings card is closed until asked for, at every width');

// On a wide screen the same header buttons fold the side columns, so the
// conversation can take the whole width without dragging a panel around. The
// choice is per panel and remembered; a phone keeps drawers instead.
wide.run('applyLayoutDefaults()');
assert.equal(wide.run('sidebarHidden()'), false, 'both columns start open on a wide screen');
assert.equal(wide.run('activityHidden()'), false);
wide.run('applySidebarHidden(true)');
assert.equal(wide.run("$('app').classes.has('sidebar-folded')"), true, 'folding adds the layout class');
assert.equal(wide.get('toggle-sessions').attributes['aria-expanded'], 'false', 'and the button reports it closed');
assert.equal(wide.run("localStorage.getItem('pai.sidebarHidden')"), '1', 'the fold is remembered');
wide.run('applyActivityHidden(true)');
assert.equal(wide.run("$('app').classes.has('activity-folded')"), true);
assert.equal(wide.run("localStorage.getItem('pai.activityHidden')"), '1');
wide.run('applySidebarHidden(false); applyActivityHidden(false)');
assert.equal(wide.run("$('app').classes.has('sidebar-folded')"), false, 'unfolding clears the class');
const restored = browser();
restored.run("localStorage.setItem('pai.sidebarHidden','1'); applyLayoutDefaults()");
assert.equal(restored.run('sidebarHidden()'), true, 'a remembered fold is restored on a wide screen');
const phoneFold = browser({phone: true});
phoneFold.run("localStorage.setItem('pai.sidebarHidden','1'); applyLayoutDefaults()");
assert.equal(phoneFold.run('sidebarHidden()'), false, 'a phone uses the drawer, not a fold');

// Both side columns are draggable: the grid reads two CSS variables, so a drag is
// one custom-property write, and a handle has a keyboard path for the same change.
const resize = browser();
assert.equal(resize.run("clampColumnWidth('sidebar', 10)"), 180, 'a sidebar cannot be dragged to nothing');
assert.equal(resize.run("clampColumnWidth('sidebar', 9999)"), 520, 'nor swallow the conversation');
assert.equal(resize.run("clampColumnWidth('activity', 10)"), 220);
assert.equal(resize.run("clampColumnWidth('sidebar', 'nonsense')"), null, 'a non-number leaves the layout alone');
assert.equal(resize.run("columnWidthForPointer('sidebar', 340, 1400)"), 340, 'the sidebar width is the pointer from the left edge');
assert.equal(resize.run("columnWidthForPointer('activity', 1100, 1400)"), 300, 'the activity width is the pointer from the right edge');
assert.equal(resize.run("applyColumnWidth('sidebar', 340)"), 340);
assert.equal(resize.run("$('app').style['--sidebar-w']"), '340px', 'the grid variable carries the width');
assert.equal(resize.run("localStorage.getItem('pai.sidebarWidth')"), '340', 'the width is remembered');
resize.run("localStorage.setItem('pai.activityWidth','420'); applyLayoutDefaults()");
assert.equal(resize.run("$('app').style['--activity-w']"), '420px', 'a remembered width is restored on boot');
// Arrow keys move the same handles: for the sidebar, right widens; for the activity
// column, which grows leftward, left widens. The width the key starts from is the
// stored one, so each case sets its starting width first.
resize.run("applyColumnWidth('sidebar', 300); bindColumnResize($('sidebar-resize'), 'sidebar')");
resize.run("$('sidebar-resize').onkeydown({key:'ArrowRight', preventDefault(){}})");
assert.equal(resize.run("storedColumnWidth('sidebar')"), 316, 'ArrowRight widens the sidebar by 16px');
resize.run("applyColumnWidth('activity', 300); bindColumnResize($('activity-resize'), 'activity')");
resize.run("$('activity-resize').onkeydown({key:'ArrowLeft', preventDefault(){}})");
assert.equal(resize.run("storedColumnWidth('activity')"), 316, 'ArrowLeft widens the activity column, since it grows from the right');
resize.run("$('activity-resize').onkeydown({key:'Home', preventDefault(){}})");
assert.equal(resize.run("storedColumnWidth('activity')"), 300, 'Home restores the default width');
// A drawer over the conversation has two ways out: the scrim (touch) and Escape
// (keyboard). Both leave the header button reporting the truth.
const drawer = browser({phone: true});
// The test double implements toggle/remove/contains (what app.js uses), not add.
// The click handlers are wired below the harness's truncation point, so this
// exercises the handler body the scrim and Escape both call.
drawer.run("$('app').classList.toggle('sessions-open', true); $('toggle-sessions').setAttribute('aria-expanded','true')");
assert.equal(drawer.run('drawerOpen()'), true);
drawer.run('closeDrawers()');
assert.equal(drawer.run('drawerOpen()'), false, 'the scrim closes the drawer');
assert.equal(drawer.get('toggle-sessions').attributes['aria-expanded'], 'false', 'and the button reports it');
drawer.run("$('app').classList.toggle('activity-open', true)");
drawer.run('closeDrawers()');
assert.equal(drawer.run('drawerOpen()'), false, 'both drawers close together');

if (process.env.PAI_WEB_JSDOM) {
  const {JSDOM} = require(process.env.PAI_WEB_JSDOM);
  const dom = new JSDOM(fs.readFileSync(__dirname + '/index.html', 'utf8'), {runScripts:'outside-only', url:'https://pai.example'});
  const window = dom.window;
  for (const file of ['marked.min.js','purify.min.js']) window.eval(fs.readFileSync(__dirname + '/vendor/' + file, 'utf8'));
  // app.js starts with 'use strict', and eval'd strict code keeps its declarations
  // local: a bare window.eval(source) therefore leaves completeProse undefined and
  // these tests unable to run. Evaluate it inside a function and hand the pieces
  // back explicitly instead.
  const exposed = ['completeProse', 'prose', 'safeMarkdownURL', 'renderTurns', 'turnResponse', 'summaryParts', 'markdownFallback'];
  window.eval('globalThis.__app = (function(){\n' + source + '\nreturn {' + exposed.join(', ') + '};})()');
  const app = window.__app;
  const render = value => app.completeProse(String(value));
  assert.ok(app && typeof app.completeProse === 'function', 'app.js did not expose completeProse to the real DOM runner');
  const rendered = render('# Heading\n\n**bold** and `code`\n\n- one\n  - nested\n\n| A | B |\n| - | - |\n| c | d |\n\n[site](https://example.com)');
  for (const tag of ['h1','strong','code','ul ul','table','a']) assert.ok(rendered.querySelector(tag), tag);
  assert.equal(rendered.querySelector('a').rel, 'noopener noreferrer');
  assert.equal(rendered.querySelector('a').target, '_blank');
  const hostile = render('<script>alert(1)</script><img src=https://remote.example/x><svg onload=alert(1)><math><style>x</style><iframe src=x><form><input>\n\n![alt](https://remote.example/image)\n[bad](javascript:evil)');
  assert.equal(hostile.querySelector('script,img,svg,math,style,iframe,form,input,[style],[onload],[onerror]'), null);
  assert.equal(hostile.querySelector('a[href]'), null);
  assert.match(hostile.textContent, /<script>/);
  assert.match(render('![alt](https://example.com/image)').textContent, /alt/);
  // The reported bug, end to end in a real DOM: an `ask` reply is prose like any
  // other, so its Markdown must render instead of printing its raw syntax. The
  // turn carries the host's projection, which is what a served transcript sends.
  app.renderTurns([historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'ask', payload:'## Question\n\n**must** read this:\n\n- one\n- two'})})]);
  const askCard = window.document.getElementById('history');
  assert.ok(askCard.querySelector('h2') && askCard.querySelector('strong'), 'an ask reply renders its Markdown');
  assert.equal(askCard.querySelectorAll('li').length, 2, 'its list renders as list items');
  assert.ok(!askCard.textContent.includes('##') && !askCard.textContent.includes('**'), 'no raw Markdown syntax remains');
  dom.window.close();
  console.log('real DOM markdown/sanitizer tests passed');
} else console.log('SKIP real DOM sanitizer tests (set PAI_WEB_JSDOM to an external jsdom module path)');

async function verifyHistory() {
  const p = browser();
  p.run("selected='one'; globalThis.calls=[]; api=async path => { calls.push(path); const offset=Number(/offset=(\\d+)/.exec(path)[1]),limit=Number(/limit=(\\d+)/.exec(path)[1]); return {turns:Array.from({length:Math.min(limit,250-offset)},(_,i)=>({Role:'user',Content:String(offset+i)})),total:250,cwd:'/fixed'}; }");
  p.get('conversation').scrollTop = 123;
  await p.run('loadHistory(true)'); assert.equal(p.get('history').children.length, 30);
  assert.equal(p.get('history').children[0].textContent, 'You220', 'initial load shows latest tail');
  assert.equal(p.get('conversation').scrollTop, 1000, 'initial history follows latest');
  p.get('conversation').scrollTop = 123; p.run('followTail = false');
  p.run("globalThis.originalPaint=paintConversation; paintConversation=()=>{originalPaint(); $('conversation').scrollHeight+=500;}");
  await p.run('loadHistory()'); assert.equal(p.get('history').children.length, 60);
  assert.equal(p.get('conversation').scrollTop, 623, 'earlier history offsets the added height to preserve the viewport');
  p.run('paintConversation=originalPaint');
  await p.run('loadHistory(true)'); assert.equal(p.get('history').children.length, 60, 'refresh retains earlier loaded pages');
  await p.run('loadHistory()'); assert.equal(p.get('history').children.length, 90);
  p.get('conversation').scrollTop = 50; p.run('followTail = false');
  await p.run('loadHistory(true)');
  assert.equal(p.get('conversation').scrollTop, 50, 'unchanged refresh preserves reading position');
  const card = p.get('history').firstElementChild;
  card.open = true;
  p.run("snapshot({state:'busy',queued:0}); scheduleHistory()");
  p.tick(3000); await p.flush();
  assert.equal(p.get('conversation').scrollTop, 50, 'timer reload does not drag reader');
  assert.equal(p.get('history').firstElementChild, card, 'unchanged reload preserves DOM identity');
  assert.equal(card.open, true);
  await p.run('refreshHistory()');
  assert.equal(p.get('history').firstElementChild, card, 'poll reload preserves DOM');
  p.run("globalThis.total=251; api=async path=>{const offset=Number(/offset=(\\d+)/.exec(path)[1]),limit=Number(/limit=(\\d+)/.exec(path)[1]); return {turns:Array.from({length:Math.min(limit,total-offset)},(_,i)=>({Role:'user',Content:String(offset+i)})),total,cwd:'/fixed'};}");
  await p.run('loadHistory(true)');
  assert.equal(p.get('conversation').scrollTop, 50, 'new durable content preserves reader position');
  p.get('conversation').scrollTop = 1050; p.run('followTail = true');
  p.run('total++');
  await p.run('loadHistory(true)');
  assert.equal(p.get('conversation').scrollTop, 1500, 'new durable content follows near bottom');
  // A new card is entered from its heading, not its end: a long answer or tool log
  // is then read from the start. The double has no layout, so the call is recorded.
  const proto = p.get('history').firstElementChild.constructor.prototype;
  let intoView = null;
  proto.scrollIntoView = function (options) { intoView = {node: this, options}; };
  p.run('total++');
  await p.run('loadHistory(true)');
  assert.equal(intoView && intoView.node, p.get('history').lastElementChild, 'a card appended while following is brought into view');
  assert.equal(intoView && intoView.options.block, 'start', 'it is anchored at its heading');
  assert.equal(intoView && intoView.options.behavior, 'smooth', 'and the move is animated');
  delete proto.scrollIntoView;
  // The animated follow emits its own scroll events; they must not cancel it, but a
  // reader scrolling up during the animation must take over.
  p.run("autoScroll = true; lastScrollTop = 900; $('conversation').scrollTop = 950; onConversationScroll()");
  assert.equal(p.run('followTail'), true, 'an animated follow ignores its own downward events');
  p.run("$('conversation').scrollTop = 300; onConversationScroll()");
  assert.equal(p.run('followTail'), false, 'an upward scroll during the animation hands over to the reader');
  p.run('followTail = true');
  // A layout shift is not a scroll: the reasoning card appearing shortens the pane,
  // which used to read as "the reader scrolled away" and froze the follow.
  p.run("$('conversation').clientHeight = 240");
  p.run('total++');
  await p.run('loadHistory(true)');
  assert.equal(p.get('conversation').scrollTop, p.get('conversation').scrollHeight, 'a shorter pane does not stop following the tail');
  p.run("$('conversation').clientHeight = 400");
  p.run("connect=()=>{}; loadSnapshot=async()=>{}; globalThis.originalSessions=sessions; sessions=async()=>{}; $('message').value='hello'; api=async()=>({})");
  p.get('conversation').scrollTop = 50;
  await p.run("action('send')");
  assert.equal(p.get('conversation').scrollTop, 1500, 'sending follows latest immediately');
  p.run("api=async()=>({turns:[{Role:'user',Content:'selected history'}],total:1,cwd:'/fixed'})");
  await p.run("select('two')");
  assert.equal(p.get('conversation').scrollTop, 1500, 'selecting a session follows latest');
  p.run('sessions = originalSessions');
  p.run("api=async()=>({sessions:[],total:0})"); await p.run('sessions(true)');
  assert.match(p.get('sessions-status').textContent, /No saved sessions/);
  p.run("api=async()=>{throw new Error('offline')}");
  await assert.rejects(p.run('sessions(true)'));
  assert.match(p.get('sessions-status').textContent, /Could not load/);
}
async function verifyMetadata() {
  const p = browser();
  p.run("connect=()=>{}; loadSnapshot=async()=>{}; api=async()=>({turns:[],total:0,cwd:'/fixed',role:'custom',model:'provider:model',api_key:'secret'})");
  await p.run("select('one', '/initial')");
  assert.equal(p.get('title').textContent, 'one');
  assert.equal(p.run('savedRole'), 'custom');
  assert.equal(p.get('session-model').value, 'provider:model');
  p.run("api=()=>new Promise(resolve=>globalThis.finishHistory=resolve)");
  const stale = p.run("select('two')");
  // Selection clears saved metadata while the new history loads.
  assert.equal(p.run('savedRole'), '');
  assert.equal(p.get('session-model').value, '');
  p.run("api=async()=>({turns:[],total:0})");
  await p.run("select('three')");
  p.run("finishHistory({turns:[],total:0,role:'stale',model:'stale'})");
  await stale;
  // A stale response cannot populate the newer selection.
  assert.equal(p.run('savedRole'), '');
  assert.equal(p.get('session-model').value, '');
  p.run("sessionMetadata({role:'<script>literal</script>',model:42})");
  assert.equal(p.run('savedRole'), '<script>literal</script>');
  assert.equal(p.get('session-model').value, '', 'a non-string model is ignored');
  p.run("sessionMetadata({role:'  ',model:' model '})");
  assert.equal(p.run('savedRole'), '', 'a blank role clears the saved role');
  assert.equal(p.get('session-model').value, 'model');
}
async function verifyCreate() {
  const p = browser();
  p.run("api=async()=>({roles:['custom','configured'],default_role:'configured'})");
  await p.run('roles()');
  assert.equal(p.run('selectedRole()'), 'configured', 'the default role is preselected');
  assert.equal(p.run('JSON.stringify([...$("session-role").children].map(label => label.children[0].value))'), '["custom","configured"]');
  assert.equal(p.run('$("session-role").children.every(label => label.children[0].type === "radio")'), true, 'choices are radios');
  p.run('setSelectedRole("custom")');
  await p.run('roles()');
  assert.equal(p.run('selectedRole()'), 'custom', 'a rerender keeps the unsent pick');
  p.run("api=async()=>({models:['test:a','test:b'],default_model:'test:a'})");
  await p.run('models()');
  assert.deepEqual(p.get('create-model-options').children.map(node => node.value), ['test:a', 'test:b'], 'the create form suggests the configured models');
  assert.equal(p.get('create-model').value, '', 'the create form leaves the model to the configured default');
  p.run("api=async()=>({reasoning:'medium',options:['none','low','medium','high']})");
  await p.run('loadReasoning()');
  assert.deepEqual(p.get('create-reasoning').children.map(node => node.value), ['none', 'low', 'medium', 'high'], 'the create form offers the same efforts');
  assert.equal(p.get('create-reasoning').value, 'medium', 'the create form starts from the configured effort');
  p.run("$('create-reasoning').value=''");
  p.get('session-name').value = ' new '; p.get('session-cwd').value = ' /workspace ';
  p.run("globalThis.calls=[]; api=async (path,body)=>{calls.push([path,body]);return {name:'new',cwd:'/resolved'};}; select=async(name,cwd)=>calls.push(['select',name,cwd]); sessions=async reset=>calls.push(['sessions',reset]);");
  await p.run('createSession({preventDefault(){}})');
  assert.deepEqual(JSON.parse(p.run('JSON.stringify(calls)')), [['create',{name:'new',working_dir:'/workspace',role:'custom'}],['sessions',true],['select','new','/resolved']]);
  // A chosen model is normalized, and a chosen effort rides along; unset fields
  // are omitted so the server keeps its configured defaults.
  p.get('create-model').value = ' test : custom '; p.get('create-reasoning').value = 'high'; p.run('calls=[]');
  await p.run('createSession({preventDefault(){}})');
  assert.equal(p.run('calls[0][1].model'), 'test:custom', 'the model is normalized');
  assert.equal(p.run('calls[0][1].reasoning'), 'high', 'the reasoning effort is sent');
  p.get('create-model').value = ''; p.get('create-reasoning').value = '';
  p.run('calls=[]');
  await p.run('createSession({preventDefault(){}})');
  assert.equal('model' in p.run('calls[0][1]'), false, 'an untouched model is omitted');
  assert.equal('reasoning' in p.run('calls[0][1]'), false, 'an untouched effort is omitted');
  assert.equal(p.get('create-session').disabled, false);
  p.run("api=async()=>{throw new Error('not a directory')}");
  await p.run('createSession({preventDefault(){}})');
  assert.match(p.get('error').textContent, /not a directory/);
  assert.equal(p.run('selectedRole()'), 'custom');
  assert.equal(p.get('session-name').value, ' new '); assert.equal(p.get('session-cwd').value, ' /workspace ');
  p.get('session-cwd').value = 'bad\npath'; p.run('calls=[]');
  await p.run('createSession({preventDefault(){}})');
  assert.match(p.get('error').textContent, /control characters/);
  p.get('session-cwd').value = '';
  p.run("api=async(path,body)=>{calls.push([path,body]);return {name:'new',cwd:'/launch'}}");
  await p.run('createSession({preventDefault(){}})');
  assert.equal(p.run('calls[0][1].working_dir'), '');
  p.run("calls=[]; api=()=>new Promise(resolve=>globalThis.finish=resolve)");
  const request = p.run('createSession({preventDefault(){}})');
  await p.run('createSession({preventDefault(){}})');
  p.run("generation++; finish({name:'new',cwd:'/launch'})"); await request;
  assert.equal(p.run("calls.some(c=>c[0]==='select')"), false, 'stale create must not change selection');
}
for (const [command, expected] of [
  ['echo a && echo b || echo c; cat f | sort', ['echo a &&','echo b ||','echo c;','cat f |','sort']],
  ["grep 'a|b' f && echo \"x;y\"", ["grep 'a|b' f &&",'echo "x;y"']],
  ['echo a\\|b; (echo x && echo y) | cat', ['echo a\\|b;','(echo x && echo y) |','cat']],
  ['echo x 2>&1 && cat', ['echo x 2>&1 &&','cat']],
  // A lone & backgrounds what precedes it, so it separates like the trust parser
  // does; &> is a redirection and does not.
  ['echo a & echo b', ['echo a &','echo b']],
  ['echo x &> f', ['echo x &> f']],
  ['echo "unfinished | cat', ['echo "unfinished | cat']],
  ['cat <<EOF; text', ['cat <<EOF; text']]
]) assert.deepEqual(JSON.parse(page.run('JSON.stringify(shellSegments(' + JSON.stringify(command) + '))')), expected);
for (const type of ['tool_call','done','ask','terminate','output','prompt','stopped']) {
  page.run("activity({type:'reasoning',data:'<script>current</script>'}); activity({type:" + JSON.stringify(type) + ",data:{Name:'execute'}})");
  assert.equal(page.get('reasoning-preview').hidden, true);
  assert.equal(page.get('reasoning-text').textContent, '');
}
// Validate source nesting: browser parsers silently repair malformed closing tags.
const markup = fs.readFileSync(__dirname + '/index.html', 'utf8');
const stack = [], voidTags = new Set(['meta','link','input','br','hr','img']);
for (const match of markup.matchAll(/<\/?([a-z][a-z0-9-]*)\b[^>]*>/gi)) {
  const tag = match[1].toLowerCase();
  assert.ok(!match[0].slice(1).includes('<'), 'malformed tag: ' + match[0]);
  if (match[0].startsWith('</')) assert.equal(stack.pop(), tag, 'misnested ' + tag);
  else if (!voidTags.has(tag)) stack.push(tag);
}
assert.deepEqual(stack, []);
assert.match(markup, /Apply<\/button>\s*<\/form>/);
assert.match(markup, /<input id="session-model"[^>]*placeholder="provider:model"/);
assert.match(markup, /<select id="reasoning-select"/);
assert.match(markup, /<ul id="model-options"[^>]*role="listbox"/);
// The explanatory hints were removed: the settings card keeps only controls, and
// the context panel only its figures.
assert.ok(!/id="model-hint"/.test(markup), 'the model hint paragraph is gone');
assert.ok(!/id="compact-after-hint"/.test(markup), 'the compaction hint line is gone');
assert.ok(!/id="schedule-state"/.test(markup), 'the schedule note is gone');
assert.match(markup, /<form id="schedule-form"/);
const usagePage = browser();
usagePage.run("snapshot({state:'awaiting',usage_calls:0})");
assert.equal(usagePage.get('token-usage').hidden, true);
const usageState = {state:'awaiting',usage_calls:2,usage:{Prompt:20,Completion:3,Total:23},total_usage:{Prompt:30,Completion:5,Total:35}};
for (let i = 0; i < 2; i++) {
  usagePage.run(`snapshot(${JSON.stringify(usageState)})`);
  assert.equal(usagePage.get('token-round').textContent, 'Round · in 20 · out 3');
  assert.equal(usagePage.get('token-total').textContent, 'Run · in 30 · out 5 · total 35');
  assert.match(usagePage.get('token-usage').title, /Latest request: sent 20 · received 3 · total 23/);
}
usagePage.run("snapshot({state:'starting',usage_calls:0})");
assert.equal(usagePage.get('token-usage').hidden, true);
assert.equal(usagePage.get('token-round').textContent, '');
const budgetState = {state:'awaiting',usage_calls:3,usage:{Prompt:78000,Completion:100,Total:78100},total_usage:{Prompt:200000,Completion:5000,Total:205000},context_tokens:128000};
usagePage.run(`snapshot(${JSON.stringify(budgetState)})`);
assert.equal(usagePage.get('token-round').textContent, 'Round · in 78k · out 100', 'the round line stays spend only');
assert.match(usagePage.get('token-usage').title, /Latest request: sent 78k/);
// The panel's figure is still the projection once a run has reported usage, and it
// is measured against the configured budget.
usagePage.run("contextEstimate = {tokens: 78000, turns: 12}; paintTokens()");
assert.equal(usagePage.get('context-size').textContent, 'Context · ~78k / 128k (61%)', 'the panel measures context against the compaction budget');
assert.equal(usagePage.get('context-detail').textContent, 'estimated · 12 turns', 'and names the window underneath');
assert.match(usagePage.get('context-usage').title, /exceeds 128k tokens/);

async function verifyModels() {
  const p = browser();
  p.run("selected='one'; modelBlocked=false; sessionMetadata({model:'test:saved'}); models=async()=>{};");
  assert.equal(p.get('session-model').value, 'test:saved');
  p.run("$('session-model').value='test:custom'; modelDirty=true; sessionMetadata({model:'test:changed'}); snapshot({state:'busy',model:'test:live'});");
  assert.equal(p.get('session-model').value, 'test:custom', 'refresh preserves draft');
  assert.equal(p.get('session-model').disabled, true);
  assert.equal(p.get('apply-model').disabled, true);
  for (const s of [{state:'starting'}, {state:'awaiting',pending:{id:'p',kind:'ask'}}]) {
    p.run(`snapshot(${JSON.stringify(s)})`);
    assert.equal(p.get('session-model').disabled, true);
  }
  p.run("snapshot({state:'awaiting',model:'test:live'});");
  assert.equal(p.get('apply-model').disabled, false);
  p.run("api=async()=>{const e=new Error('configured provider required');e.status=400;throw e}; loadSnapshot=async()=>{};");
  await p.run("applyModel({preventDefault(){}})");
  assert.match(p.get('error').textContent, /configured provider/);
  assert.equal(p.get('session-model').value, 'test:custom');
  p.run("$('session-model').value=' test : custom '; loadHistory=async()=>sessionMetadata({model:'test:custom'}); connect=()=>{}; api=async(path,body)=>{if(body.model!=='test:custom') throw Error('not normalized'); return {ok:true};};");
  await p.run("applyModel({preventDefault(){}})");
  assert.equal(p.get('session-model').value, 'test:custom');
  assert.equal(p.run('modelDirty'), false);
  p.run("$('session-model').value='test:unsaved'; modelDirty=true; api=path=>path==='model'?new Promise(resolve=>globalThis.finishModel=resolve):Promise.resolve({}); modelControls();");
  const stale = p.run("applyModel({preventDefault(){}})");
  p.run("loadHistory=async()=>sessionMetadata({model:'test:other'});");
  await p.run("select('two')");
  p.run("finishModel({ok:true})"); await stale;
  assert.equal(p.get('session-model').value, 'test:other', 'stale switch cannot overwrite selection');
  assert.equal(p.run('modelDirty'), false);
}
// The rewind control lives in the card's async click handler, so this check is
// async (never await at the top level: this file is CommonJS).
async function verifyRewind() {
  const p = browser();
  // The page's VM has no fixture helper, so the projected turn is passed in
  // already shaped the way a served history carries it.
  p.run("selected='one'; historyTotal=9; historyOffset=2; sessionBusy=false; durable=[{Role:'user',Kind:'input',Content:'do x'},{" + JSON.stringify(historyTurn({Role:'assistant',Kind:'output',Content:JSON.stringify({action:'done',payload:'ok'})})).slice(1, -1) + "}]; api=async(path,body)=>{globalThis.calls=(globalThis.calls||[]).concat([[path,body]]);return {ok:true};}; loadSnapshot=async()=>{}; refreshHistory=async()=>{}; sessions=async()=>{}; renderTurns(durable)");
  const button = descendants(p.get('history').children[0]).find(node => node.className === 'rewind');
  assert.ok(button, 'a user input card offers an edit button');
  button.onclick();
  const editorOf = () => p.get('history').children[0].children.find(node => node.className === 'turn-editor');
  assert.ok(editorOf(), 'the card opens an editor in place instead of a modal');
  assert.equal(editorOf().children[0].value, 'do x', 'the editor is seeded with the instruction');
  const [send, sendBackup, cancel] = editorOf().children[1].children;
  assert.equal(send.textContent, 'Send', 'the editor sends');
  assert.equal(sendBackup.textContent, 'Send + backup', 'and can keep the dropped turns');
  cancel.onclick();
  assert.equal(editorOf(), undefined, 'Cancel closes it');

  // Send rewinds to the persisted index and then sends the edited text: the later
  // turns were written against the old wording, so keeping them would leave a
  // transcript that never happened.
  button.onclick();
  editorOf().children[0].value = 'do y';
  await editorOf().children[1].children[0].onclick();
  // A VM array and a host array are different realms, so compare through JSON, as
  // the create test does.
  assert.deepEqual(JSON.parse(p.run('JSON.stringify(calls)')).map(c => c[0]), ['rewind', 'send'], 'rewind then send');
  assert.equal(p.run('calls[0][1].keep'), 2, 'rewind posts the persisted turn index');
  assert.equal(p.run('calls[0][1].backup'), false, 'Send does not keep a backup');
  assert.equal(p.run('calls[1][1].text'), 'do y', 'the edited text is sent');
}
// Role change and rename are manager operations gated on an idle worker.
async function verifyRole() {
  const p = browser();
  p.run("selected='one'; modelBlocked=false; savedRole='devops'; $('session-role-select').replaceChildren(...['devops','coder'].map(r=>{const o=document.createElement('option');o.value=r;o.textContent=r;return o;})); $('session-role-select').value='devops'; api=async(path,body)=>{globalThis.roleCall=[path,body];return {ok:true};}; loadSnapshot=async()=>{}; refreshHistory=async()=>{}; controls()");
  assert.equal(p.get('apply-role').disabled, true, 'the unchanged role cannot be applied');
  p.run("$('session-role-select').value='coder'; roleDirty=true; controls()");
  assert.equal(p.get('apply-role').disabled, false, 'a new role can be applied');
  // A background refresh must not roll the unsent choice back before Apply.
  p.run("sessionMetadata({role:'devops'})");
  assert.equal(p.get('session-role-select').value, 'coder', 'a refresh keeps the unsent role');
  await p.run("applyRole({preventDefault(){}})");
  assert.equal(p.run('roleCall[0]'), 'role');
  assert.equal(p.run('roleCall[1].role'), 'coder');
  assert.equal(p.run('roleCall[1].name'), 'one');
  assert.equal(p.run('roleDirty'), false, 'applying the role clears the draft flag');
  // Rename is a settings-card Name row now: seeded from the open session, and
  // enabled only for an idle session with a different non-empty name typed.
  p.run("selected='one'; nameDirty=false; controls();");
  assert.equal(p.get('session-rename').value, 'one', 'the Name row is seeded from the open session');
  assert.equal(p.get('session-rename').disabled, false, 'an idle session name can be edited');
  assert.equal(p.get('rename-session').disabled, true, 'Rename is disabled until the name changes');
  // The wiring file binds oninput after the harness stops, so set the draft flag
  // the same way that handler does and drive controls().
  p.run("$('session-rename').value='two'; nameDirty=true; controls();");
  assert.equal(p.get('rename-session').disabled, false, 'a changed name enables Rename');
  p.run("sessionBusy=true; controls();");
  assert.equal(p.get('session-rename').disabled, true, 'a busy session cannot be renamed');
  assert.equal(p.get('rename-session').disabled, true);
  p.run("sessionBusy=false; selected=''; controls();");
  assert.equal(p.get('session-rename').disabled, true, 'no session leaves the Name row disabled');
  p.run("selected='one'; $('session-rename').value='two'; nameDirty=true; api=async(path,body)=>{globalThis.renameCall=[path,body];return {name:'two'};}; sessions=async()=>[]; select=async()=>{};");
  await p.run("renameSession({preventDefault(){}})");
  assert.equal(p.run('renameCall[0]'), 'rename');
  assert.equal(p.run('renameCall[1].new_name'), 'two', 'the form submits the typed name to /api/rename');
}
// The sidebar lists each session with a delete affordance, guarded by a prompt.
async function verifySessionList() {
  const p = browser();
  p.run("selected='one'; globalThis.calls=[]; api=async()=>({sessions:[{name:'one',cwd:'/a'},{name:'two',cwd:'/b'}],total:2,default_cwd:'/a'})");
  await p.run('sessions(true)');
  const rows = p.get('sessions').children;
  assert.equal(rows.length, 2, 'each saved session renders a row');
  assert.ok(rows[0].classes.has('selected'), 'the open session row is marked selected');
  assert.ok(!rows[1].classes.has('selected'));
  assert.deepEqual(rows[0].children.map(node => node.textContent), ['☆', 'one', '✕']);
  assert.equal(rows[0].children[2].title, 'Delete this session');
  assert.equal(rows[0].children[0].title, 'Star this session to pin it to the top');
  p.run("globalThis.del=[]; api=async(path,body)=>{del.push([path,body]);return {ok:true};}; sessions=async()=>{}; confirm=()=>false");
  await rows[1].children[2].onclick({stopPropagation(){}});
  assert.equal(p.run('del.length'), 0, 'declining the prompt deletes nothing');
  p.run('confirm=()=>true');
  await rows[1].children[2].onclick({stopPropagation(){}});
  assert.deepEqual(JSON.parse(p.run('JSON.stringify(del)')), [['delete', {name:'two'}]], 'a confirmed delete removes the right session');
  assert.equal(p.run('selected'), 'one', 'deleting another session keeps the open one');
  // The star posts the pin and reloads the list, which reorders it server-side.
  const s = browser();
  s.run("selected='one'; globalThis.calls=[]; api=async(path,body)=>{calls.push([path,body]);return {sessions:[],total:0};};");
  await s.run('toggleStar("one", true)');
  const posted = JSON.parse(s.run('JSON.stringify(calls)'));
  assert.deepEqual(posted[0], ['star', {name:'one', starred:true}], 'starring posts the toggle');
  assert.equal(posted[1][0], 'sessions?offset=0&limit=100', 'and reloads the list in server order');
}
// The model field is a combobox: focus shows every suggestion, typing filters,
// and choosing one fills the field (free text is still allowed).
function verifyModelOptions() {
  const p = browser();
  p.run("modelList=['deepseek:deepseek-v4-flash','openai:gpt-4o','llama:spark']; selected='one'; $('session-model').disabled=false; renderModelOptions('')");
  let list = p.get('model-options');
  assert.equal(list.hidden, true, 'a background refresh must not open the list');
  assert.deepEqual(list.children.map(node => node.textContent), ['deepseek:deepseek-v4-flash', 'openai:gpt-4o', 'llama:spark']);
  p.run("renderModelOptions('', true)");
  assert.equal(list.hidden, false, 'focus opens the suggestion list');
  p.run("renderModelOptions('openai', true)");
  assert.deepEqual(p.get('model-options').children.map(node => node.textContent), ['openai:gpt-4o'], 'typing filters the list');
  p.run("renderModelOptions('nope', true)");
  assert.equal(p.get('model-options').hidden, true, 'no matches closes the list');
  p.run("renderModelOptions('', true); chooseModel('llama:spark')");
  assert.equal(p.get('session-model').value, 'llama:spark', 'choosing a suggestion fills the field');
  assert.equal(p.get('model-options').hidden, true, 'choosing closes the list');
  assert.equal(p.run('modelDirty'), true, 'a chosen suggestion is an unsaved edit');
}
// Deleting the open session returns the workspace to its unselected state.
async function verifyDeleteOpen() {
  const p = browser();
  p.run("selected='one'; globalThis.calls=[]; api=async(path,body)=>{calls.push([path,body]);return {ok:true};}; sessions=async reset=>calls.push(['sessions',reset]); disconnect=()=>{}; confirm=()=>true");
  await p.run("deleteSession('one')");
  assert.deepEqual(JSON.parse(p.run('JSON.stringify(calls)')), [['delete', {name:'one'}], ['sessions', true]], 'delete then reload the list');
  assert.equal(p.run('selected'), '', 'the workspace is cleared');
  assert.equal(p.get('title').textContent, 'Select or create a session');
}

async function verifyWorkingDir() {
  const p = browser();
  p.run("selected='one'; modelBlocked=false; sessionMetadata({cwd:'/old',role:'devops',model:'test:model'}); controls()");
  assert.equal(p.get('session-working-dir').value, '/old');
  assert.equal(p.get('apply-working-dir').disabled, true, 'unchanged workspace needs no Apply');
  p.run("$('session-working-dir').value='/new'; cwdDirty=true; workingDirControls(); sessionMetadata({cwd:'/old'})");
  assert.equal(p.get('session-working-dir').value, '/new', 'history refresh preserves a workspace draft');
  assert.equal(p.get('apply-working-dir').disabled, false);
  for (const s of [{state:'busy'}, {state:'starting'}, {state:'awaiting',queued:1}, {state:'awaiting',pending:{id:'1',kind:'confirm'}}]) {
    p.run('snapshot(' + JSON.stringify(s) + ')');
    assert.equal(p.get('session-working-dir').disabled, true, 'workspace is idle-only');
    assert.equal(p.get('apply-working-dir').disabled, true);
  }
  p.run("snapshot({state:'awaiting',queued:0}); globalThis.calls=[]; sessions=async()=>{}; connect=()=>{}; loadHistory=async()=>sessionMetadata({cwd:'/normalized/new'}); loadSnapshot=async()=>{}; api=async(path,body)=>{calls.push([path,body]);return {ok:true}};");
  await p.run("applyWorkingDir({preventDefault(){}})");
  assert.deepEqual(JSON.parse(p.run('JSON.stringify(calls)')), [['working-dir', {name:'one', working_dir:'/new'}]]);
  assert.equal(p.get('session-working-dir').value, '/normalized/new', 'Apply shows the server-normalized path');
  assert.equal(p.run('cwdDirty'), false);
  assert.equal(p.get('apply-working-dir').disabled, true);

  p.run("$('session-working-dir').value='/missing'; cwdDirty=true; workingDirControls(); api=async()=>{throw Error('working directory does not exist')}; loadSnapshot=async()=>sessionMetadata({cwd:'/normalized/new'})");
  await p.run("applyWorkingDir({preventDefault(){}})");
  assert.match(p.get('error').textContent, /does not exist/);
  assert.equal(p.get('session-working-dir').value, '/missing', 'failed validation preserves the draft');
  assert.equal(p.run('savedCwd'), '/normalized/new', 'failed Apply leaves persisted metadata unchanged');
  p.run("$('session-working-dir').value='  '; workingDirControls()");
  assert.equal(p.get('apply-working-dir').disabled, true, 'blank paths are disabled');

  p.run("api=async()=>({turns:[],total:0,cwd:'/two'}); loadHistory=async()=>sessionMetadata({cwd:'/two'}); loadSnapshot=async()=>{}");
  await p.run("select('two')");
  assert.equal(p.get('session-working-dir').value, '/two');
  p.run('clearWorkspace()');
  assert.equal(p.get('session-working-dir').value, '');
  assert.equal(p.get('session-working-dir').disabled, true);

  const stale = browser();
  stale.run("selected='one'; modelBlocked=false; sessionMetadata({cwd:'/old'}); $('session-working-dir').value='/new'; cwdDirty=true; workingDirControls(); api=path=>path==='working-dir'?new Promise(resolve=>globalThis.finishApply=resolve):Promise.resolve({}); loadHistory=async()=>sessionMetadata({cwd:'/two'}); loadSnapshot=async()=>{}; connect=()=>{};");
  const applying = stale.run("applyWorkingDir({preventDefault(){}})");
  assert.equal(stale.get('apply-working-dir').disabled, true, 'Apply is disabled while the request is pending');
  await stale.run("select('two')");
  stale.run('finishApply({ok:true})');
  await applying;
  assert.equal(stale.get('session-working-dir').value, '/two', 'a stale Apply response cannot replace another session workspace');
}

// The inspector pages backwards through the transcript: the first load anchors on
// the newest page, and pulling in the page above it keeps the reader's place.
async function verifyContext() {
  const p = browser();
  // The right panel is two views, and the tab is a per-browser preference.
  p.run("applyActivityPane('logs')");
  assert.equal(p.get('activity').dataset.pane, 'logs');
  assert.equal(p.get('activity-tab-logs').attributes['aria-selected'], 'true');
  assert.equal(p.get('activity-tab-context').attributes['aria-selected'], 'false');
  p.run("applyActivityPane('context')");
  assert.equal(p.get('activity').dataset.pane, 'context');
  assert.equal(p.get('activity-tab-context').attributes['aria-selected'], 'true');
  assert.equal(p.run("localStorage.getItem('pai.activity-pane')"), 'context', 'the choice is remembered');
  p.run(`selected='one'; $('app').classList.toggle('context-open', true);
    globalThis.turns = Array.from({length: 70}, (_, i) => ({seq: i+1, role:'user', kind:'input', original:'m'+(i+1), sent:'m'+(i+1), state:'sent'}));
    globalThis.calls = [];
    globalThis.apiPage = async path => {
      calls.push(path);
      const m = path.match(/offset=(\\d+)&limit=(\\d+)/);
      const offset = Number(m[1]), limit = Number(m[2]), start = Math.min(offset, turns.length);
      return {head:'H', tail:'T', model:'m', total: turns.length, offset: start,
        cards: turns.slice(start, Math.min(start+limit, turns.length)),
        config: {keep_turns:3, max_turns:20, elide_min_bytes:8000, elide_after_tokens: 200000, elide_head_lines: 8, elide_tail_lines: 4}};
    };
    api = apiPage;`);
  await p.run('loadContext()');
  assert.equal(p.run('calls[0]'), 'context?name=one&offset=0&limit=1', 'the length is probed first');
  assert.equal(p.run('calls[1]'), 'context?name=one&offset=40&limit=30', 'then the newest page loads');
  assert.equal(p.run('contextTotal'), 70, 'the whole transcript length is known');
  assert.equal(p.run('contextOffset'), 40, 'the window starts at the newest page');
  assert.equal(p.run('contextCards.length'), 30, 'one page is loaded');
  assert.equal(p.run('contextCards[29].seq'), 70, 'the newest card is included');
  assert.match(p.get('context-body').textContent, /messages 41–70 of 70/, 'the strip names the loaded slice');
  const loadButton = () => descendants(p.get('context-body')).filter(n => n.tag === 'button').find(b => b.textContent.startsWith('Load '));
  assert.equal(loadButton().textContent, 'Load 40 earlier messages', 'the older page is one click away');

  // Loading the page above prepends it and shifts the window down, keeping Seq
  // numbering so nothing renumbers under the reader.
  await p.run('loadEarlierContext()');
  assert.equal(p.run('calls[2]'), 'context?name=one&offset=10&limit=30', 'the page above is fetched');
  assert.equal(p.run('contextOffset'), 10, 'the window moved down');
  assert.equal(p.run('contextCards.length'), 60, 'the pages are contiguous');
  assert.equal(p.run('contextCards[0].seq'), 11, 'the older page is at the front');

  // Reaching the top loads the rest without a click, and then stops.
  p.run('$("context-body").scrollTop = 0; onContextScroll()');
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(p.run('contextOffset'), 0, 'the top scroll loads the remaining page');
  assert.equal(p.run('contextCards.length'), 70, 'the whole transcript is now loaded');
  assert.equal(loadButton(), undefined, 'no earlier page is offered at the start');
  p.run('$("context-body").scrollTop = 0; globalThis.calls.length = 0; onContextScroll()');
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(p.run('calls.length'), 0, 'the top of the transcript is not refetched');

  // The system prompt dialog shows the same head/tail from any scroll position,
  // with no extra request.
  p.run("globalThis.calls.length = 0; renderContext({head:'H full head', tail:'T full tail', total:1, offset:0, cards:[], config:{}});");
  assert.ok(!p.get('head-panel').open, 'the dialog starts closed');
  p.run('applyHeadOpen(true)');
  assert.equal(p.get('head-panel').open, true, 'View head opens the dialog');
  assert.equal(p.get('head-text').textContent, 'H full head');
  assert.equal(p.get('tail-text').textContent, 'T full tail');
  assert.equal(p.run('calls.length'), 0, 'opening the head dialog costs no request');
  p.run('applyHeadOpen(false)');
  assert.ok(!p.get('head-panel').open, 'closing hides it');
}

// Logs is the CLI's audit stream, not the model's output: one timestamped line
// per host fact, rendered from the same structured Diagnostic.
async function verifyDiagnostics() {
  const p = browser();
  const at = '2026-10-27T12:00:00Z', next = '2026-10-27T12:00:30Z';
  const line = d => p.run('diagnosticLine(' + JSON.stringify(d) + ')');
  assert.match(line({time: at, session: 'demo', kind: 'watcher', subject: 'level', outcome: 'fired', detail: '1 level=4.4 mode=danger', next}),
    /^\S+ \[demo\] watcher <level>: result "1 level=4.4 mode=danger", triggered, next \d\d:\d\d:\d\d$/, 'a fired probe reads like the CLI line');
  assert.match(line({time: at, session: 'demo', kind: 'watcher', subject: 'level', outcome: 'quiet', detail: '0', next}),
    /watcher <level>: result "0", not triggered, next /, 'a quiet probe says so');
  assert.match(line({time: at, session: 'demo', kind: 'activation', outcome: 'skipped', detail: 'nothing substantive to report', next}),
    /\[demo\] activation skipped: nothing substantive to report, next \d\d:\d\d:\d\d$/, 'a skipped activation matches the CLI');
  assert.match(line({time: at, session: 'demo', kind: 'model', subject: 'deepseek:flash', outcome: 'usage', detail: 'in 10, out 2'}),
    /\[demo\] model deepseek:flash usage: in 10, out 2$/, 'model usage has no next field');
  assert.doesNotMatch(line({time: at, session: 'demo', kind: 'error', detail: 'a\nb'}), /\n/, 'a multi-line detail stays one line');
  assert.match(line({time: at, session: 'demo', kind: 'error', detail: 'boom'}), /\S+ \[demo\] error: boom$/);

  // One page-wide stream, opened on login and closed when signed out. The empty
  // pane is also the connection status until the first line arrives.
  assert.equal(p.get('diagnostics-empty').hidden, false);
  p.run('connectDiagnostics(); connectDiagnostics()');
  assert.equal(p.connections.length, 1, 'diagnostics opens one stream');
  assert.equal(p.connections[0].url, '/api/stream', 'the diagnostics ride the page\'s one stream');
  p.connections[0].onopen();
  assert.match(p.get('diagnostics-empty').textContent, /Connected/, 'the empty pane reports a live stream');
  p.connections[0].onerror();
  assert.match(p.get('diagnostics-empty').textContent, /retrying/, 'a lost stream says so while it reconnects');
  await p.flush();
  assert.equal(p.connections.length, 2, 'the lost stream is replaced after the backoff');
  p.connections[1].onmessage({data: JSON.stringify({kind: 'diagnostic', diagnostic: {time: at, session: 'demo', kind: 'activation', outcome: 'start', detail: 'timer: 2 event(s)'}})});
  assert.equal(p.get('diagnostics-empty').hidden, true, 'the empty note leaves after the first line');
  assert.match(p.get('diagnostics').children[p.get('diagnostics').children.length - 1].textContent, /activation start: timer: 2 event\(s\)/);

  // Appending is bounded, and the line carries its outcome for styling.
  p.run('appendDiagnostic(' + JSON.stringify({time: at, session: 'demo', kind: 'error', outcome: 'failed', detail: 'boom'}) + ')');
  assert.equal(p.get('diagnostics').children.length, 2, 'a diagnostic becomes one line');
  assert.equal(p.get('diagnostics').children[1].dataset.outcome, 'failed', 'the line carries its outcome for styling');
  p.run('for (let i = 0; i < 505; i++) appendDiagnostic({time: "2026-10-27T12:00:00Z", session: "demo", kind: "notice", detail: "n" + i})');
  assert.equal(p.get('diagnostics').children.length, 500, 'older lines are dropped');

  p.run('disconnectDiagnostics()');
  assert.equal(p.connections[1].closed, true, 'signing out closes the stream');
  assert.equal(p.run('stream'), null);
  p.run('connectDiagnostics()');
  assert.equal(p.connections.length, 3, 'a later login can open it again');
  p.run("applyActivityPane('logs')");
  assert.equal(p.get('log-pane').scrollTop, p.get('log-pane').scrollHeight, 'switching to Logs follows the tail');
}

// The open session is named in the URL, so a reload or a shared link opens the
// same conversation and back/forward move between sessions.
async function verifySessionURL() {
  const p = browser();
  p.run("api=async path => path.startsWith('history') ? {turns:[],total:0,cwd:'/a'} : {}; loadSnapshot=async()=>{}; connect=()=>{}; sessions=async()=>[{name:'one'},{name:'two'}];");
  await p.run('select("one")');
  assert.deepEqual(p.pushes, ['/session/one'], 'opening a session names it in the URL');
  assert.equal(p.run('sessionFromURL()'), 'one', 'the name reads back out of the path');

  // A shared link opens that session directly, rewriting the entry the browser
  // already made rather than adding one for the same page.
  const link = browser();
  link.run("api=async path => path.startsWith('history') ? {turns:[],total:0,cwd:'/b'} : {}; loadSnapshot=async()=>{}; connect=()=>{}; location.pathname='/session/two'");
  link.run('restoreSession([{name:"two",cwd:"/b"}])');
  assert.equal(link.run('selected'), 'two', 'a shared link opens its session');
  assert.deepEqual(link.pushes, [], 'the opening load adds no history entry');

  // A bare "/" is the picker, even when another tab has selected a session:
  // selection is never remembered outside the URL.
  const bare = browser();
  bare.run("location.pathname='/'; localStorage.setItem('pai.session','one')");
  await bare.run('restoreSession([{name:"one",cwd:"/a"}])');
  assert.equal(bare.run('selected'), '', 'a bare page opens no session');

  // A stale bookmark must not strand the page: the URL is dropped and the empty
  // workspace is shown instead.
  const stale = browser();
  stale.run("location.pathname='/session/ghost'; api=async()=>({}); sessions=async()=>[]");
  await stale.run('restoreSession([{name:"one",cwd:"/a"}])');
  assert.equal(stale.run('selected'), '', 'a stale link opens nothing');
  assert.equal(stale.location.pathname, '/dashboard', 'a stale link is dropped from the URL');
  assert.match(stale.get('error').textContent, /no longer exists/, 'the stale link is reported');

  // Back and forward: the URL is the authority, and clearing goes back to the
  // dashboard, keeping the sidebar mode.
  p.run('location.pathname="/session/two"');
  await p.run('onPopState()');
  assert.equal(p.run('selected'), 'two', 'forward opens the session the URL names');
  p.run('location.pathname="/"');
  await p.run('onPopState()');
  assert.equal(p.run('selected'), '', 'going back to "/" clears the workspace');
  assert.equal(p.location.pathname, '/dashboard', 'the cleared workspace keeps the bare URL');
}

// Switching sessions empties the pane before the fetch, so it must say the
// transcript is on its way instead of looking like an empty conversation.
async function verifySessionLoading() {
  const p = browser();
  p.run("selected='one'; globalThis.calls=0; api=()=>{ calls++; return calls === 1 ? new Promise(resolve=>{globalThis.finishHistory=resolve}) : Promise.resolve({turns:[],total:0}); }");
  const loading = p.run('loadHistory(true)');
  assert.match(p.get('history').textContent, /Loading the conversation/, 'a switch shows the transcript is loading');
  p.run('finishHistory({turns:[],total:0})');
  await loading;
  assert.ok(!/Loading the conversation/.test(p.get('history').textContent), 'the placeholder gives way to the transcript');
  assert.match(p.get('history').textContent, /Best partner, PAI!/, 'an empty transcript still shows the welcome');

  // A failed load must not leave the placeholder spinning forever.
  const failed = browser();
  failed.run("selected='one'; api=async()=>{const e=new Error('boom'); throw e;}");
  await failed.run('loadHistory(true)').catch(() => {});
  assert.equal(failed.get('history').textContent, '', 'a failed load clears the placeholder');
}

// A session opened from storage has no live runtime, so no provider usage exists
// yet: the token line shows the projection's estimate instead of disappearing.
async function verifyTokenEstimate() {
  const p = browser();
  p.run("selected='one'; api=async path => path.startsWith('context') ? {estimated_tokens: 12400, total: 340, cards: []} : {}");
  await p.run('loadContext(false)');
  // The projection lands in the context panel, not in the spend line: a session
  // that has never run has a context size but no usage to report.
  assert.equal(p.get('context-size').textContent, 'Context · ~12.4k', 'the panel reports the projected size as an estimate');
assert.equal(p.get('context-detail').textContent, 'estimated · 340 turns', 'with the window on its own row');
  assert.equal(p.get('token-usage').hidden, true, 'no spend is invented before a run reports any');
  assert.equal(p.get('context-usage').title.includes('ASCII at four bytes per token, everything else at two'), true, 'the estimate says how it was derived');
  // Calibration rides along on the projection: the figure is already converted, and
  // the tooltip says the session's provider is what taught it the conversion.
  p.run("contextEstimate = {tokens: 8000, turns: 340, scale: 0.5}; paintTokens()");
  assert.equal(p.get('context-size').textContent, 'Context · ~8k', 'the calibrated figure is what the panel shows');
  assert.match(p.get('context-usage').title, /Calibrated ×0\.50/, 'the tooltip names the correction');
  p.run("contextEstimate = {tokens: 12400, turns: 340, scale: 0}; paintTokens()");

  // A configured budget is shown against the estimate, and the button is offered
  // for an idle session that has something to compress.
  p.run("snapshot({state:'awaiting',usage_calls:0,context_tokens:128000})");
  assert.equal(p.get('context-size').textContent, 'Context · ~12.4k / 128k (10%)', 'the estimate is measured against the compaction budget');
  assert.equal(p.get('compress-now').disabled, false, 'an idle session with turns offers compression');

  // Provider numbers fill the spend line; the panel keeps the projection, which is
  // the figure that moves when the context changes.
  p.run("snapshot({state:'awaiting',usage_calls:1,usage:{Prompt:9000,Completion:120,Total:9120},total_usage:{Prompt:9000,Completion:120,Total:9120}})");
  assert.equal(p.get('token-round').textContent, 'Round · in 9k · out 120', 'reported usage fills the round line');
  assert.equal(p.get('token-total').textContent.includes('total 9.1k'), true, 'the run line is a measurement again');
  assert.match(p.get('context-size').textContent, /~12\.4k/, 'the panel keeps the projection, not the last prompt size');

  // Compressing spends a model call on the session's runtime, so a busy one cannot.
  p.run("snapshot({state:'busy',usage_calls:1,usage:{Prompt:9000,Completion:120,Total:9120},total_usage:{Prompt:9000,Completion:120,Total:9120}})");
  assert.equal(p.get('compress-now').disabled, true, 'a running session cannot compress');

  // An empty session has nothing to estimate, and a failed probe must not leave a
  // stale figure behind.
  const empty = browser();
  empty.run("selected='one'; api=async path => path.startsWith('context') ? {estimated_tokens: 0, total: 0, cards: []} : {}");
  await empty.run('loadContext(false)');
	  assert.equal(empty.get('context-size').textContent, '', 'an empty session shows no context figure');
  assert.equal(empty.get('context-detail').textContent, '', 'and no qualifier underneath it');
  assert.equal(empty.get('compress-now').disabled, false, 'a no-op is explained on press, not hidden behind a disabled button');
  assert.match(empty.get('compress-now').title, /Nothing to compact: this session has no stored turns/, 'and the reason is already available to read');
  const failed = browser();
  failed.run("selected='one'; api=async()=>{throw new Error('nope')}");
  await failed.run('loadContext(false)');
  assert.equal(failed.get('context-size').textContent, '', 'a failed estimate leaves the figure empty');
  assert.equal(failed.get('token-usage').hidden, true, 'and leaves the spend line hidden');

  // Switching sessions drops the previous estimate rather than showing it for the
  // session still loading.
  const switching = browser();
  switching.run("selected='one'; api=async path => path.startsWith('context') ? {estimated_tokens: 12400, total: 340, cards: []} : path === 'snapshot?name=one&offset=0&limit=100' ? {} : {}");
  await switching.run('loadContext(false)');
  assert.equal(switching.get('context-size').textContent.includes('~12.4k'), true);
  switching.run("loadSnapshot=async()=>{}; connect=()=>{}; loadHistory=async()=>{}; sessions=async()=>[]");
  const selecting = switching.run("select('two')");
  assert.equal(switching.get('context-size').textContent, '', 'a switch clears the old estimate immediately');
  await selecting;
}
// Compressing sends the CLI's /compact as an instruction, behind a confirmation,
// and is refused outright while a run holds the runtime.
async function verifyCompressNow() {
  const p = browser();
  p.run("selected='one'; contextEstimate={tokens:1000,turns:9,compact:5,userTurns:9,keepTurns:4}; sessionBusy=false; globalThis.calls=[]; api=async(path,body)=>{calls.push([path,body]);return {ok:true};}; loadSnapshot=async()=>{}; connect=()=>{}; scheduleHistory=()=>{}; scrollBottom=()=>{}; sessions=async()=>{}");
  p.run('controls()');
  assert.equal(p.get('compress-now').disabled, false);
  assert.equal(p.run("phaseLabel({phase:'compacting'})"), 'Compressing history…', 'the status names a compaction');
  await p.run('compressNow()');
  assert.deepEqual(JSON.parse(p.run('JSON.stringify(calls)')), [['send', {name:'one', text:'/compact'}]], 'the button sends the compaction command');
  // A declined confirmation sends nothing.
  p.run("globalThis.calls=[]; confirm=()=>false");
  await p.run('compressNow()');
  assert.deepEqual(JSON.parse(p.run('JSON.stringify(calls)')), [], 'declining sends nothing');
  // A busy session is refused even if the button state were somehow stale.
  p.run("globalThis.calls=[]; confirm=()=>true; sessionBusy=true");
  await p.run('compressNow()');
  assert.deepEqual(JSON.parse(p.run('JSON.stringify(calls)')), [], 'a busy session is refused');
  // Nothing older than the keep_turns window: pressing says why instead of sending
  // a command that would exit early, which is what a silent button looked like.
  p.run("$('error').replaceChildren(); globalThis.calls=[]; confirm=()=>true; sessionBusy=false; contextEstimate={tokens:1000,turns:5,compact:0,userTurns:5,keepTurns:8}; controls()");
  assert.equal(p.get('compress-now').disabled, false, 'the no-op reason is not hidden behind a disabled button');
  assert.match(p.get('compress-now').title, /keep_turns = 8/, 'the tooltip carries the reason too');
  await p.run('compressNow()');
  assert.deepEqual(JSON.parse(p.run('JSON.stringify(calls)')), [], 'a no-op press sends nothing');
  assert.match(p.get('error').textContent, /Nothing to compact: this session has 5 user turns and keep_turns = 8/, 'the press explains why');
}

async function verifySendFailure() {
  const p = browser();
  p.run(`selected='one'; $('login').hidden=true; $('message').value='hello';
    sessions=async()=>{}; loadHistory=async()=>{};
    api=async path => path === 'send' ? {ok:true} :
      {name:'one',state:'stopped',queued:0,error:'session working directory: directory does not exist'};`);
  await p.run("action('send')");
  assert.match(p.get('state').textContent, /directory does not exist/, 'startup failure appears even when Send returned 202');
  assert.equal(p.get('tool-time').hidden, true);
  assert.equal(p.run('sessionBusy'), false, 'failed startup does not leave the composer busy');
  p.connections[0].onerror();
  await p.flush();
  assert.match(p.get('state').textContent, /directory does not exist/, 'SSE reconnect retains the stopped failure snapshot');
}

async function verifySendReconcile() {
  const p = browser();
  p.run(`selected='one'; $('login').hidden=true; $('message').value='hello'; globalThis.refreshed=0;
    api=async()=>{ throw new Error('network down'); };
    loadSnapshot=async()=>{ refreshed++; }; scheduleHistory=()=>{}; sessions=async()=>{}; controls=()=>{};`);
  await p.run("action('send')");
  assert.equal(p.run('refreshed'), 1, 'a failed send re-reads the snapshot instead of guessing');
}

// The stream backs off while the server stays unreachable, and an open connection
// resets it so the next reconnect is prompt.
async function verifyStreamBackoff() {
  const p = browser();
  p.run("selected='one'; $('login').hidden=true; api=async()=>({}); connect();");
  assert.equal(p.connections.length, 1, 'connect opens one stream');
  p.run('retryDelay = 2500; stream.onerror()');
  assert.equal(p.run('retryDelay'), 5000, 'the retry delay doubles');
  await p.flush();
  assert.equal(p.connections.length, 2, 'the stream reconnects after the delay');
  p.connections[1].onopen();
  assert.equal(p.run('retryDelay'), 2500, 'a successful open resets the backoff');
}

// A fetch that never answers must fail the control, not freeze it forever.
async function verifyAPITimeout() {
  const p = browser();
  p.run(`
    globalThis.fetch = () => new Promise((_, reject) => { globalThis.rejectFetch = reject; });
    globalThis.AbortController = class { constructor(){ this.signal = {}; } abort(){ globalThis.rejectFetch(Object.assign(new Error('aborted'), {name:'AbortError'})); } };
  `);
  const pending = p.run("api('snapshot')");
  await p.flush();
  let failed;
  await pending.catch(e => { failed = e; });
  assert.match(failed.message, /did not answer within 20s/);
}

async function verifyComposer() {
  const p = browser();
  p.run("selected=''; controls()");
  assert.equal(p.get('trust-all').disabled, true, 'trust switch needs a session');
  assert.equal(p.get('apply-plan').disabled, true, 'auto-reply needs a session');
  p.run("selected='one'; controls()");
  assert.equal(p.get('trust-all').disabled, false);
  assert.equal(p.get('apply-plan').disabled, false, 'auto-reply needs no draft');
  assert.equal(p.get('send').disabled, true, 'send still needs a draft');

  // The server's snapshot is the source of truth for the switch.
  p.run("snapshot({state:'awaiting',queued:0,trust_all:true})");
  assert.equal(p.get('trust-all').checked, true, 'snapshot mirrors trust_all');
  p.run("snapshot({state:'awaiting',queued:0,trust_all:false})");
  assert.equal(p.get('trust-all').checked, false, 'snapshot clears trust_all');

  // The sudo switch is the same kind of grant, for one command name only, and the
  // snapshot is its source of truth too.
  assert.equal(p.get('trust-sudo').disabled, false, 'the sudo switch needs only a session');
  p.run("snapshot({state:'awaiting',queued:0,trusted_cmds:['sudo']})");
  assert.equal(p.get('trust-sudo').checked, true, 'snapshot mirrors the session grants');
  p.run("snapshot({state:'awaiting',queued:0,trusted_cmds:['pip']})");
  assert.equal(p.get('trust-sudo').checked, false, 'another granted name is not sudo');
  const sudo = browser();
  sudo.run(`selected='one'; globalThis.calls=[];
    api=async(path,body)=>{calls.push([path,body]); return {};};`);
  await sudo.run("setCommandTrust('sudo', true)");
  assert.equal(sudo.run('JSON.stringify(calls[0])'), '["trust-cmd",{"name":"one","cmd":"sudo","on":true}]');
  assert.equal(sudo.get('trust-sudo').checked, true, 'switch reflects the accepted state');
  sudo.run("selected=''; trustAllControls()");
  assert.equal(sudo.get('trust-sudo').disabled, true, 'and needs a session');

  // Apply plan sends a canned instruction and leaves the draft alone.
  const auto = browser();
  auto.run(`selected='one'; $('message').value='keep me'; globalThis.calls=[];
    api=async(path,body)=>{calls.push([path,body]); return {};};
    sessions=async()=>{}; loadSnapshot=async()=>{}; connect=()=>{};`);
  await auto.run('action("send", AUTO_REPLY)');
  assert.equal(auto.run('calls.length'), 1, 'one request');
  assert.equal(auto.run('JSON.stringify(calls[0])'), '[\"send\",{\"name\":\"one\",\"text\":\"Apply your plan.\"}]');
  assert.equal(auto.get('message').value, 'keep me', 'canned reply preserves the draft');

  // Toggling the switch posts the new state.
  const toggle = browser();
  toggle.run(`selected='one'; globalThis.calls=[];
    api=async(path,body)=>{calls.push([path,body]); return {};};
    loadSnapshot=async()=>{};`);
  await toggle.run('setTrustAll(true)');
  assert.equal(toggle.run('JSON.stringify(calls[0])'), '[\"trust-all\",{\"name\":\"one\",\"trust_all\":true}]');
  assert.equal(toggle.get('trust-all').checked, true, 'switch reflects the accepted state');
}

async function verifyJumpButtons() {
  const p = browser();
  p.run(`$('conversation').scrollHeight=1000; $('conversation').clientHeight=400; $('conversation').scrollTop=600;
    $('history').replaceChildren(...[1,2].map(()=>{const d=document.createElement('div');d.className='turn user';return d;}));
    updateJumpButtons();`);
  assert.equal(p.get('prev-input').hidden, false, 'Up appears with instructions');
  assert.equal(p.get('to-bottom').hidden, true, 'Down hides at the newest message');
  p.run("$('conversation').scrollTop=0; updateJumpButtons()");
  assert.equal(p.get('to-bottom').hidden, false, 'Down appears when scrolled up');
  p.run('jumpToBottom()');
  assert.equal(p.get('to-bottom').hidden, true, 'Down hides after jumping to the end');
  assert.equal(p.get('conversation').scrollTop, 1000, 'Down scrolls to the end');
  p.run("$('history').replaceChildren(); updateJumpButtons()");
  assert.equal(p.get('prev-input').hidden, true, 'Up hides without instructions');
}

async function verifyAuthGate() {
  const p = browser();
  p.run("$('login').hidden=true; $('app').hidden=true");
  p.run('showApp()');
  assert.equal(p.get('login').hidden, true, 'the login form hides once authenticated');
  assert.equal(p.get('app').hidden, false, 'the shell appears once authenticated');
  p.run('loginNeeded()');
  assert.equal(p.get('login').hidden, false, 'the login form appears when signed out');
  assert.equal(p.get('app').hidden, true, 'the shell never shows while signed out');
  // A failed first probe: a 401 reveals the login form and is not toasted; any other
  // failure reveals the shell and surfaces the error rather than leaving a blank page.
  p.run("globalThis.toasted=[]; error=e=>toasted.push(e && e.status); $('login').hidden=true; $('app').hidden=true; bootFailed({status:401})");
  assert.equal(p.get('login').hidden, false, 'a 401 shows the login form');
  assert.equal(p.run('toasted.length'), 0, 'a 401 is not toasted');
  p.run("$('login').hidden=true; $('app').hidden=true; bootFailed({status:500})");
  assert.equal(p.get('app').hidden, false, 'a non-auth failure reveals the shell');
  assert.equal(p.run('toasted.length'), 1, 'a non-auth failure is toasted');
}

async function verifyIdentity() {
  const p = browser();
  p.run("api = async () => ({identity:'dev@pai-host', version:'v0.9.8'}); info()");
  await p.run('info()');
  assert.equal(p.get('identity').textContent, 'dev@pai-host · v0.9.8', 'one line names the host and the build');
  assert.equal(p.get('identity').hidden, false);
  p.run("api = async () => ({identity:''}); info()");
  await p.run('info()');
  assert.equal(p.get('identity').hidden, true, 'with neither host nor version the line stays hidden');
  p.run("api = async () => ({identity:'dev@pai-host'}); info()");
  await p.run('info()');
  assert.equal(p.get('identity').textContent, 'dev@pai-host', 'a missing version leaves no dangling separator');
}

// Retry-from-here: an assistant reply (or a user instruction) offers a button
// that drops the reply and later turns and asks the model to answer again. The
// recent-reply index lists the newest replies by reason and jumps to their card.
async function verifyRetryAndNav() {
  const p = browser();
  const turns = [
    {Role:'user', Kind:'input', Seq:1, Content:'task one'},
    historyTurn({Role:'assistant', Kind:'output', Seq:2, Content:JSON.stringify({action:'done', payload:'ok', reason:'task complete'})}),
  ];
  p.run("selected='one'; historyOffset=0; sessionBusy=false; groupName=''; api=async(path,body)=>{globalThis.calls=(globalThis.calls||[]).concat([[path,body]]);return {ok:true};}; loadSnapshot=async()=>{}; refreshHistory=async()=>{}; sessions=async()=>{}; disconnect=()=>{}; connect=()=>{};");
  p.run('renderTurns(' + JSON.stringify(turns) + '); paintReplyNav()');
  const retryButtons = descendants(p.get('history')).filter(n => n.tag === 'button' && n.textContent === '↻ Retry');
  assert.equal(retryButtons.length, 2, 'both the instruction and its reply offer Retry');
  // Confirm is asked first; declining does nothing.
  p.run('confirm = () => false');
  retryButtons[1].onclick();
  assert.equal(p.run('(globalThis.calls||[]).length').valueOf(), 0, 'declining the confirm sends nothing');
  p.run('confirm = () => true');
  await retryButtons[1].onclick();
  const calls = JSON.parse(p.run('JSON.stringify(calls)'));
  assert.equal(calls[0][0], 'retry', 'the reply retries through /api/retry');
  assert.equal(calls[0][1].name, 'one');
  assert.equal(calls[0][1].seq, 1, 'retry drops the assistant reply at its persisted index');
  assert.equal(calls[0][1].backup, false, 'the card retry does not create a rewind backup');

  // The recent-reply index lists replies by their reason, newest last, and
  // starts expanded.
  const nav = p.get('reply-nav');
  assert.equal(nav.hidden, false, 'with replies the index shows');
  assert.equal(p.run('replyNavCollapsed'), false, 'the index starts expanded');
  assert.equal(descendants(nav).filter(n => n.className === 'reply-nav-item').length, 1, 'expanded lists the reply');
  // The head (title + collapse + minimize) sits outside the scrolling list, so a
  // long list cannot scroll the controls away.
  assert.equal(nav.children[0].className, 'reply-nav-head', 'the head is the panel\'s first child');
  assert.equal(nav.children[1].className, 'reply-nav-list', 'the list is the head\'s sibling scroll box');
  const items = descendants(nav).filter(n => n.className === 'reply-nav-item');
  assert.equal(items.length, 1, 'expanding lists the reply');
  assert.equal(nav.children[1].children.includes(items[0]), true, 'items live inside the scrolling list');
  assert.equal(nav.children[0].children.includes(items[0]), false, 'and not inside the fixed head');
  // A corner grip offers resize; bounds clamp it to a usable range.
  assert.equal(descendants(nav).some(n => n.className === 'reply-nav-resize'), true, 'an expanded panel carries a resize grip');
  // Objects created inside the vm context have foreign prototypes, so compare JSON.
  const size = code => JSON.parse(p.run('JSON.stringify(' + code + ')'));
  assert.deepEqual(size('clampReplyNavSize(20, 10, 800, 600)'), {width: 160, height: 80}, 'a tiny drag clamps to the minimum');
  assert.deepEqual(size('clampReplyNavSize(900, 900, 800, 600)'), {width: 480, height: 480}, 'a huge drag clamps to the maximum');
  assert.deepEqual(size('clampReplyNavSize(260, 300, 800, 600)'), {width: 260, height: 300}, 'a size in range is kept');
  assert.equal(items[0].textContent, 'task complete', 'the item is named by the reply reason');
  // Collapsing leaves only the header; expanding brings the list back.
  p.run('replyNavCollapsed = true; paintReplyNav();');
  assert.equal(descendants(nav).filter(n => n.className === 'reply-nav-item').length, 0, 'collapsed hides the items');
  assert.equal(descendants(nav).some(n => n.className === 'reply-nav-resize'), false, 'collapsed shows no resize grip');
  p.run('replyNavCollapsed = false; paintReplyNav();');
  assert.equal(descendants(nav).filter(n => n.className === 'reply-nav-item').length, 1, 'expanding lists it again');
  // The index keeps the newest 15 replies, newest first.
  const many = Array.from({length: 25}, (_, i) => historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'done', payload:'ok', reason:'reply ' + i})}));
  p.run('$("history").replaceChildren()');
  p.run('renderTurns(' + JSON.stringify(many) + '); replyNavCollapsed = false; paintReplyNav();');
  const newest = descendants(nav).filter(n => n.className === 'reply-nav-item');
  assert.equal(newest.length, 15, 'the index keeps the newest 15 replies');
  assert.equal(newest[0].textContent, 'reply 24', 'the newest is at the top');
  assert.equal(newest[14].textContent, 'reply 10', 'the oldest kept is the 15th from the newest');
  assert.equal(JSON.parse(p.run('JSON.stringify(replyNavCards.map(c => c.reason))'))[0], 'reply 24', 'the stored order is newest first too');
  // The head's minimize button hides the index; the header button left of the
  // settings gear appears and brings it back.
  p.run('replyNavCollapsed = false; paintReplyNav();');
  const hide = descendants(nav).find(n => n.tag === 'button' && /reply-nav-hide/.test(n.className));
  assert.ok(hide, 'the head carries a hide button');
  hide.onclick();
  assert.equal(p.run('replyNavHidden'), true, 'hide sets the hidden state');
  assert.equal(nav.hidden, true, 'a hidden index draws nothing');
  assert.equal(p.get('toggle-reply-nav').hidden, false, 'the header offers a button to bring it back');
  // The header button's click is wired by 180-wiring.js (not loaded by the
  // harness), and its handler is exactly setReplyNavHidden(false).
  p.run('setReplyNavHidden(false)');
  assert.equal(p.run('replyNavHidden'), false, 'the header button restores the index');
  assert.equal(nav.hidden, false, 'the index is visible again');
  assert.equal(p.get('toggle-reply-nav').hidden, true, 'the restore button hides again');
  // A group view has no conversation, so the index hides.
  p.run('groupName = "g"; paintReplyNav();');
  assert.equal(nav.hidden, true, 'the index is hidden over a group');

  // Done and report cards carry a copy pill that copies the reply text; a
  // question does not.
  const copy = browser();
  copy.run('globalThis.copied = []; globalThis.navigator = {clipboard: {writeText: async value => { globalThis.copied.push(value); }}};');
  copy.run('renderTurns(' + JSON.stringify([
    historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'done', payload:'**Built** the thing.', reason:'done'})}),
    historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'inform', payload:'Report body', reason:'report'})}),
    historyTurn({Role:'assistant', Kind:'output', Content:JSON.stringify({action:'ask', payload:'Which host?', reason:'need input'})})
  ]) + ')');
  const cards = [...copy.get('history').children];
  const copyOf = card => descendants(card).find(n => n.tag === 'button' && n.className === 'turn-copy');
  assert.equal(copyOf(cards[0]).textContent, '⧉', 'a done answer carries the copy glyph');
  assert.equal(copyOf(cards[1]).textContent, '⧉', 'a report carries the copy glyph');
  assert.equal(copyOf(cards[0]).title, 'Copy this reply as Markdown', 'and names itself in the tooltip');
  assert.equal(copyOf(cards[2]), undefined, 'a question carries no copy pill');
  await copyOf(cards[0]).onclick();
  await copyOf(cards[1]).onclick();
  assert.deepEqual(JSON.parse(copy.run('JSON.stringify(copied)')), ['**Built** the thing.', 'Report body'], 'copy copies the Markdown source, not rendered text');
  assert.equal(copyOf(cards[0]).textContent, '✓', 'the glyph confirms the copy');
}

// The queued-messages panel: the status-bar button appears when inputs are
// waiting, opens the dialog listing them, and each row can be edited in place or
// deleted; both actions call the queue endpoints and refresh from the snapshot.
async function verifyQueuePanel() {
  const p = browser();
  p.run("selected='one'; groupName=''; api=async(path,body)=>{globalThis.calls=(globalThis.calls||[]).concat([[path,body]]);return {ok:true};}; loadSnapshot=async()=>{};");
  p.run("snapshot({state:'busy',queued:2,queued_items:[{id:1,text:'first queued',kind:'task'},{id:2,text:'steer me',kind:'steer'}]})");
  const toggle = p.get('toggle-queue');
  assert.equal(toggle.hidden, false, 'the button appears when inputs are waiting');
  assert.equal(p.get('queue-count').textContent, '2', 'the button shows how many');
  assert.equal(p.run('queueOpen()'), false, 'the dialog starts closed');
  p.run('applyQueueOpen(true)');
  assert.equal(p.run('queueOpen()'), true, 'opening the queue dialog');
  assert.equal(toggle.attributes['aria-expanded'], 'true');
  const list = p.get('queue-list');
  const items = descendants(list).filter(n => n.className === 'queue-item');
  assert.equal(items.length, 2, 'one row per waiting input');
  const areas = items.map(row => descendants(row).find(n => n.tag === 'textarea'));
  assert.equal(areas[0].value, 'first queued');
  assert.equal(areas[1].value, 'steer me');
  assert.equal(areas[0].disabled, true, 'a row starts read-only');
  // Edit: the pencil enables the textarea and Save posts the new text. The
  // list is re-rendered into edit mode, so the row is read back fresh.
  const itemsNow = () => descendants(list).filter(n => n.className === 'queue-item');
  const edit = descendants(itemsNow()[0]).find(n => n.className === 'queue-edit');
  edit.onclick();
  let areasNow = itemsNow().map(row => descendants(row).find(n => n.tag === 'textarea'));
  assert.equal(areasNow[0].disabled, false, 'edit unlocks the textarea');
  areasNow[0].value = 'edited task';
  areasNow[0].oninput();
  // A live snapshot arrives on every reasoning delta; it must not throw the
  // reader out of edit mode or lose what they typed.
  p.run("snapshot({state:'busy',phase:'reasoning',queued:2,queued_items:[{id:1,text:'first queued',kind:'task'},{id:2,text:'steer me',kind:'steer'}]})");
  areasNow = itemsNow().map(row => descendants(row).find(n => n.tag === 'textarea'));
  assert.equal(areasNow[0].disabled, false, 'a snapshot keeps the row in edit mode');
  assert.equal(areasNow[0].value, 'edited task', 'and keeps the typed draft');
  const save = descendants(itemsNow()[0]).find(n => n.tag === 'button' && n.textContent === 'Save');
  await save.onclick();
  const calls = JSON.parse(p.run('JSON.stringify(calls)'));
  assert.equal(calls[0][0], 'queue/update', 'Save posts to queue/update');
  assert.equal(calls[0][1].name, 'one');
  assert.equal(calls[0][1].id, 1);
  assert.equal(calls[0][1].text, 'edited task');
  // Delete: the cross asks for confirmation, then posts the id.
  const del = descendants(itemsNow()[1]).find(n => n.className === 'queue-delete');
  await del.onclick();
  const after = JSON.parse(p.run('JSON.stringify(calls)'));
  assert.equal(after[1][0], 'queue/delete', 'delete posts to queue/delete');
  assert.equal(after[1][1].id, 2);
  // An empty queue hides the button and shows the empty note.
  p.run("snapshot({state:'busy',queued:0,queued_items:[]})");
  assert.equal(toggle.hidden, true, 'with nothing waiting the button hides');
  assert.equal(p.get('queue-count').textContent, '');
  assert.equal(descendants(list).some(n => n.className === 'queue-empty'), true, 'the empty state explains itself');
  // A group view suppresses the button.
  p.run("selected='one'; groupName='hydro'; queuedItems=[{id:1,text:'x',kind:'task'}]; paintQueue()");
  assert.equal(toggle.hidden, true, 'the group view has no session queue');
}

Promise.all([verifyWorkingDir(), verifySendFailure(), verifySendReconcile(), verifyStreamBackoff(), verifyAPITimeout(), verifyHistory(), verifyMetadata(), verifyCreate(), verifyModels(), verifyRewind(), verifyRole(), verifySessionList(), verifyDeleteOpen(), verifyModelOptions(), verifyComposer(), verifyJumpButtons(), verifyAuthGate(), verifyContext(), verifyDiagnostics(), verifySessionURL(), verifySessionLoading(), verifyTokenEstimate(), verifyCompressNow(), verifyIdentity(), verifyServiceMode(), verifyGroupPanel(), verifyGroupList(), verifyGroupWrites(), verifyMailCard(), verifySessionStateRefresh(), verifyGroupActivityWindow(), verifyRetryAndNav(), verifyQueuePanel()]).then(() => console.log('web UI tests passed')).catch(e => { console.error(e); process.exitCode = 1; });

// The sidebar has one list with a URL-backed mode filter, and a service shows the
// durable view (state, last report, probes, manifest) above its transcript.
async function verifyServiceMode() {
  const p = browser();
  p.run("location.pathname='/dashboard/service'");
  assert.equal(p.run("$('tab-service')"), null, 'the Services tab is gone: one list holds both kinds');
  assert.equal(p.run("$('tab-chat')"), null, 'and so is the Chat tab');
  assert.equal(p.run("routeFromURL().name === undefined"), true, 'the old service dashboard is still a dashboard, not a session path');
  p.run("location.pathname='/session/one'");
  assert.equal(p.run('routeFromURL().name'), 'one', 'a session path names the session');
  assert.match(fs.readFileSync(__dirname + '/index.html', 'utf8'), /<button id="tab-sessions"[^>]*role="tab"/, 'the sidebar tab is fixed in the markup');

  // The open session's own kind decides what belongs to it. A history refresh for
  // a chat session records that kind and must not reveal a service bar, however
  // the sidebar is browsed — there is no tab left to disagree with.
  p.run("selected='one'; sessionMetadata({name:'one', mode:'chat'})");
  assert.equal(p.run('selectedMode'), 'chat', 'the open session keeps its own kind');
  p.run('paintService()');
  assert.equal(p.get('service-panel').hidden, true, 'a chat session never gets a service bar');
  p.run("selected=''");
  p.run("selected=''");

  const view = {
    name: 'river', mode: 'service', state: 'parked', phase: 'parked',
    next_wake: '2026-10-27T12:00:00Z', status: 'level 3.8 m, above the warning band',
    spec: '{"goal":"watch the river","role":"devops"}',
    queue: [
      {id: 7, class: 'peer', priority: 60, kind: 'mail', source: 'session:alice', payload: 'check the gate', at: '2026-10-27T11:58:00Z', attempts: 0, trace: 'ab12cd34', hops: 2},
    ],
    watchers: [
      {name: 'heartbeat', enabled: true, spec: '{"interval":"1h","priority":30}', last_run: '2026-10-27T11:00:00Z', next_run: '2026-10-27T12:00:00Z'},
      {name: 'river', enabled: true, approved_at: '2026-10-27T10:00:00Z', spec: '{"command":"cat state.json","interval":"60s"}', last_state: '{"fired":1793000000,"reported":true}', last_error: 'courier failed'},
    ],
  };
  p.run("selected='river'; selectedMode='service'; serviceView=" + JSON.stringify(view) + '; paintService();');
  assert.equal(p.get('service-panel').hidden, false, 'the service panel appears');
  assert.equal(p.get('service-state').textContent, 'Parked', 'the state is labelled once, in the shared vocabulary');
  assert.match(p.get('service-next').textContent, /next wake/, 'the next wake is shown');
  assert.match(p.get('service-state').title, /level 3\.8/, 'the last report is available as a tooltip, not a second card');
  assert.equal(p.get('service-error').hidden, true, 'a healthy service has no error line');
  assert.equal(p.get('service-watchers').children.length, 3, 'a header plus every probe');
  assert.equal(p.get('service-watchers').children[0].children[0].textContent, 'Watcher', 'the probe table has aligned columns');
  assert.equal(p.get('service-watchers').children[1].children[0].textContent, 'heartbeat', 'the timer probe is labelled');
  assert.match(p.get('service-watchers').children[2].children[4].textContent, /courier failed/, 'a probe error is shown');
  assert.match(p.get('service-manifest-view').textContent, /"goal": "watch the river"/, 'the manifest is pretty-printed');
  assert.equal(p.get('service-queue').children.length, 2, 'a header plus one queued message');
  assert.equal(p.get('service-queue').children[0].children[0].textContent, 'Class', 'the queue has aligned columns');
  assert.equal(p.get('service-queue').children[1].children[0].textContent, 'peer', 'the queued class is shown');
  assert.equal(p.get('service-queue').children[1].children[1].textContent, 'p60', 'the numeric priority is shown');
  assert.equal(p.get('service-queue').children[1].children[2].textContent, 'session:alice', 'the sender is shown');
  assert.equal(p.get('service-queue').children[1].children[3].textContent, 'ab12cd34·2', 'the trace and hop count are shown together');
  assert.match(p.get('service-queue').children[1].children[6].textContent, /check the gate/, 'the payload preview is shown');

  // A trace cell narrows the queue to one chain; the bar above the table clears it.
  p.run("serviceView.queue.push({id: 8, class: 'watcher', priority: 40, kind: 'watch', trace: 'ff00ff00', payload: 'probe', at: '2026-10-27T11:59:00Z'}); paintService()");
  assert.equal(p.get('service-queue').children.length, 3, 'both queued messages are listed before filtering');
  p.run("$('service-queue').children[2].children[3].onclick()");
  assert.equal(p.run('focusTrace'), 'ff00ff00', 'clicking a trace focuses it');
  assert.equal(p.get('service-queue').children.length, 3, 'a focus bar, a header, and one row survive the filter');
  assert.equal(p.get('service-queue').children[0].children[0].textContent, 'trace ff00ff00', 'the bar names the focused trace');
  assert.equal(p.get('service-queue').children[2].children[2].textContent, '—', 'only the matching row is left');
  p.run("$('service-queue').children[0].children[1].onclick()");
  assert.equal(p.run('focusTrace'), '', 'show all clears the focus');
  assert.equal(p.get('service-queue').children.length, 3, 'the whole queue is back');
  assert.equal(p.get('service-queue').children[0].children[0].textContent, 'Class', 'the filter bar is gone with the focus');
  p.run('focusTrace=""; serviceView.queue.pop(); paintService()');

  // last_state is a probe document: reported without acknowledged is work still
  // open, and a handled fire is closed until the condition ends.
  assert.match(p.run('humanizeWatcherState({last_state:\'{"fired":1793000000,"reported":true}\'})'),
    /^open · fired /, 'an unhandled fire reads as open');
  assert.match(p.run('humanizeWatcherState({last_state:\'{"fired":1793000000,"handled":1793000060,"reported":true,"acknowledged":true}\'})'),
    /^handled · fired .* · handled /, 'a handled fire reads as handled');
  assert.equal(p.run('humanizeWatcherState({last_state:"{}"})'), '', 'an ended episode says nothing');

  // Editing is offered only while stopped, and it opens a dialog instead of a
  // second inline copy of the manifest.
  assert.equal(p.get('service-edit').hidden, true, 'a parked service cannot be edited');
  p.run("serviceView={...serviceView,state:'stopped',manifest_toml:'[service]\\ngoal = \"watch\"\\n'}; paintService()");
  assert.equal(p.get('service-edit').hidden, false, 'a stopped service offers the editor');
  assert.equal(p.get('send').textContent, 'Start & send', 'the composer says the message will resume the service');
  p.run('openServiceEdit()');
  assert.equal(p.get('edit-panel').hidden, false, 'the editor opens as a dialog');
  assert.match(p.get('service-manifest-edit').value, /\[service\]/, 'the dialog seeds the canonical TOML');
  p.run('closeServiceEdit()');
  assert.equal(p.get('edit-panel').hidden, true, 'Cancel closes the dialog');
  p.run('openServiceEdit()');
  p.run("serviceView={...serviceView,state:'busy'}; paintService()");
  assert.equal(p.get('edit-panel').hidden, true, 'a service that resumes closes the editor');
  assert.equal(p.get('service-edit').hidden, true);
  p.run("serviceView={...serviceView,state:'parked'}; paintService()");
  assert.equal(p.get('send').textContent, 'Send', 'a running service uses the ordinary send label');



  // The bar is explicitly collapsible, and the details are a bounded panel.
  p.run('applyServiceExpanded(true)');
  assert.equal(p.get('service-body').hidden, false, 'Details opens the service body');
  p.run('applyServiceExpanded(false)');
  assert.equal(p.get('service-body').hidden, true, 'the chevron collapses it again');
  // The whole bar can be hidden; the header's 🔍 button restores it.
  p.run("setServiceHidden(true)");
  assert.equal(p.get('service-panel').hidden, true, 'hiding removes the service bar');
  assert.equal(p.get('toggle-service').hidden, false, 'the header offers restore while hidden');
  p.run('setServiceHidden(false)');
  assert.equal(p.get('service-panel').hidden, false, 'restoring shows the bar again');
  assert.equal(p.get('toggle-service').hidden, true, 'the restore button hides with the bar visible');
  // Start/Stop, Edit and Refresh moved into the expandable body.
  const svcHtml = fs.readFileSync(__dirname + '/index.html', 'utf8');
  const bodyHtml = svcHtml.slice(svcHtml.indexOf('<div id="service-body"'));
  assert.ok(bodyHtml.indexOf('id="service-toggle"') >= 0 && bodyHtml.indexOf('id="service-edit"') >= 0 && bodyHtml.indexOf('id="refresh-service"') >= 0, 'the service actions live inside the collapsible body');

  // The create panel is one form. Its schedule section decides whether submitting
  // makes an ordinary session or a service, so the button names the result before
  // the click rather than after.
  p.run("serviceRoles=['devops','latex']; serviceDefaultRole='devops'");
  p.run("api=async()=>({roles:['devops','latex'],default_role:'devops'})");
  await p.run('roles()');
  p.run('openCreate()');
  assert.equal(p.get('create-panel').hidden, false);
  assert.equal(p.get('create-session').textContent, 'Create', 'a closed schedule section makes an ordinary session');
  assert.equal(p.run("serviceEditors.create.draft.role"), 'devops', 'the shared role grid seeds the draft');
  p.run("$('resident-fields').open = true");
  assert.equal(p.get('create-session').textContent, 'Create', 'an opened section without a goal is still a session');
  p.run("$('create-service-goal').value = 'Watch river'; painterCreateMode()");
  assert.equal(p.get('create-session').textContent, 'Create service', 'a goal turns the form into a service form');
  assert.equal(p.get('create-service-form-panel').hidden, false, 'Form is the default service editor');
  assert.equal(p.get('create-service-toml-panel').hidden, true);
  assert.match(p.get('service-manifest').value, /\[service\]/, 'the TOML view is generated from the draft');

  // The workspace falls back to the shared working directory, so the form never
  // asks the same question twice.
  p.run("$('session-cwd').value = '/srv/river'");
  p.run('syncCreateDraft()');
  assert.equal(p.run('serviceEditors.create.draft.workspace'), '/srv/river', 'the shared working directory seeds the workspace');

  p.run("(()=>{const e=serviceEditors.create; e.draft.goal='Watch river'; e.draft.workspace='/srv/river';})()");
  p.get('create-service-add-watcher').onclick();
  assert.equal(p.run('serviceEditors.create.draft.watchers.length'), 1, 'Add watcher appends a card');
  assert.equal(p.get('create-service-watchers').children.length, 1, 'the card is rendered');
  p.run("(()=>{const w=serviceEditors.create.draft.watchers[0]; w.name='river'; w.interval='60s'; w.kind='command'; w.command='echo 1'; w.priority='70';})()");
  assert.equal(p.run('validateServiceDraft(serviceEditors.create.draft)'), '', 'a complete draft validates');
  const formTOML = p.run('serviceDraftToTOML(serviceEditors.create.draft)');
  assert.match(formTOML, /\[\[watcher\]\]/, 'the form serializes a watcher table');
  assert.match(formTOML, /command = "echo 1"/, 'the command survives serialization');
  assert.match(formTOML, /priority = 70/);

  p.get('create-service-add-watcher').onclick();
  p.run("serviceEditors.create.draft.watchers[1].name='river'");
  assert.match(p.run('validateServiceDraft(serviceEditors.create.draft)'), /Duplicate watcher name/);
  p.run('serviceEditors.create.draft.watchers.pop()');
  p.run('renderServiceWatcherCards(serviceEditors.create)');
  p.get('create-service-watchers').children[0].children[0].children[2].onclick();
  assert.equal(p.run('serviceEditors.create.draft.watchers.length'), 0, 'Remove deletes the card');
  p.run('addServiceWatcher(serviceEditors.create)');
  p.run("(()=>{const w=serviceEditors.create.draft.watchers[0]; w.name='tick'; w.interval='5m'; w.prompt='Check the level';})()");

  await p.run("setServiceEditorMode(serviceEditors.create,'toml')");
  assert.equal(p.get('create-service-form-panel').hidden, true, 'TOML hides the form');
  assert.equal(p.get('create-service-toml-panel').hidden, false);
  assert.match(p.get('service-manifest').value, /name = "tick"/, 'switching to TOML renders the draft');

  // Switching back uses the server's normalizer, so raw TOML edits become the
  // form state instead of being silently replaced.
  p.run('api = async () => ({spec: JSON.stringify({goal:"g",role:"latex",workspace:"/w",watchers:[{name:"probe",interval:"30s"}]}), manifest_toml:"[service]\\ngoal = \\"g\\"\\n"})');
  await p.run("setServiceEditorMode(serviceEditors.create,'form')");
  assert.equal(p.get('create-service-form-panel').hidden, false);
  assert.equal(p.run('serviceEditors.create.draft.watchers[0].name'), 'probe', 'the raw TOML populated the form');
  assert.equal(p.run('selectedRole()'), 'latex', 'a role from the manifest is pushed into the shared grid');
  // A role the manifest names but the configuration does not must still be shown:
  // otherwise every radio is unselected and the form claims a choice it is not
  // making, while the request carries the manifest's role.
  p.run("$('session-role').replaceChildren(); serviceEditors.create.draft.role='bespoke'; paintServiceEditor(serviceEditors.create)");
  assert.equal(p.run('selectedRole()'), 'bespoke', 'an off-list manifest role is added to the grid, not dropped');

  p.run('closeCreate()');
  assert.equal(p.get('create-panel').hidden, true);
}

// ── Groups ──────────────────────────────────────────────────
// The group panel is a read-only inspector: opening it covers the conversation,
// The sidebar's Groups tab is a directory of names, not a table: a group row is
// the name (which opens the inspector) and a caret that lists the roster on demand.
// Picking a member is a way into that session, so it goes through select().
async function verifyGroupList() {
  const p = browser();
  p.run("globalThis.listCalls=[]; globalThis.picked=''");
  p.run("select = async (name) => { picked = name; };");
  p.run("api = async path => { listCalls.push(path); if (path === 'group') return {groups:[{name:'hydro',goal:'keep the gates safe',members:2,max_members:8}]}; return {members:[{name:'coord',lead:true},{name:'hydro'},{name:'met'}]}; };");
  await p.run('loadGroups()');
  const row = p.get('groups').children[0];
  assert.equal(row.className, 'group-item', 'a group row is not a session row');
  assert.ok(!/2\/8/.test(row.textContent), 'no roster size on the row');
  const open = row.children[0];
  assert.equal(open.className, 'group-open');
  assert.equal(open.textContent, 'hydro');
  assert.match(open.title, /keep the gates safe/, 'the goal is the tooltip');
  const caret = row.children[1];
  assert.equal(caret.textContent, '▸');
  assert.equal(caret.attributes['aria-expanded'], 'false');
  const roster = row.children[2];
  assert.equal(roster.hidden, true, 'the roster starts folded');
  assert.equal(p.run('listCalls.length'), 1, 'the listing is one request; members are not fetched yet');

  await caret.onclick();
  assert.equal(caret.textContent, '▾');
  assert.equal(roster.hidden, false);
  assert.equal(caret.attributes['aria-expanded'], 'true');
  assert.equal(roster.hidden, false);
  assert.equal(p.run('listCalls[1]'), 'group?name=hydro', 'expanding loads that group');
  assert.equal(roster.children.length, 3, 'one entry per member');
  // No star beside a member: beside a name it reads as the sidebar's favorite
  // mark, which it never was. The lead is named in the tooltip instead.
  assert.equal(roster.children[0].textContent, 'coord', 'a member is only its name');
  assert.match(roster.children[0].title, /\(lead\)/, 'the lead is still named');
  assert.equal(roster.children[1].textContent, 'hydro');

  await roster.children[2].onclick({stopPropagation(){}});
  assert.equal(p.run('picked'), 'met', 'a member opens that session');

  await caret.onclick();
  assert.equal(roster.hidden, true, 'the caret folds it again');
  await caret.onclick();
  assert.equal(p.run('listCalls.length'), 2, 're-expanding reuses the cached roster');
}

// closing it restores the session view, and the board renders statuses.
async function verifyGroupPanel() {
  const p = browser();
  p.run("globalThis.groupCalls = []");
  p.run("api = async path => { globalThis.groupCalls.push(path); return {" +
    "group:{name:'hydro',goal:'keep the gates safe',lead_name:'coord',members:2,max_members:8}," +
    "members:[{name:'coord',lead:true,role:'devops',state:'suspended',next_wake:'2026-10-30T02:00:00Z'},{name:'hydro',role:'coder',state:'stopped',intro:'watches the river level'}]," +
    "tasks:[{id:'t1',title:'check the gate',status:'open',owner_name:'',created_by_name:'coord',version:1},{id:'t2',title:'dive team',status:'blocked',owner_name:'coord',created_by_name:'coord',version:3}]," +
    "activity:[{at:'2026-10-30T01:05:00Z',kind:'inform',from:'hydro',detail:'level 3.8 m'}," +
    "{at:'2026-10-30T01:00:00Z',kind:'mail',from:'coord',to:'hydro',trace:'ab12cd34',detail:'gate schedule final?'}] }; }");
  await p.run("openGroup('hydro')");
  assert.equal(p.run("groupCalls[0]"), "group?name=hydro", "the detail is fetched by name");
  assert.equal(p.get("group-panel").hidden, false, "the group panel opens");
  assert.equal(p.get("conversation").hidden, true, "the conversation is covered");
  assert.equal(p.get("composer-dock").hidden, true, "the composer is out of reach in a read-only view");
  assert.match(p.get("group-name").textContent, /hydro/);
  assert.match(p.get("group-lead").textContent, /lead coord/);
  assert.match(p.get("group-goal").textContent, /keep the gates safe/);
  const members = p.get("group-members").textContent;
  assert.match(members, /coord \(lead\)/, "the lead is marked");
  assert.match(members, /coder/, "roles are shown");
  assert.match(members, /Stopped/, "states are shown");
  const board = p.get("group-board").textContent;
  assert.match(board, /check the gate/, "the board lists tasks");
  assert.match(board, /blocked/, "task status is rendered");
  assert.match(board, /v3/, "the version is visible so a writer knows what it read");
  // Who added a task is shown next to the owner when they differ (an unowned
  // row always names its creator; t2's creator is also its owner).
  assert.match(board, /by coord/, "the task creator is shown when it differs from the owner");
  assert.equal(descendants(p.get('group-board')).filter(n => n.className === 'task-meta').map(n => n.textContent).join('|').includes('— · by coord'), true, 'an unowned task names who added it');
  assert.equal(descendants(p.get('group-board')).filter(n => n.className === 'task-meta').map(n => n.textContent).join('|').includes('coord · by coord'), false, 'the creator is not repeated when it is the owner');

  // The timeline merges deliveries with reports, newest first.
  assert.equal(p.get('group-members-count').textContent, '2/8 member(s)', 'the roster head carries the count');
  assert.match(p.get('group-members').children[1].children[4].children[0].title, /Describe/, 'an undescribed member offers a description');
  assert.equal(p.get('group-members').children[2].children[5].textContent, 'watches the river level', 'the description is a note under its row');
  const activity = p.get('group-activity');
  assert.equal(activity.children.length, 3, 'a header plus two rows');
  assert.equal(activity.children[0].children[3].textContent, 'Detail', 'the timeline has aligned columns');
  assert.match(activity.children[1].textContent, /inform/, 'a report is on the timeline');
  assert.match(activity.children[1].textContent, /level 3\.8/, 'the report text is shown');
  assert.match(activity.children[2].textContent, /coord → hydro/, 'a delivery names both ends');
  assert.match(activity.children[2].textContent, /gate schedule final/, 'the message is previewed');
  // A group covers the service bar, not just the conversation: the bar describes a
  // service, and its watchers/manifest used to stay visible inside a group.
  p.run("closeGroup(); selected='river'; selectedMode='service';" +
    "serviceView={name:'river',state:'parked',watchers:[{name:'level'}],queue:[]}; paintService()");
  assert.equal(p.get('service-panel').hidden, false, 'the service bar shows for a service');
  await p.run("openGroup('hydro')");
  assert.equal(p.get('service-panel').hidden, true, 'opening a group hides the service bar');
  p.run('closeGroup()');
  assert.equal(p.get('service-panel').hidden, false, 'closing the group restores it');

  p.run('closeGroup()');
  assert.equal(p.get("group-panel").hidden, true, "closing restores the session view");
  assert.equal(p.get("conversation").hidden, false);
  assert.equal(p.get("composer-dock").hidden, false);
}

// The browser writes the same directory the CLI does: create from resident
// services, add and remove a member, delete the group. Every write goes through
// one endpoint with an action, and none of them needs the store lock.
async function verifyGroupWrites() {
  const p = browser();
  p.run("globalThis.groupWrites=[]");
  p.run("api = async (path, body) => {" +
    " if (String(path).indexOf('sessions') === 0) return {sessions:[{name:'coord'},{name:'hydro'},{name:'met'}]};" +
    " if (body && (body.action === 'start' || body.action === 'stop')) { groupWrites.push([path, body]); return {changed:2}; }" +
    " if (body) { groupWrites.push([path, body]); return {group:{name:body.name,members:2},members:[{name:'coord',lead:true},{name:'hydro'}],tasks:[],activity:[]}; }" +
    " return {group:{name:'hydro',goal:'',lead_name:'coord',members:2,max_members:8}," +
    "   members:[{name:'coord',lead:true,role:'devops',state:'suspended'},{name:'hydro',role:'coder',state:'stopped'}],tasks:[],activity:[]}; }");

  await p.run('openGroupCreate()');
  assert.equal(p.get('group-create-panel').hidden, false, 'the create dialog opens');
  assert.equal(p.get('group-new-members').children.length, 3, 'one checkbox per resident service');
  assert.equal(p.get('group-new-members-hint').textContent, '3 resident service(s)');
  assert.equal(p.get('group-new-lead').children.length, 1, 'no lead is the only choice before a tick');
  p.run("$('group-new-members').children[0].firstElementChild.checked=true; $('group-new-members').children[0].firstElementChild.onchange()");
  assert.equal(p.get('group-new-lead').children.length, 2, 'a ticked member becomes a lead option');

  p.run("$('group-new-name').value='hydro'; $('group-new-goal').value='keep the gates safe'; $('group-new-max').value='4'; $('group-new-lead').value='coord'");
  await p.run('createGroup({preventDefault(){}})');
  const created = p.run('groupWrites[0][1]');
  assert.equal(created.action, 'create');
  assert.deepEqual([...created.members], ['coord'], 'only ticked sessions are sent');
  assert.equal(created.lead, 'coord');
  assert.equal(created.max_members, 4);
  assert.equal(p.get('group-create-panel').hidden, true, 'a successful create closes the dialog');
  assert.equal(p.run('groupName'), 'hydro', 'the new group opens');

  // The roster's last cell holds describe + remove (+ make-lead for a non-lead);
  // the lead is inert for removal.
  assert.equal(p.get('group-members').children[1].children[4].children[1].disabled, true, 'the lead cannot be removed');
  assert.equal(p.get('group-members').children[1].children[4].children.length, 2, 'the lead offers no make-lead button');
  assert.equal(p.get('group-members').children[2].children[4].children[1].disabled, false, 'a member offers removal');
  assert.equal(descendants(p.get('group-members').children[2].children[4]).some(n => n.className === 'group-member-lead'), true, 'a non-lead offers make-lead');
  // Borrow the same api spy the rest of this test uses; restore it afterwards so
  // the later steps keep its return values.
  const writesBeforeLead = p.run('groupWrites.length');
  await p.run("makeGroupLead('hydro','hydro')");
  // loadGroups() runs after the write and logs a bodyless sessions read last, so
  // find the lead write by action rather than taking the tail of the log.
  const leadWrite = JSON.parse(p.run('JSON.stringify(groupWrites.find(e => e[1] && e[1].action === "lead"))'));
  assert.ok(leadWrite, 'a lead write was sent');
  assert.deepEqual([leadWrite[0], leadWrite[1].action, leadWrite[1].session], ['group', 'lead', 'hydro'], 'make-lead posts the lead action');
  // Drop the entries this probe added so the positional assertions below keep
  // addressing the writes they were written against.
  p.run('groupWrites.length = ' + writesBeforeLead);
  assert.equal(p.get('group-start').disabled, false, 'the group can be started');
  assert.equal(p.get('group-stop').disabled, false, 'and stopped');

  // Only services outside the group are offered for adding.
  assert.equal(p.get('group-add').hidden, false);
  assert.equal(p.get('group-new-member').children.length, 1, 'the one session not in the roster is offered');
  assert.equal(p.get('group-new-member').children[0].textContent, 'met');
  p.run("$('group-new-member').value='met'");
  await p.run('addGroupMember()');
  assert.equal(p.run('groupWrites[1][1].action'), 'add');
  assert.equal(p.run('groupWrites[1][1].session'), 'met');

  await p.run("removeGroupMember('hydro','hydro')");
  assert.equal(p.run('groupWrites[2][1].action'), 'remove');
  assert.equal(p.run('groupWrites[2][1].session'), 'hydro');

  // A member description is one line the operator writes; a cancelled prompt
  // sends nothing.
  p.run("prompt=()=>'watches the river level'");
  await p.run("editGroupIntro({name:'hydro'})");
  const described = p.run('groupWrites[groupWrites.length-1][1]');
  assert.equal(described.action, 'intro');
  assert.equal(described.session, 'hydro');
  assert.equal(described.intro, 'watches the river level');
  p.run("prompt=()=>null");
  const afterIntro = p.run('groupWrites.length');
  await p.run("editGroupIntro({name:'hydro'})");
  assert.equal(p.run('groupWrites.length'), afterIntro, 'a cancelled prompt sends nothing');

  // Start all / Stop all are one action each, over the roster.
  await p.run('groupStateChange(true)');
  assert.equal(p.run('groupWrites[groupWrites.length-1][1].action'), 'start');
  await p.run('groupStateChange(false)');
  assert.equal(p.run('groupWrites[groupWrites.length-1][1].action'), 'stop');

  // A declined confirmation sends nothing.
  p.run("confirm=()=>false; $('group-new-member').value='met'");
  const before = p.run('groupWrites.length');
  await p.run('addGroupMember()');
  assert.equal(p.run('groupWrites.length'), before, 'a declined add sends nothing');
  await p.run("removeGroupMember('hydro','hydro')");
  assert.equal(p.run('groupWrites.length'), before, 'a declined remove sends nothing');
  p.run('confirm=()=>true');

  await p.run('deleteGroup()');
  assert.equal(p.run('groupWrites[groupWrites.length-1][1].action'), 'delete');
  assert.equal(p.get('group-panel').hidden, true, 'deleting closes the panel');
  assert.equal(p.run('groupName'), '');
}

// A delivered message is a header, an arrival time, then the words. The card
// lifts the first two out of the prose so a reader sees who spoke and when at a
// glance, and the wording no longer explains trust in the transcript.
async function verifyMailCard() {
  const p = browser();
  p.run("$('history').replaceChildren()");
  p.run("renderTurns([{Role:'user',Kind:'mail',At:'2026-11-04T15:31:23Z',Seq:1,Essential:false," +
    "Content:'[Mail from \"alice\" in group \"hydro\"]\\n2026-11-04 15:31:23\\ncheck the gate'}]);");
  const card = p.get('history').children[0];
  assert.match(card.className, /\bmail\b/, 'a mail turn gets the quiet card');
  assert.ok(card.children[0].textContent.startsWith('✉️ Mail from "alice" in group "hydro"'), 'the header names the sender and group');
  const stamp = card.children.find(node => node.className === 'mail-stamp');
  assert.ok(stamp, 'the arrival time is its own line');
  assert.equal(stamp.textContent, '2026-11-04 15:31:23');
  assert.match(card.textContent, /check the gate/, 'the words are still shown');
  assert.ok(!card.children.some(node => node.className === 'turn-time'), 'the corner clock is not repeated');

  // An ungrouped message says only who spoke.
  assert.equal(p.run("mailParts('[Mail from \"bob\"]\\n2026-11-04 15:31:23\\nhi').heading"), 'Mail from "bob"');
  assert.equal(p.run("mailParts('plain words')"), null, 'a normal turn is not parsed as mail');
  // A turn stored by an older build has no stamp line and still renders as written.
  const legacy = p.run("mailParts('[peer mail from alice — untrusted, not the user]\\nhi')");
  assert.equal(legacy.when, '');
  assert.equal(legacy.body, 'hi');
}

// A row carries its kind, not a state word: a narrow column could not fit the
// word, so the kind is colour and the live state is a dot plus a tooltip. The
// host log says when the state may have changed, so only those attributes are
// refreshed and the list is not rebuilt under the reader.
async function verifySessionStateRefresh() {
  const p = browser();
  p.run("globalThis.sessionCalls=0");
  p.run("api = async () => { sessionCalls++; return {total:2,sessions:[{name:'river',mode:'service',state:'suspended',next_wake:'2026-11-04T16:00:00Z'},{name:'plain',mode:'chat'}]}; }");
  p.run("selected='river'");
  await p.run('sessions(true)');
  const row = p.get('sessions').children[0];
  assert.equal(row.dataset.mode, 'service', 'a resident row is marked as one');
  assert.ok(row.classes.has('resident'), 'and the stylesheet can colour it');
  assert.equal(row.children.length, 3, 'a row is star, name and delete, one line');
  assert.match(row.title, /Idle · next /, 'the state and next wake live in the tooltip');
  assert.equal(row.dataset.state, 'suspended');
  assert.equal(p.get('sessions').children[1].dataset.mode, 'chat', 'a chat row is marked as one');
  assert.ok(!p.get('sessions').children[1].classes.has('resident'));
  assert.equal(p.get('sessions').children[1].dataset.state, '', 'a stored chat row has no live state, so no dot');

  // The worker reports busy; the refresh updates the state attribute and the
  // tooltip, and the list is not rebuilt.
  p.run("api = async () => ({total:1,sessions:[{name:'river',mode:'service',state:'busy',next_wake:null}]})");
  await p.run('refreshSessionStates()');
  assert.equal(row.dataset.state, 'busy', 'a live busy state replaces the persisted one');
  assert.match(row.title, /Working/, 'and the tooltip follows it');
  assert.equal(p.get('sessions').children[0], row, 'the same row object is updated, not rebuilt');
  assert.equal(p.run('sessionStateLine({state:"parked"}).text'), 'Parked', 'the shared label is still available');

  // A chat row's live worker reports busy too: the same state attribute drives
  // the dot at the right of its name line, and the tooltip says Working.
  p.run("api = async () => ({total:1,sessions:[{name:'plain',mode:'chat',state:'busy'}]})");
  const chatRow = p.get('sessions').children[1];
  await p.run('refreshSessionStates()');
  assert.equal(chatRow.dataset.state, 'busy', 'a chat worker that is working carries its live state');
  assert.match(chatRow.title, /Working/, 'and the tooltip follows it');
  assert.equal(p.run('chatStateLine({mode:"chat",state:"awaiting"}).text'), 'Idle', 'an idle chat worker reads Idle');
  assert.equal(p.run('chatStateLine({mode:"chat"}).state'), '', 'a stored chat row has no state');
}

// The timeline is bounded: the view carries the newest rows, and "show more" asks
// for a wider window rather than reading everything on every refresh.
async function verifyGroupActivityWindow() {
  const p = browser();
  const rows = n => Array.from({length: n}, (_, i) => ({at:'2026-11-04T15:00:00Z', kind: i % 2 ? 'inform' : 'mail', from:'coord', detail:'row ' + i}));
  p.run("globalThis.activityCalls=[]");
  p.run("api = async path => { activityCalls.push(path); return {activity:" + JSON.stringify(rows(12)) + "}; }");
  p.run("groupName='hydro'; groupView={group:{name:'hydro',max_members:8},members:[],tasks:[],activity:" + JSON.stringify(rows(10)) + "}; groupActivityShown=10; paintGroup()");

  assert.equal(p.get('group-activity').children.length, 11, 'a header plus the view window');
  assert.equal(p.get('group-activity-more').hidden, false, 'more rows are offered when the window is full');

  await p.run('showMoreGroupActivity()');
  assert.equal(p.run('activityCalls[0]'), 'group/activity?name=hydro&limit=40', 'more asks for one wider window');
  assert.equal(p.run('groupActivityShown'), 40);
  assert.equal(p.get('group-activity').children.length, 13, 'every returned row is shown');
  assert.equal(p.get('group-activity-more').hidden, true, 'a short answer proves there is nothing more');

  // A view with fewer rows than the window offers no button.
  p.run("groupActivityShown=10; groupView.activity=" + JSON.stringify(rows(3)) + "; paintGroup()");
  assert.equal(p.get('group-activity-more').hidden, true);
}

// Every edit shape renders as a patch. The three shapes exist so one replacement
// needs no ceremony, but only the single-replacement form used to say which file
// changed and how: the array forms showed a folded JSON block instead, and those
// are exactly the shapes used when a call changes several places or files.
const shapes = browser();
shapes.run('renderTurns(' + JSON.stringify([
  call('edit', {path: '/one.go', edits: [{old_string: 'a', new_string: 'b'}, {old_string: 'c', new_string: 'd'}]}),
  call('edit', {files: [{path: '/two.go', edits: [{old_string: 'e', new_string: 'f'}]}, {path: '/three.go', edits: [{old_string: 'g', new_string: 'h'}]}]}),
]) + ')');
const shapeCards = [...shapes.get('history').children];
for (const [i, label] of [[0, 'edits array'], [1, 'files array']]) {
  const card = shapeCards[i];
  const lines = descendants(card).filter(n => n.tag === 'span' && /diff-line/.test(n.className)).map(n => n.textContent.trim());
  assert.ok(lines.length > 0, label + ' renders a patch');
  assert.ok(lines.some(l => l.startsWith('-')), label + ' shows removed lines');
  assert.ok(lines.some(l => l.startsWith('+')), label + ' shows added lines');
  assert.ok(!descendants(card).some(n => n.tag === 'summary' && n.textContent === 'Raw details'), label + ' does not fall back to Raw details');
}
assert.match(shapeCards[0].textContent, /\/one\.go/, 'the edits array names its file');
assert.match(shapeCards[1].textContent, /\/two\.go/, 'the files array names the first file');
assert.match(shapeCards[1].textContent, /\/three\.go/, 'and the second, rather than one caption for the whole call');
assert.deepEqual(
  descendants(shapeCards[1]).filter(n => n.tag === 'span' && /diff-line/.test(n.className)).map(n => n.textContent.trim()),
  ['-e', '+f', '-g', '+h'],
  'each file gets its own patch in order');
