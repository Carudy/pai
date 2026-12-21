// 160-groups — the group inspector
// ── Groups ─────────────────────────────────────────────────
// A group is a read-only inspector, not a session: it covers the conversation
// while it is open and changes no URL state, so a reload returns to the selected
// session. Its state lives with the other module state at the top of the file.
// The list itself shares the sidebar's tab row with sessions.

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
    // The row is a name and a caret. No roster size: a count in a narrow column
    // says nothing a reader can act on, and the members are one click away.
    const row = text('div', '', 'group-item');
    row.dataset.name = g.name;
    row.classList.toggle('selected', g.name === groupName);
    const open = text('button', g.name, 'group-open');
    open.type = 'button';
    open.title = g.goal ? g.name + ' — ' + g.goal : g.name + ' (open the group)';
    open.onclick = () => { openGroup(g.name).catch(error); };
    const caret = text('button', '▸', 'group-roster-toggle');
    caret.type = 'button';
    caret.setAttribute('aria-expanded', 'false');
    caret.setAttribute('aria-label', 'List the members of ' + g.name);
    caret.title = 'List the members of ' + g.name;
    const roster = text('div', '', 'group-roster');
    roster.hidden = true;
    caret.onclick = () => toggleGroupRoster(g.name, row, roster, caret).catch(error);
    row.append(open, caret, roster);
    nav.append(row);
  }
  $('groups-status').textContent = groups.length ? '' : 'No groups yet. Use ＋ above to make one from your resident services.';
  $('groups-status').hidden = groups.length > 0;
}

// The roster is loaded on demand: the list stays one request however many groups
// there are, and expanding is the reader saying which members they want to see.
// A member is a way into that session's conversation, so it is a button like the
// name — the caret only lists, it never opens the inspector.
const groupRosters = new Map(); // name -> member names, filled on first expand
// Roster membership changes under the cache when a member is added or removed or
// the group is deleted; the next expand reads the group again.
function forgetGroupRoster(name) { if (name) groupRosters.delete(name); else groupRosters.clear(); }
async function toggleGroupRoster(name, row, roster, caret) {
  const expanded = roster.hidden === false;
  if (expanded) {
    caret.setAttribute('aria-expanded', 'false');
    caret.textContent = '▸';
    roster.hidden = true;
    return;
  }
  caret.setAttribute('aria-expanded', 'true');
  caret.textContent = '▾';
  roster.hidden = false;
  let members = groupRosters.get(name);
  if (!members) {
    roster.replaceChildren(text('p', 'Loading members…', 'group-roster-note'));
    let view;
    try { view = await api('group?name=' + encodeURIComponent(name)); }
    catch (e) {
      roster.replaceChildren(text('p', e.message || 'Could not load members', 'group-roster-note'));
      return;
    }
    members = (view.members || []).map(m => ({name: m.name, lead: !!m.lead}));
    groupRosters.set(name, members);
  }
  roster.replaceChildren();
  if (!members.length) {
    roster.append(text('p', 'No members.', 'group-roster-note'));
    return;
  }
  for (const m of members) {
    // A member is only its name here: a star beside it read as the sidebar's
    // favorite mark, which it never was. The lead is still named in the tooltip.
    const button = text('button', m.name, 'group-roster-member');
    button.type = 'button';
    button.title = m.lead ? m.name + ' (lead) — open this session' : 'Open ' + m.name;
    button.onclick = event => { event.stopPropagation(); select(m.name).catch(error); };
    roster.append(button);
  }
}

async function openGroup(name) {
  groupName = name;
  groupError = '';
  groupActivityShown = groupActivityDefault;
  const request = ++groupRequest;
  $('group-panel').hidden = false;
  $('conversation').hidden = true;
  $('reply-nav').hidden = true;
  applyQueueOpen(false); queuedItems = []; paintQueue();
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
  paintReplyNav();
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
    // Row actions in one cell: describe what the member does here, remove it, and
    // (for a non-lead) hand it the escalation address. The lead is the group's
    // escalation address, so the store refuses to remove it; say so on the
    // control instead of letting the click fail.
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
    // A member that is not the lead can take over the escalation address without
    // deleting the group (which would drop its board). Appended after remove so
    // the existing actions keep their positions.
    if (!m.lead) {
      const lead = text('button', '★', 'group-member-lead');
      lead.type = 'button';
      lead.title = 'Make ' + m.name + ' the lead of this group';
      lead.onclick = () => makeGroupLead(groupName, m.name).catch(error);
      actions.append(lead);
    }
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
    // Show who added the task when that is not the owner (an unowned row always
    // names its creator; a claimed one only when someone else added it).
    const by = t.created_by_name && t.created_by_name !== t.owner_name ? ' · by ' + t.created_by_name : '';
    row.append(text('span', (t.owner_name || '—') + by, 'task-meta'));
    row.append(text('span', 'v' + t.version, 'task-meta'));
    box.append(row);
  }
}
