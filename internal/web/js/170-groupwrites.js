// 170-groupwrites — group and board writes
// ── Group writes ────────────────────────────────────────────
// The browser writes the same directory `pai group` does. A write is applied to a
// member's prompt at its next wake (the host re-prepares a worker whose
// membership changed), so none of this needs the store lock or a restart.
let groupBusy = false;
let groupServices = [];

// Group members must be resident, because the roster is delivered to a wake. The
// sidebar shows one list, but the store still records the kind, so asking for the
// resident ones is still one query parameter; the server enforces the same rule.
async function loadGroupServices() {
  try {
    const page = await api('sessions?offset=0&limit=100&mode=service');
    groupServices = (page.sessions || []).map(m => m.name);
  } catch (_) { groupServices = []; }
  return groupServices;
}

async function openGroupCreate() {
  $('group-create-panel').hidden = false;
  $('group-new-name').focus();
  const services = await loadGroupServices();
  paintGroupCreateMembers(services);
  paintGroupCreateLeads([]);
}

function closeGroupCreate() { $('group-create-panel').hidden = true; }

// The picker is rebuilt from the service list each time the dialog opens, so a
// session created a minute ago is already selectable.
function paintGroupCreateMembers(services) {
  const box = $('group-new-members');
  box.replaceChildren();
  $('group-new-members-hint').textContent = services.length ? services.length + ' resident service(s)' : '';
  if (!services.length) {
    box.append(text('p', 'No resident services on this host yet. A group is made of services, so create one first.', 'muted'));
    return;
  }
  for (const name of services) {
    const label = text('label', '', 'check');
    const input = document.createElement('input');
    input.type = 'checkbox';
    input.value = name;
    // The lead must also be a member, so the lead choices follow the ticks.
    input.onchange = () => paintGroupCreateLeads(groupCreateMembers());
    label.append(input, text('span', name));
    box.append(label);
  }
}

function groupCreateMembers() {
  const names = [];
  for (const label of $('group-new-members').children) {
    const input = label.firstElementChild;
    if (input && input.type === 'checkbox' && input.checked) names.push(input.value);
  }
  return names;
}

function paintGroupCreateLeads(members) {
  const select = $('group-new-lead');
  const previous = select.value;
  select.replaceChildren();
  const none = text('option', 'No lead');
  none.value = '';
  select.append(none);
  for (const name of members) {
    const option = text('option', name);
    option.value = name;
    select.append(option);
  }
  select.value = members.includes(previous) ? previous : '';
}

async function createGroup(e) {
  e.preventDefault();
  if (groupBusy) return;
  const name = $('group-new-name').value.trim();
  const members = groupCreateMembers();
  if (!name) { error(new Error('Enter a group name')); return; }
  if (!members.length) { error(new Error('Pick at least one member')); return; }
  const body = {action:'create', name, goal:$('group-new-goal').value.trim(), lead:$('group-new-lead').value, members};
  const max = parseInt($('group-new-max').value, 10);
  if (max > 0) body.max_members = max;
  groupBusy = true;
  $('create-group').disabled = true;
  try {
    await api('group', body);
    closeGroupCreate();
    await loadGroups().catch(() => {});
    await openGroup(name);
    toast('created group ' + name);
  } catch (err) { error(err); }
  finally { groupBusy = false; $('create-group').disabled = false; groupControls(); }
}

async function showMoreGroupActivity() {
  if (!groupName) return;
  const limit = Math.min(groupActivityShown + groupActivityStep, groupActivityMax);
  const data = await api('group/activity?name=' + encodeURIComponent(groupName) + '&limit=' + limit);
  if (!groupName) return;
  groupActivityShown = limit;
  if (groupView) groupView.activity = data.activity || [];
  paintGroup();
}

// The in-group description is operator text rendered into every member's prompt
// head, so the panel edits it where the roster is: one line, bounded server-side.
// An empty answer clears it; a cancelled prompt changes nothing.
async function editGroupIntro(member) {
  if (!groupName || !member) return;
  const answer = prompt('What does "' + member.name + '" do in group "' + groupName +
    '"? One line, up to 200 characters. Leave empty to clear.', member.intro || '');
  if (answer === null) return;
  const view = await api('group', {action:'intro', name:groupName, session:member.name, intro:answer});
  groupView = view;
  paintGroup();
}

// Start or stop every member. A group schedules nothing itself, so this is a loop
// over the roster: the host counts the members that actually changed and names
// the ones that refused, and the others still apply.
async function groupStateChange(running) {
  if (!groupName || groupBusy) return;
  const name = groupName;
  groupBusy = true;
  groupControls();
  try {
    const out = await api('group', {action: running ? 'start' : 'stop', name});
    const failed = Object.keys(out.failed || {});
    const verb = running ? 'started ' : 'stopped ';
    toast(failed.length
      ? verb + out.changed + ' member(s); failed: ' + failed.join(', ')
      : verb + out.changed + ' member(s)');
    if (groupName === name) await openGroup(name);
  } catch (err) { error(err); }
  finally { groupBusy = false; groupControls(); }
}

function groupControls() {
  const disabled = !groupName || groupBusy;
  $('group-start').disabled = disabled;
  $('group-stop').disabled = disabled;
}

async function addGroupMember() {
  const member = $('group-new-member').value;
  if (!groupName || !member) return;
  if (!confirm('Add "' + member + '" to group "' + groupName + '"?')) return;
  const view = await api('group', {action:'add', name:groupName, session:member});
  groupView = view;
  paintGroup();
  forgetGroupRoster(groupName);
  await loadGroups().catch(() => {});
}

async function makeGroupLead(group, member) {
  if (!group || !member) return;
  if (!confirm('Make "' + member + '" the lead of group "' + group + '"? Escalations will go to it.')) return;
  const view = await api('group', {action:'lead', name:group, session:member});
  if (group === groupName) { groupView = view; paintGroup(); }
  await loadGroups().catch(() => {});
}

async function removeGroupMember(group, member) {
  if (!group || !member) return;
  if (!confirm('Remove "' + member + '" from group "' + group + '"? The session and its history are kept.')) return;
  const view = await api('group', {action:'remove', name:group, session:member});
  if (group === groupName) { groupView = view; paintGroup(); }
  forgetGroupRoster(group);
  await loadGroups().catch(() => {});
}

async function deleteGroup() {
  if (!groupName) return;
  const name = groupName;
  if (!confirm('Delete group "' + name + '"? Its member sessions and transcripts are kept.')) return;
  await api('group', {action:'delete', name});
  closeGroup();
  forgetGroupRoster(name);
  await loadGroups().catch(() => {});
  toast('deleted group ' + name);
}
