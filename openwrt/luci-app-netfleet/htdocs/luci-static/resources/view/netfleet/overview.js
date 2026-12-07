/* SPDX-License-Identifier: Apache-2.0 */
'use strict';
'require view';

const PAGES = [
  { id: 'overview', title: '概览' },
  { id: 'exits', title: '出口' },
  { id: 'providers', title: '机场' },
  { id: 'regions', title: '地区' },
  { id: 'config', title: '配置' },
  { id: 'components', title: '系统与更新' },
  { id: 'events', title: '诊断' }
];

const NAV_STYLES = `
.netfleet-static-shell { min-width: 0; font-family: -apple-system, BlinkMacSystemFont, "Inter", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif; }
.netfleet-static-shell > .netfleet-primary-nav { display: flex; flex-wrap: wrap; gap: 2px; padding: 0; margin: 0 0 16px; list-style: none; border-bottom: 1px solid var(--border-color-medium, #e2e8f0); background: transparent; }
.netfleet-primary-nav > li { display: block; flex: 0 0 auto; float: none; margin: 0; padding: 0; list-style: none; }
.netfleet-primary-nav > li > a { display: inline-flex; align-items: center; padding: 8px 14px; min-height: 38px; box-sizing: border-box; border-bottom: 2px solid transparent; color: var(--text-color-medium, #475569); font-size: 13.5px; font-weight: 500; line-height: 1.4; text-decoration: none; transition: color 120ms ease, border-color 120ms ease, background-color 120ms ease; }
.netfleet-primary-nav > li > a:hover { color: var(--text-color-high, #0f172a); background: var(--primary-color-low, rgba(0,111,255,.06)); }
.netfleet-primary-nav > .is-current > a { border-bottom-color: var(--primary, var(--primary-color-high, #006fff)); color: var(--primary, var(--primary-color-high, #006fff)); font-weight: 600; }
.netfleet-primary-nav a:focus-visible { outline: 2px solid var(--primary, var(--primary-color-high, #006fff)); outline-offset: -2px; }
:is([data-netfleet-theme=dark], [data-darkmode=true]) .netfleet-static-shell > .netfleet-primary-nav { border-bottom-color: var(--border-color-medium, #334155); }
:is([data-netfleet-theme=dark], [data-darkmode=true]) .netfleet-primary-nav > li > a { color: var(--text-color-medium, #94a3b8); }
:is([data-netfleet-theme=dark], [data-darkmode=true]) .netfleet-primary-nav > li > a:hover { color: var(--text-color-high, #f1f5f9); background: var(--primary-color-low, rgba(59,130,246,.12)); }
:is([data-netfleet-theme=dark], [data-darkmode=true]) .netfleet-primary-nav > .is-current > a { color: var(--primary-color-high, #60a5fa); border-bottom-color: currentColor; }
@media (max-width: 700px) {
  .netfleet-static-shell > .netfleet-primary-nav { flex-wrap: nowrap; gap: 0; width: 100%; margin-bottom: 14px; overflow-x: auto; overscroll-behavior-x: contain; scrollbar-width: thin; }
  .netfleet-primary-nav > li > a { min-height: 44px; padding: 10px 12px; white-space: nowrap; font-size: 14px; }
}
`;

function pageIdFromHash(hash) {
  const m = /^#([a-z]+)(?:$|[:?])/.exec(String(hash || '').trim());
  const id = m ? m[1] : '';
  return PAGES.some(function(p) { return p.id === id; }) ? id : 'overview';
}

function createScope() {
  const controller = new AbortController();
  const effects = [];
  let disposed = false;
  return {
    signal: controller.signal,
    effect: function(fn) {
      if (typeof fn !== 'function') return function() {};
      if (disposed) { Promise.resolve().then(fn); return function() {}; }
      effects.push(fn);
      return function() {
        const idx = effects.indexOf(fn);
        if (idx >= 0) effects.splice(idx, 1);
      };
    },
    dispose: async function() {
      if (disposed) return;
      disposed = true;
      controller.abort();
      while (effects.length) {
        const fn = effects.pop();
        try { await fn(); } catch (e) {}
      }
    }
  };
}

return view.extend({
  load: function() {
    return import(L.resource('netfleet/app/entry.js'));
  },
  render: function(entryMod) {
    const self = this;
    this.entry = entryMod;
    this.current = pageIdFromHash(window.location.hash);
    this.root = E('div', { 'class': 'netfleet-static-shell' });
    this.activeScope = null;
    this.generation = 0;

    this.onHashChange = function() {
      const next = pageIdFromHash(window.location.hash);
      if (next !== self.current) self.navigate(next);
    };
    window.addEventListener('hashchange', this.onHashChange);

    const cleanupAll = function() {
      window.removeEventListener('hashchange', self.onHashChange);
      if (self.activeScope) {
        void self.activeScope.dispose();
        self.activeScope = null;
      }
    };
    window.addEventListener('pagehide', cleanupAll, { once: true });
    this.observer = new MutationObserver(function() {
      if (self.root.isConnected) self.wasConnected = true;
      else if (self.wasConnected) {
        cleanupAll();
        self.observer.disconnect();
        window.removeEventListener('pagehide', cleanupAll);
      }
    });
    this.observer.observe(document.body, { childList: true, subtree: true });

    this.redraw();
    return this.root;
  },
  navigate: function(targetId, state) {
    let clean = String(targetId || 'overview');
    if (clean.indexOf('plugin:') === 0) clean = clean.split(':').pop();
    if (!PAGES.some(function(p) { return p.id === clean; })) clean = 'overview';
    if (clean === this.current && state === undefined && this.activeScope) return;
    this.current = clean;
    this.navState = state;
    const targetHash = '#' + clean;
    if (window.location.hash !== targetHash) window.location.hash = targetHash;
    this.redraw();
  },
  redraw: function() {
    const self = this;
    const gen = ++this.generation;
    if (this.activeScope) {
      void this.activeScope.dispose();
      this.activeScope = null;
    }
    const container = E('section', { 'class': 'netfleet-static-page', 'aria-label': 'NetFleet' }, [
      E('p', { 'class': 'spinning', 'role': 'status' }, '正在加载…')
    ]);
    const tabs = E('ul', { 'class': 'netfleet-primary-nav', 'aria-label': 'NetFleet 导航' }, PAGES.map(function(page) {
      return E('li', { 'class': page.id === self.current ? 'is-current' : '' }, E('a', {
        'href': '#' + page.id,
        'aria-current': page.id === self.current ? 'page' : null,
        'click': function(ev) {
          if (ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return;
          ev.preventDefault();
          self.navigate(page.id);
        }
      }, page.title));
    }));
    this.root.replaceChildren(E('style', {}, NAV_STYLES), tabs, container);

    const scope = createScope();
    this.activeScope = scope;
    const ctx = {
      container: container,
      signal: scope.signal,
      scope: scope,
      state: this.navState,
      readOnly: L.hasViewPermission?.() !== true,
      navigate: function(id, nextState) { self.navigate(id, nextState); }
    };
    this.entry.mountPage(ctx, this.current).catch(function(err) {
      if (gen !== self.generation || scope.signal.aborted) return;
      container.replaceChildren(E('div', { 'class': 'alert-message warning', 'role': 'alert' }, [
        E('p', {}, '页面加载失败：' + String(err?.message || err)),
        E('button', { 'class': 'btn cbi-button', 'type': 'button', 'click': function() { self.redraw(); } }, '重试')
      ]));
    });
  },
  handleSaveApply: null,
  handleSave: null,
  handleReset: null
});
