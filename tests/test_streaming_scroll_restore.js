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
