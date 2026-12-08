// 180-wiring — the one place DOM events are bound (loads last)
// ── Event wiring ────────────────────────────────────────────
wireServiceEditor(serviceEditors.create);
wireServiceEditor(serviceEditors.edit);
$('login-form').onsubmit = async e => { e.preventDefault(); try { await api('login', {token:$('token').value}); $('token').value = ''; showApp(); const list = await sessions(true); await Promise.all([roles(), models(), loadReasoning(), info().catch(() => {})]); restoreSession(list); if (selected) connect(); } catch (err) { error(err); } };
$('model-form').onsubmit = applyModel;
$('reasoning-form').onsubmit = applyReasoning;
$('reasoning-select').onchange = () => { reasoningDirty = true; reasoningControls(); };
$('role-form').onsubmit = applyRole;
$('working-dir-form').onsubmit = applyWorkingDir;
$('session-working-dir').oninput = () => { cwdDirty = true; workingDirControls(); };
$('rename-session').onclick = renameSession;
$('session-model').oninput = () => { modelDirty = true; renderModelOptions($('session-model').value, true); modelControls(); };
$('session-model').onfocus = () => renderModelOptions($('session-model').value, true);
$('session-model').onblur = () => setTimeout(closeModelOptions, 120);
$('session-model').onkeydown = event => { if (event.key === 'Escape') closeModelOptions(); };
$('session-role-select').onchange = () => { roleDirty = true; controls(); };
$('new-session').onsubmit = createSession;
$('new-service').onsubmit = createService;
$('open-create').onclick = () => openCreate();
$('close-create').onclick = closeCreate;
$('tab-chat').onclick = () => setMode('chat');
$('tab-service').onclick = () => setMode('service');
$('create-tab-chat').onclick = () => switchCreateMode('chat');
$('create-tab-service').onclick = () => switchCreateMode('service');
$('refresh-service').onclick = () => { loadService().catch(error); };
$('service-collapse').onclick = () => applyServiceExpanded(!serviceExpanded);
$('service-edit').onclick = openServiceEdit;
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
$('trust-sudo').onchange = () => setCommandTrust('sudo', $('trust-sudo').checked);
$('more-sessions').onclick = () => sessions().catch(error);
$('toggle-sessions-list').onclick = () => applySessionsCollapsed(!sessionsCollapsed());
$('toggle-groups-list').onclick = () => applyGroupsCollapsed(!groupsCollapsed());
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
$('context-body').onscroll = onContextScroll;
globalThis.onpopstate = () => { onPopState().catch(error); };
$('prev-input').onclick = jumpToPrevInput;
$('to-bottom').onclick = jumpToBottom;
if ($('ctx-prev')) $('ctx-prev').onclick = jumpContextPrev;
if ($('ctx-bottom')) $('ctx-bottom').onclick = jumpContextBottom;
if ($('ctx-prev-essential')) $('ctx-prev-essential').onclick = () => jumpContextEssential(-1);
if ($('ctx-next-essential')) $('ctx-next-essential').onclick = () => jumpContextEssential(1);
$('conversation').onscroll = onConversationScroll;
$('message').oninput = controls;
$('message').onkeydown = composerKey;
$('toggle-sessions').onclick = () => {
  const open = $('app').classList.toggle('sessions-open');
  $('toggle-sessions').setAttribute('aria-expanded', String(open));
  if (open) { $('app').classList.remove('activity-open'); $('toggle-activity').setAttribute('aria-expanded', 'false'); }
};
$('toggle-activity').onclick = () => {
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
  phoneQuery.addEventListener('change', () => { applyLayoutDefaults(); if (!phoneLayout()) closeDrawers(); });
}

controls();
applyTheme(initialTheme());
applyLayoutDefaults();
applySessionsCollapsed(storedSessionsCollapsed());
applyServiceExpanded(storedServiceExpanded());
applyActivityPane(storedActivityPane());
initPendingDrag();
initReasoningDrag();
updateJumpButtons();
// The dashboard URL decides the initial sidebar mode before the first list load,
// so a service bookmark does not briefly show the chat list.
sessionMode = routeFromURL().mode || 'chat';
applyModeUI();
sessions(true).then(list => { showApp(); return restoreSession(list); }).catch(bootFailed);
roles().catch(bootFailed);
models().catch(bootFailed);
loadReasoning();
info().catch(() => {});
