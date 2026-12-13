// Copy buttons everywhere, and filtering and sorting on the package page. The package
// list itself is written into the HTML at build time, from the same index.json the same
// deploy publishes (scripts/build-site.sh), so everything here only rearranges what is
// already on the page: with JavaScript off the whole list is still there.
'use strict';

// Strings are not hardcoded here -- the three language pages are generated at build time, and
// the generator hangs this bundle on <body data-i18n>. If it cannot be read we use an empty
// object and `t()` falls back to the key itself: a button showing a key beats a blank button.
const T = (() => {
  try { return JSON.parse(document.body.dataset.i18n || '{}'); } catch { return {}; }
})();
const t = (k, vars) => {
  let s = T[k] || k;
  if (vars) for (const [n, v] of Object.entries(vars)) s = s.split('{' + n + '}').join(v);
  return s;
};

/* ---------- copy buttons ---------- */

function wireCopy(btn, text) {
  btn.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(text());
      btn.textContent = t('copied');
      btn.dataset.done = '1';
    } catch {
      btn.textContent = t('copy_failed');
    }
    setTimeout(() => { btn.textContent = t('copy'); delete btn.dataset.done; }, 1400);
  });
}

// A command block with its button inside it...
for (const btn of document.querySelectorAll('pre.cmd > .copy')) {
  const code = btn.parentElement.querySelector('code');
  wireCopy(btn, () => code.textContent);
}
// ...and a package row's button, which carries its command.
for (const btn of document.querySelectorAll('button.copy[data-copy]')) {
  wireCopy(btn, () => btn.dataset.copy);
}

/* ---------- the package page ---------- */

const list = document.getElementById('pkglist');
const tools = document.getElementById('pkg-tools');
if (list && tools) {
  const q = document.getElementById('q');
  const os = document.getElementById('os');
  const sort = document.getElementById('sort');
  const count = document.getElementById('count');
  const rows = [...list.children];
  const none = document.createElement('p');
  none.className = 'fine';
  none.textContent = t('none');
  none.hidden = true;
  list.after(none);
  const category = document.getElementById('category');
  const collection = document.getElementById('collection');
  const reset = document.getElementById('clear');
  const controls = [q, os, sort, category, collection];
  const params = new URLSearchParams(location.search);
  for (const el of controls) {
    const value = params.get(el.id);
    if (value && (el === q || [...el.options].some(o => o.value === value))) el.value = value;
  }

  function rank(row, needle) {
    if (!needle) return 0;
    const d = row.dataset;
    if (d.id === needle) return 4;
    if (d.commands.split(' ').includes(needle)) return 3;
    if (d.id.split('/')[1] === needle) return 2;
    if (d.name.startsWith(needle)) return 1;
    return 0;
  }

  function apply() {
    const needle = q.value.trim().toLowerCase();
    const want = os.value;
    const byName = (a, b) => a.dataset.name.localeCompare(b.dataset.name);
    const compare = {
      name: byName,
      stars: (a, b) => Number(b.dataset.stars) - Number(a.dataset.stars),
      new: (a, b) => b.dataset.added.localeCompare(a.dataset.added)
    }[sort.value];
    const ordered = rows.slice().sort((a, b) =>
      rank(b, needle) - rank(a, needle) || compare(a, b) || byName(a, b));
    let shown = 0;
    for (const row of ordered) {
      const d = row.dataset;
      const supported = d.os.split(' ');
      const base = want === 'macos' ? 'darwin' : want;
      const tested = d.tested.split(' ').some(p => p === base || p.startsWith(base + '/'));
      const onPlatform = collection.value === 'tested' ? tested :
        supported.includes(want) || supported.includes('script') || tested;
      const ok = (!needle || d.hay.includes(needle)) &&
        (!want || onPlatform) &&
        (!category.value || d.category.split(' ').includes(category.value)) &&
        (!collection.value || d.collection.split(' ').includes(collection.value));
      row.hidden = !ok;
      if (ok) shown++;
    }
    list.append(...ordered);
    none.hidden = shown > 0;
    count.textContent = shown === rows.length
      ? t('count_all', { n: rows.length })
      : t('count_some', { n: shown, all: rows.length });

    const state = new URLSearchParams();
    for (const el of controls) {
      if (el.value && (el !== sort || el.value !== 'stars')) state.set(el.id, el.value);
    }
    const query = state.size ? '?' + state.toString() : '';
    if (/^https?:$/.test(location.protocol)) {
      history.replaceState(null, '', location.pathname + query + location.hash);
      for (const a of document.querySelectorAll('.langnav a')) a.search = query;
    }
  }
  for (const el of controls) el.addEventListener('input', apply);
  reset.addEventListener('click', () => {
    q.value = '';
    for (const el of [os, sort, category, collection]) el.selectedIndex = 0;
    apply();
    q.focus();
  });
  tools.hidden = false;
  apply();
}
