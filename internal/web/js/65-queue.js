// 65-queue — the queued-messages panel: the instructions and steering messages
// waiting to be delivered to the open session, each editable in place or
// deletable before the worker gets to it. A channel could not list its waiting
// rows; the runner keeps them as a slice and the snapshot carries them here.
let queuedItems = [];

function queueOpen() { const d = $('queue-panel'); return !!d && d.open === true; }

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
    list.replaceChildren(text('p', 'Nothing queued. Messages you send while PAI is working appear here.', 'queue-empty'));
    return;
  }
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
    const area = text('textarea', '');
    area.value = item.text;
    area.rows = 2;
    area.setAttribute('aria-label', 'Queued message text');
    area.disabled = true;
    const saveRow = text('div', '', 'queue-item-actions');
    const save = text('button', 'Save', 'primary');
    save.type = 'button';
    save.hidden = true;
    const cancel = text('button', 'Cancel');
    cancel.type = 'button';
    cancel.hidden = true;
    saveRow.append(save, cancel);
    const begin = () => {
      area.disabled = false;
      edit.hidden = true;
      del.hidden = true;
      save.hidden = false;
      cancel.hidden = false;
      area.focus();
    };
    const end = () => {
      area.value = item.text;
      area.disabled = true;
      edit.hidden = false;
      del.hidden = false;
      save.hidden = true;
      cancel.hidden = true;
    };
    edit.onclick = begin;
    cancel.onclick = end;
    save.onclick = async () => {
      const value = area.value;
      if (!value.trim()) { error(new Error('message is empty')); return; }
      try {
        await api('queue/update', {name: selected, id: item.id, text: value});
        item.text = value;
        end();
        toast('Queued message updated');
        await loadSnapshot();
      } catch (e) { error(e); }
    };
    del.onclick = async () => {
      if (!confirm('Delete this queued message?')) return;
      try {
        await api('queue/delete', {name: selected, id: item.id});
        toast('Queued message deleted');
        await loadSnapshot();
      } catch (e) { error(e); }
    };
    box.append(head, area, saveRow);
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
  if (want && dialog.showModal) { if (dialog.open !== true) dialog.showModal(); }
  else if (!want && dialog.close) { if (dialog.open === true) dialog.close(); }
  if (toggle) toggle.setAttribute('aria-expanded', String(want));
}
wireQueueDialog();
