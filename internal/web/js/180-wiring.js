// 180-wiring — the one place DOM events are bound (loads last)
// ── Event wiring ────────────────────────────────────────────
wireServiceEditor(serviceEditors.create);
wireServiceEditor(serviceEditors.edit);
bindColumnResize($('sidebar-resize'), 'sidebar');
bindColumnResize($('activity-resize'), 'activity');
$('login-form').onsubmit = async e => { e.preventDefault(); try { await api('login', {token:$('token').value}); $('token').value = ''; showApp(); const list = await sessions(true); await Promise.all([roles(), models(), loadReasoning(), info().catch(() => {})]); restoreSession(list); if (selected) connect(); } catch (err) { error(err); } };
$('model-form').onsubmit = applyModel;
$('reasoning-form').onsubmit = applyReasoning;
$('reasoning-select').onchange = () => { reasoningDirty = true; reasoningControls(); };
$('role-form').onsubmit = applyRole;
$('working-dir-form').onsubmit = applyWorkingDir;
$('session-working-dir').oninput = () => { cwdDirty = true; workingDirControls(); };
$('session-name-form').onsubmit = renameSession;
$('session-rename').oninput = () => { nameDirty = true; controls(); };
$('session-model').oninput = () => { modelDirty = true; renderModelOptions($('session-model').value, true); modelControls(); };
$('session-model').onfocus = () => renderModelOptions($('session-model').value, true);
$('session-model').onblur = () => setTimeout(closeModelOptions, 120);
$('session-model').onkeydown = event => { if (event.key === 'Escape') closeModelOptions(); };
$('session-role-select').onchange = () => { roleDirty = true; controls(); };
$('new-session').onsubmit = createSession;
// Opening the schedule section turns the form into a service form, so the button
// says which one it will create and a reader is never surprised by the result.
$('resident-fields').ontoggle = () => { if ($('resident-fields').open && !serviceEditors.create.draft) openCreateServiceEditor(); painterCreateMode(); paintCreatePeers(); };
$('create-service-goal').oninput = () => painterCreateMode();
$('session-role').onchange = () => { if (serviceEditors.create.draft) serviceEditors.create.draft.role = selectedRole(); };
$('open-create').onclick = () => openCreate();
$('close-create').onclick = closeCreate;
$('refresh-service').onclick = () => { loadService().catch(error); };
$('service-collapse').onclick = () => applyServiceExpanded(!serviceExpanded);
$('service-hide').onclick = () => setServiceHidden(true);
$('toggle-service').onclick = () => setServiceHidden(false);
$('service-edit').onclick = openServiceEdit;
$('edit-schedule').onclick = openSchedulePromotion;
$('demote-schedule').onclick = () => { demoteSchedule().catch(error); };
$('close-edit').onclick = closeServiceEdit;
$('cancel-edit').onclick = closeServiceEdit;
$('edit-service').onsubmit = saveServiceManifest;
$('activity-tab-context').onclick = () => applyActivityPane('context');
$('activity-tab-logs').onclick = () => applyActivityPane('logs');
$('service-toggle').onclick = () => {
  const actionName = $('service-toggle').dataset.action;
  if (selected && actionName) serviceControl(actionName);
};
$('composer').onsubmit = e => { e.preventDefault(); action('send'); };
$('steer').onclick = () => action('steer'); $('cancel').onclick = () => action('cancel');
$('apply-plan').onclick = () => action('send', AUTO_REPLY);
$('trust-all').onchange = () => setTrustAll($('trust-all').checked);
$('accepts-mail').onchange = () => setAcceptsMail($('accepts-mail').checked);
$('remote-peers-form').onsubmit = applyRemotePeers;
$('trust-sudo').onchange = () => setCommandTrust('sudo', $('trust-sudo').checked);
$('more-sessions').onclick = () => sessions().catch(error);
$('tab-sessions').onclick = () => applySidebarTab('sessions');
$('tab-groups').onclick = () => applySidebarTab('groups');
$('refresh-group').onclick = () => { if (groupName) openGroup(groupName).catch(error); };
$('close-group').onclick = () => closeGroup();
$('open-group-create').onclick = () => { openGroupCreate().catch(error); };
$('close-group-create').onclick = closeGroupCreate;
$('new-group').onsubmit = createGroup;
$('group-add-member').onclick = () => { addGroupMember().catch(error); };
$('group-start').onclick = () => { groupStateChange(true).catch(error); };
$('group-stop').onclick = () => { groupStateChange(false).catch(error); };
$('group-activity-more').onclick = () => { showMoreGroupActivity().catch(error); };
$('delete-group').onclick = () => { deleteGroup().catch(error); };
$('theme-toggle').onclick = toggleTheme;
$('show-context').onchange = () => setContextOpen($('show-context').checked);
$('context-close').onclick = () => setContextOpen(false);
$('compress-now').onclick = () => { compressNow().catch(error); };
$('compact-after-form').onsubmit = e => { applyCompactAfter(e).catch(error); };
$('compact-after').oninput = () => { compactAfterDirty = true; compactAfterControls(); };
$('toggle-config').onclick = () => applyConfigOpen(!configOpen());
// The dialog's own lifecycle (Escape, the backdrop, onclose) is registered beside
// its controller in 50-theme.js: one owner for "is the settings card open".
$('close-config').onclick = () => applyConfigOpen(false);
$('toggle-queue').onclick = () => applyQueueOpen(!queueOpen());
$('close-queue').onclick = () => applyQueueOpen(false);
$('context-body').onscroll = onContextScroll;
globalThis.onpopstate = () => { onPopState().catch(error); };
$('prev-input').onclick = jumpToPrevInput;
$('to-bottom').onclick = jumpToBottom;
if ($('ctx-prev')) $('ctx-prev').onclick = jumpContextPrev;
if ($('ctx-bottom')) $('ctx-bottom').onclick = jumpContextBottom;
if ($('ctx-prev-essential')) $('ctx-prev-essential').onclick = () => jumpContextEssential(-1);
if ($('ctx-next-essential')) $('ctx-next-essential').onclick = () => jumpContextEssential(1);
if ($('ctx-head')) $('ctx-head').onclick = () => applyHeadOpen(true);
if ($('close-head')) $('close-head').onclick = () => applyHeadOpen(false);
wireHeadDialog();
$('conversation').onscroll = onConversationScroll;
$('message').oninput = controls;
$('message').onkeydown = composerKey;
$('toggle-sessions').onclick = () => {
  // A wide screen has no drawer: the same button folds the column instead, which
  // is the read-that-one-line case without dragging a panel across the page.
  if (!phoneLayout()) { applySidebarHidden(!sidebarHidden()); return; }
  const open = $('app').classList.toggle('sessions-open');
  $('toggle-sessions').setAttribute('aria-expanded', String(open));
  if (open) { $('app').classList.remove('activity-open'); $('toggle-activity').setAttribute('aria-expanded', 'false'); }
};
$('toggle-activity').onclick = () => {
  if (!phoneLayout()) { applyActivityHidden(!activityHidden()); return; }
  const open = $('app').classList.toggle('activity-open');
  $('toggle-activity').setAttribute('aria-expanded', String(open));
  if (open) { $('app').classList.remove('sessions-open'); $('toggle-sessions').setAttribute('aria-expanded', 'false'); }
  activityScroll();
};
$('scrim').onclick = closeDrawers;
$('composer-options').onclick = () => applyComposerCollapsed(!composerCollapsed());
// Escape closes a drawer, the same way it closes a model suggestion list. The
// scrim is the touch affordance; this is the keyboard one.
if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && drawerOpen()) { closeDrawers(); event.preventDefault(); }
  });
}
// Rotating a phone (or resizing a window across the breakpoint) has to re-apply the
// layout: a desktop dock left visible in a phone-height viewport is the bug this
// whole change is about. A listener is optional in the test double, so guard it.
if (phoneQuery && typeof phoneQuery.addEventListener === 'function') {
  phoneQuery.addEventListener('change', () => { applyLayoutDefaults(); syncDrawerTop(); if (!phoneLayout()) closeDrawers(); });
}
if (typeof addEventListener === 'function') addEventListener('resize', syncDrawerTop);
syncDrawerTop();

controls();
applyTheme(initialTheme());
applyLayoutDefaults();
applySidebarTab(storedSidebarTab());
applyServiceExpanded(storedServiceExpanded());
applyActivityPane(storedActivityPane());
initPendingDrag();
initReplyNavDrag();
initReplyNavResize();
$('toggle-reply-nav').onclick = () => setReplyNavHidden(false);
replyNavHidden = storedChoice(REPLY_NAV_HIDDEN_KEY) === true;
serviceHidden = storedChoice(SERVICE_HIDDEN_KEY) === true;
updateJumpButtons();
// One list holds both kinds, so there is no initial mode to read from the URL; a
// /dashboard/service bookmark still routes here.
applyModeUI();
sessions(true).then(list => { showApp(); return restoreSession(list); }).catch(bootFailed);
roles().catch(bootFailed);
models().catch(bootFailed);
loadReasoning();
info().catch(() => {});
