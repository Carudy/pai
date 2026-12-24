// 65-queue — the queued-messages panel: the instructions and steering messages
// waiting to be delivered to the open session, each editable in place or
// deletable before the worker gets to it. A channel could not list its waiting
// rows; the runner keeps them as a slice and the snapshot carries them here.
let queuedItems = [];
// Editing state lives outside the DOM: a snapshot arrives on every live event
// (each reasoning delta is one), and rebuilding the list would throw away the
// textarea the reader is typing in. queueEditing names the row being edited,
// queueDraft holds what was typed, and queuePainted is the last rendered
// signature so an unchanged list is never rebuilt at all.
let queueEditing = null, queueDraft = '', queuePainted = '';

function queueOpen() { const d = $('queue-panel'); return !!d && d.open === true; }
function resetQueueEdit() { queueEditing = null; queueDraft = ''; queuePainted = ''; }

function queueSignature() {
  return queuedItems.map(item => item.id + ':' + item.kind + ':' + (item.id === queueEditing ? '\u0000' : item.text)).join('|') + '#' + queueEditing;
}

function paintQueue() {
  const show = $('toggle-queue');
  if (show) {
    show.hidden = !(queuedItems.length > 0 && !!selected && !groupName);
    $('queue-count').textContent = queuedItems.length ? String(queuedItems.length) : '';
    show.title = queuedItems.length
      ? 'Show queued messages (' + queuedItems.length + ')'
      : 'Show queued messages';
  }
  const dialog = $('queue-panel');
  if (!dialog) return;
  const list = $('queue-list');
  if (!list) return;
  if (!queuedItems.length) {
    queueEditing = null; queueDraft = ''; queuePainted = '';
    list.replaceChildren(text('p', 'Nothing queued. Messages you send while PAI is working appear here.', 'queue-empty'));
    return;
  }
  // A row being edited must still exist; once the worker delivers it the edit
  // ends with it.
  if (queueEditing !== null && !queuedItems.some(item => item.id === queueEditing)) {
    queueEditing = null; queueDraft = '';
  }
  const signature = queueSignature();
  if (queuePainted === signature && list.children.length === queuedItems.length) return;
  queuePainted = signature;
  list.replaceChildren();
  for (const item of queuedItems) {
    const box = text('div', '', 'queue-item');
    const head = text('div', '', 'queue-item-head');
    head.append(text('span', item.kind === 'steer' ? 'steer' : 'queued'));
    const actions = text('div', '', 'queue-item-actions');
    const edit = text('button', '✎', 'queue-edit');
    edit.type = 'button';
    edit.title = 'Edit this message';
    edit.setAttribute('aria-label', 'Edit queued message');
    const del = text('button', '✕', 'queue-delete');
    del.type = 'button';
    del.title = 'Delete this message';
    del.setAttribute('aria-label', 'Delete queued message');
    actions.append(edit, del);
    head.append(actions);
    const editing = queueEditing === item.id;
    const area = text('textarea', '');
    area.value = editing ? queueDraft : item.text;
    area.rows = 2;
    area.setAttribute('aria-label', 'Queued message text');
    area.disabled = !editing;
    if (editing) area.oninput = () => { queueDraft = area.value; };
    const saveRow = text('div', '', 'queue-item-actions');
    const save = text('button', 'Save', 'primary');
    save.type = 'button';
    save.hidden = !editing;
    const cancel = text('button', 'Cancel');
    cancel.type = 'button';
    cancel.hidden = !editing;
    saveRow.append(save, cancel);
    edit.hidden = editing;
    del.hidden = editing;
    edit.onclick = () => {
      queueEditing = item.id;
      queueDraft = item.text;
      queuePainted = '';
      paintQueue();
    };
    cancel.onclick = () => {
      queueEditing = null;
      queueDraft = '';
      queuePainted = '';
      paintQueue();
    };
    save.onclick = async () => {
      const value = area.value;
      if (!value.trim()) { error(new Error('message is empty')); return; }
      try {
        await api('queue/update', {name: selected, id: item.id, text: value});
        item.text = value;
        queueEditing = null;
        queueDraft = '';
        queuePainted = '';
        toast('Queued message updated');
        await loadSnapshot();
      } catch (e) { error(e); }
    };
    del.onclick = async () => {
      if (!confirm('Delete this queued message?')) return;
      try {
        await api('queue/delete', {name: selected, id: item.id});
        if (queueEditing === item.id) { queueEditing = null; queueDraft = ''; }
        queuePainted = '';
        toast('Queued message deleted');
        await loadSnapshot();
      } catch (e) { error(e); }
    };
    box.append(head, area, saveRow);
    if (editing) area.focus();
    list.append(box);
  }
}

function wireQueueDialog() {
  const dialog = $('queue-panel');
  if (!dialog) return;
  dialog.onclose = () => $('toggle-queue').setAttribute('aria-expanded', 'false');
  dialog.onclick = event => { if (event.target === dialog) applyQueueOpen(false); };
}
function applyQueueOpen(open) {
  const dialog = $('queue-panel');
  const toggle = $('toggle-queue');
  const want = !!open;
  if (!want) resetQueueEdit();
  if (want && dialog.showModal) { if (dialog.open !== true) dialog.showModal(); }
  else if (!want && dialog.close) { if (dialog.open === true) dialog.close(); }
  if (toggle) toggle.setAttribute('aria-expanded', String(want));
}
wireQueueDialog();
