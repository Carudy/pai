// 160-groups — the group inspector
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
