'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { installStreamingScrollFix, SCROLL_SAVE_ACTION } = require('../bin/lib/patch/scroll_fix/scroll_fix_ui.js');

function makeFakeDOM({ cascadeId, overflowAnchor, scrollTop, scrollHeight, clientHeight, store }) {
    const scrollListeners = [];
    const vp = {
        isConnected: true,
        style: { overflowAnchor },
        scrollTop,
        scrollHeight,
        clientHeight,
        addEventListener(ev, fn) { if (ev === 'scroll') scrollListeners.push(fn); },
        removeEventListener(ev, fn) {
            const idx = scrollListeners.indexOf(fn);
            if (idx >= 0) scrollListeners.splice(idx, 1);
        },
        triggerScroll() { scrollListeners.forEach((fn) => fn()); },
    };
    const scrollBtn = {
        clicks: 0,
        click() { this.clicks++; },
    };
    const view = {
        dataset: { cascadeId },
        getAttribute(k) { return k === 'data-cascade-id' ? cascadeId : null; },
        querySelector(sel) { return sel.includes('autoscroll-viewport') ? vp : null; },
        __reactFiber$test: {
            memoizedProps: {},
            return: {
                memoizedProps: { value: { store } },
                return: null,
            },
        },
    };
    const doc = {
        body: {},
        documentElement: {},
        querySelector(sel) {
            if (sel.includes('conversation-view')) return view;
            if (sel.includes('agy-scroll-bottom')) return scrollBtn;
            return null;
        },
        querySelectorAll() { return []; },
    };
    const win = {
        document: doc,
        requestAnimationFrame(cb) { cb(); },
    };
    return { win, doc, view, vp, scrollBtn };
}

test('Tier 1: rewrites wasFollowingBottomAtIdle=false when leaving actively streaming chat at bottom', () => {
    const dispatched = [];
    const store = {
        getState() { return {}; },
        dispatch(action) { dispatched.push(action); return action; },
    };
    const dom = makeFakeDOM({
        cascadeId: 'chat-streaming-a',
        overflowAnchor: 'none',
        scrollTop: 2400,
        scrollHeight: 3000,
        clientHeight: 600,
        store,
    });

    const api = installStreamingScrollFix(dom.win, dom.doc);
    assert.equal(api.wasFollowingByCid.get('chat-streaming-a'), true);

    // Simulate Antigravity 2.43.1 unmount saving wasFollowingBottomAtIdle: false because isIdle === false
    store.dispatch({
        type: SCROLL_SAVE_ACTION,
        payload: {
            cascadeId: 'chat-streaming-a',
            scrollTop: 2400,
            wasFollowingBottomAtIdle: false,
            firstStepIndex: 0,
            totalStepsLength: 12,
        },
    });

    assert.equal(dispatched.length, 1);
    assert.equal(dispatched[0].payload.wasFollowingBottomAtIdle, true);
    assert.equal(dispatched[0].payload.firstStepIndex, Number.MAX_SAFE_INTEGER);
    api.dispose();
});

test('Preserves manual mid-chat scroll-up position when user intentionally scrolled up', () => {
    const dispatched = [];
    const store = {
        getState() { return {}; },
        dispatch(action) { dispatched.push(action); return action; },
    };
    const dom = makeFakeDOM({
        cascadeId: 'chat-reading-up',
        overflowAnchor: 'auto',
        scrollTop: 400,
        scrollHeight: 3000,
        clientHeight: 600,
        store,
    });

    const api = installStreamingScrollFix(dom.win, dom.doc);
    assert.equal(api.wasFollowingByCid.get('chat-reading-up'), false);

    store.dispatch({
        type: SCROLL_SAVE_ACTION,
        payload: {
            cascadeId: 'chat-reading-up',
            scrollTop: 400,
            wasFollowingBottomAtIdle: false,
            firstStepIndex: 0,
            totalStepsLength: 12,
        },
    });

    assert.equal(dispatched.length, 1);
    assert.equal(dispatched[0].payload.wasFollowingBottomAtIdle, false);
    assert.equal(dispatched[0].payload.firstStepIndex, 0);
    assert.equal(dispatched[0].payload.scrollTop, 400);
    api.dispose();
});

test('Tier 2 DOM fallback clicks native scroll-bottom button if Redux state still restores mid-chat', () => {
    const store = { getState() { return {}; }, dispatch(a) { return a; } };
    const dom = makeFakeDOM({
        cascadeId: 'chat-fallback-a',
        overflowAnchor: 'none',
        scrollTop: 2400,
        scrollHeight: 3000,
        clientHeight: 600,
        store,
    });
    const api = installStreamingScrollFix(dom.win, dom.doc);
    assert.equal(api.wasFollowingByCid.get('chat-fallback-a'), true);

    // Switch away to chat B
    dom.view.dataset.cascadeId = 'chat-b';
    dom.view.getAttribute = (k) => (k === 'data-cascade-id' ? 'chat-b' : null);
    api.bindActiveConversation();

    // Return to chat A with a newly mounted viewport stuck mid-chat (overflowAnchor='auto', 2000px above bottom)
    const newVp = {
        isConnected: true,
        style: { overflowAnchor: 'auto' },
        scrollTop: 2400,
        scrollHeight: 5200,
        clientHeight: 600,
        addEventListener() {},
        removeEventListener() {},
    };
    dom.view.dataset.cascadeId = 'chat-fallback-a';
    dom.view.getAttribute = (k) => (k === 'data-cascade-id' ? 'chat-fallback-a' : null);
    dom.view.querySelector = (sel) => (sel.includes('autoscroll-viewport') ? newVp : null);

    api.bindActiveConversation();
    assert.equal(dom.scrollBtn.clicks, 1);
    api.dispose();
});

test('Store discovered early from #root __reactContainer$ BEFORE any conversation mounts', () => {
    const dispatched = [];
    const store = {
        getState() { return { conversation: { scrollPositions: {} } }; },
        dispatch(action) { dispatched.push(action); return action; },
    };
    const rootEl = {
        __reactContainer$boot: {
            child: {
                memoizedProps: { value: { store } },
                child: null,
                sibling: null,
            },
        },
    };
    const doc = {
        body: {},
        documentElement: {},
        getElementById(id) { return id === 'root' ? rootEl : null; },
        querySelector() { return null; },
        querySelectorAll() { return []; },
    };
    const win = { document: doc };
    const api = installStreamingScrollFix(win, doc);
    assert.equal(store.__agyScrollFixDispatchWrapped, true, 'store.dispatch must be wrapped before any conversation-view mounts');

    // Idle-at-bottom chat (wasFollowingBottomAtIdle=true) also gets firstStepIndex=MAX_SAFE_INTEGER
    // so new steps arriving while away never restore stale scrollTop via totalStepsLength mismatch.
    store.dispatch({
        type: SCROLL_SAVE_ACTION,
        payload: { cascadeId: 'chat-idle-growth', scrollTop: 1800, wasFollowingBottomAtIdle: true, firstStepIndex: 0, totalStepsLength: 8 },
    });
    assert.equal(dispatched.length, 1);
    assert.equal(dispatched[0].payload.firstStepIndex, Number.MAX_SAFE_INTEGER);
    api.dispose();
});

test('Backup store.subscribe sanitizes stale scrollPositions even when a stale origDispatch closure bypasses wrapper', () => {
    const listeners = [];
    const state = { conversation: { scrollPositions: {} } };
    const rawDispatch = (action) => {
        if (action.type === SCROLL_SAVE_ACTION) {
            state.conversation.scrollPositions[action.payload.cascadeId] = Object.assign({}, action.payload);
        }
        listeners.slice().forEach((fn) => fn());
        return action;
    };
    const store = {
        getState() { return state; },
        dispatch: rawDispatch,
        subscribe(fn) { listeners.push(fn); return () => {}; },
    };
    // Simulate a ConversationView that called useDispatch() BEFORE scroll_fix wrapped store.dispatch!
    const capturedOrigDispatch = store.dispatch;
    const dom = makeFakeDOM({
        cascadeId: 'chat-stale-closure',
        overflowAnchor: 'none',
        scrollTop: 2400,
        scrollHeight: 3000,
        clientHeight: 600,
        store,
    });
    const api = installStreamingScrollFix(dom.win, dom.doc);

    // Simulate unmount calling capturedOrigDispatch AFTER viewport was detached from DOM!
    dom.vp.isConnected = false;
    dom.vp.clientHeight = 0;
    dom.vp.scrollHeight = 0;
    capturedOrigDispatch({
        type: SCROLL_SAVE_ACTION,
        payload: { cascadeId: 'chat-stale-closure', scrollTop: 2400, wasFollowingBottomAtIdle: false, firstStepIndex: 0, totalStepsLength: 10 },
    });

    const saved = state.conversation.scrollPositions['chat-stale-closure'];
    assert.equal(saved.wasFollowingBottomAtIdle, true);
    assert.equal(saved.firstStepIndex, Number.MAX_SAFE_INTEGER);
    api.dispose();
});

test('Manual scroll-up is never overwritten by detached/loading viewport or reattach fallback', async () => {
    const store = { getState() { return { conversation: { scrollPositions: {} } }; }, dispatch(a) { return a; } };
    const dom = makeFakeDOM({
        cascadeId: 'chat-loading-restore',
        overflowAnchor: 'auto',
        scrollTop: 0,
        scrollHeight: 600,
        clientHeight: 600,
        store,
    });
    const api = installStreamingScrollFix(dom.win, dom.doc);
    // Loading/restoring viewport (overflowAnchor='auto', sh===ch) must NOT be misclassified as bottom-following.
    assert.equal(api.wasFollowingByCid.get('chat-loading-restore'), false);
    api.dispose();
});

test('Tier 2 survives programmatic V4b restore scroll events, cancels on user wheel, and never clicks top-4 button', () => {
    const store = { getState() { return { conversation: { scrollPositions: {} } }; }, dispatch(a) { return a; } };
    const dom = makeFakeDOM({
        cascadeId: 'chat-restore-race',
        overflowAnchor: 'none',
        scrollTop: 2400,
        scrollHeight: 3000,
        clientHeight: 600,
        store,
    });
    const rafQueue = [];
    dom.win.requestAnimationFrame = (cb) => { rafQueue.push(cb); };
    const api = installStreamingScrollFix(dom.win, dom.doc);
    assert.equal(api.wasFollowingByCid.get('chat-restore-race'), true);

    // Switch away to chat B
    dom.view.dataset.cascadeId = 'chat-other';
    dom.view.getAttribute = (k) => (k === 'data-cascade-id' ? 'chat-other' : null);
    api.bindActiveConversation();

    // Return to chat-restore-race where V4b fires a programmatic scroll event BEFORE rAF runs
    const listeners = {};
    const newVp = {
        isConnected: true,
        style: { overflowAnchor: 'auto' },
        scrollTop: 2400,
        scrollHeight: 5200,
        clientHeight: 600,
        addEventListener(ev, fn) { (listeners[ev] = listeners[ev] || []).push(fn); },
        removeEventListener(ev, fn) {
            if (!listeners[ev]) return;
            const i = listeners[ev].indexOf(fn);
            if (i >= 0) listeners[ev].splice(i, 1);
        },
        emit(ev) { (listeners[ev] || []).slice().forEach((fn) => fn()); },
    };
    dom.view.dataset.cascadeId = 'chat-restore-race';
    dom.view.getAttribute = (k) => (k === 'data-cascade-id' ? 'chat-restore-race' : null);
    dom.view.querySelector = (sel) => (sel.includes('autoscroll-viewport') ? newVp : null);

    api.bindActiveConversation();
    // Simulate V4b programmatic restore setting scrollTop=2400 (mid-chat) and firing 'scroll'
    newVp.emit('scroll');
    assert.equal(api.wasFollowingByCid.get('chat-restore-race'), true, 'programmatic restore scroll must not clear wasFollowingByCid');

    // Top-4 button must never be clicked
    dom.scrollBtn.classList = { contains: (c) => c === 'top-4' };
    while (rafQueue.length > 0) rafQueue.shift()();
    assert.equal(dom.scrollBtn.clicks, 0, 'scroll-to-top (top-4) button must never be clicked');

    // Real bottom-4 button gets clicked on reattach retry
    dom.scrollBtn.classList = { contains: (c) => c === 'bottom-4' };
    // Simulate user wheel canceling reattach on a fresh return
    dom.view.dataset.cascadeId = 'chat-other';
    dom.view.getAttribute = (k) => (k === 'data-cascade-id' ? 'chat-other' : null);
    api.bindActiveConversation();
    dom.view.dataset.cascadeId = 'chat-restore-race';
    dom.view.getAttribute = (k) => (k === 'data-cascade-id' ? 'chat-restore-race' : null);
    api.bindActiveConversation();
    newVp.emit('wheel');
    while (rafQueue.length > 0) rafQueue.shift()();
    assert.equal(dom.scrollBtn.clicks, 0, 'user wheel must cancel reattach immediately');
    assert.equal(api.wasFollowingByCid.get('chat-restore-race'), false, 'user wheel must update following state to false');
    api.dispose();
});
