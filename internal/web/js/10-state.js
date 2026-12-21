// 10-state — shared mutable state; every module below reads and writes it
// PAI browser workspace. No framework or build step: plain DOM plus SSE.
//
// Sections: state → model controls → run status → response parsing →
// API/DOM helpers → rendering → history → snapshot/prompts → activity feed →
// session actions → event wiring.
'use strict';
const $ = id => document.getElementById(id);
let selected = '', generation = 0, stream = null, retry = null, lastEventAt = 0, refreshTimer = null, sessionBusy = false;
// The open session's own kind, 'chat' or 'service'. It is a fact about the
// session, not a browsing choice: one list holds both kinds, so a control that
// belongs to the session keys off this, never off a sidebar tab.
let selectedMode = '';
// The service view for the open session, and the request counter that keeps a
// slow refresh from painting over a newer one. serviceError keeps the bar stable
// when a view cannot be loaded instead of hiding it.
let serviceView = null, serviceRequest = 0, serviceTimer = null, serviceError = '';
// The open group (name, loaded view, load error, request counter). A group is a
// different view over the same workspace, so it also suppresses the service bar.
let groupName = '', groupView = null, groupError = '', groupRequest = 0;
// How many timeline rows are shown, and how much one "show more" adds. The server
// defaults the group view to the same 10; keep the two numbers in step.
const groupActivityDefault = 10, groupActivityStep = 30, groupActivityMax = 100;
let groupActivityShown = groupActivityDefault;
// Trace the operator narrowed the queue to, or '' for everything. It is UI state
// only: one instruction can cross sessions, and the queue is where a chain is
// read. It resets with the selection, since a trace belongs to one session's view.
let focusTrace = '';
// Manifest form state. The create and edit dialogs share one renderer, so the
// watcher fields cannot drift between the two entry points.
let serviceRoles = [], serviceDefaultRole = '';
const serviceEditors = {
  create: {id: 'create', prefix: 'create-service', draft: null, mode: 'form'},
  edit: {id: 'edit', prefix: 'edit-service', draft: null, mode: 'form'},
};
const SERVICE_EXPANDED_KEY = 'pai.service-expanded';
const SERVICE_HIDDEN_KEY = 'pai.service-hidden';
const ACTIVITY_PANE_KEY = 'pai.activity-pane';
// The Logs tab keeps the newest lines; older ones fall out exactly like the
// bounded live pane, so a long-running page cannot grow without limit.
const DIAGNOSTIC_LIMIT = 500;
let diagnosticsStream = null;
let serviceExpanded = false;
let serviceHidden = false;
let serverCwd = '';
// Reconnect delay for the event stream: back off while the server is unreachable
// (or a session has no live worker) instead of hammering it every few seconds.
let retryDelay = 2500;
const RETRY_DELAY_MAX = 30000;
// A fetch that never answers would freeze a control with no way out. The timeout
// only stops waiting; a mutation may already have been applied, so callers
// reconcile from the snapshot instead of retrying blindly.
const API_TIMEOUT = 20000;
let sessionOffset = 0, historyOffset = 0, historyTotal = 0, historyRequest = 0, refreshing = false, refreshAgain = false;
// Whether the reader is following the tail. A real scroll event sets it, and only
// scrollBottom re-arms it; it is never measured at paint time, because a layout
// shift (the reasoning card appearing, a card growing) moves the bottom without the
// reader scrolling, and measuring there would silently stop the follow mid-run.
let followTail = true;
// The recent-reply index beside the transcript: its items point at the cards
// paintConversation built, and collapsing it is a display preference only. It
// starts expanded (its default position sits below the service bar); collapse
// it by its head when the conversation needs the room.
let replyNavCards = [], replyNavCollapsed = false, replyNavHidden = false;
const replyNavLimit = 15;
let pendingID = null, pendingSession = null;
let defaultModel = '', savedModel = '', liveModel = '', modelDirty = false, modelBlocked = true, modelApplying = false;
let savedReasoning = '', reasoningDirty = false, reasoningApplying = false;
// null means the session carries no threshold of its own, so the configured
// default applies; 0 is a real value meaning "never compact automatically".
let savedCompactAfter = null, compactAfterDirty = false, compactAfterApplying = false;
let modelList = [];
// The URL is the authority for the open session (/session/<name>). There is no
// remembered-session fallback: a bare "/" shows the picker, so one tab cannot
// reopen another tab's session on refresh. localStorage is still used for
// display preferences (theme, panels, popover position), never for selection.
// The one-click instruction the Apply plan button sends. It is deliberately a
// plain sentence: the model reads it like any other user turn.
const AUTO_REPLY = 'Apply your plan.';
let trustAllApplying = false;
let acceptsMailApplying = false;
let remotePeersAvailable = [];
let remotePeersApplying = false;
let remotePeersDirty = false;
let savedRemotePeers = [];
let commandTrustApplying = false;
let toastHost = null;
let savedRole = '', roleDirty = false;
let nameDirty = false;
let savedCwd = '', cwdDirty = false, cwdApplying = false;
const THEME_KEY = 'pai.theme';

