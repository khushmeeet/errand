// Every link and form here works without this script. With it, the next page is fetched
// and its parts are swapped in, so the scroll position, the focus and a half-typed task
// stay. The add form is never replaced, only pointed at the new page's list.
'use strict';

const $ = (id) => document.getElementById(id);
const add = $('add');
const { title, due } = add.elements;
const theme = $('theme');
const address = () => location.pathname + location.search;
const place = (url) => ['list', 'show'].map((k) => new URL(url).searchParams.get(k)).join();
const editing = () => $('edit-title') || document.querySelector('details[open]');
const draft = () => title.value + '\n' + due.value;

/* ---------- Requests ---------- */

// One request at a time, in the order they were asked for. The page is swapped once, when
// there are no more. A job with options changes something; one without only gets a page.
let jobs = [];
let running; // the job on its way
let ready; // the newest page that is not shown yet, with its job
let popped; // done when the last checkbox has popped
let shown = address(); // of the page on screen
let view = place(location); // the list and the view on screen
let again = false; // check the day after this

function go(job) {
  if (!job.only) dropPages();
  jobs.push(Object.assign(job, { draft: draft(), stop: new AbortController(), dropped: false, stale: false }));
  if (!running) work();
}

// As in any browser, a new request takes the place of a page that is still on its way.
function dropPages() {
  jobs = jobs.filter((j) => j.options);
  if (running && !running.options) {
    running.dropped = true;
    running.stop.abort();
  }
}

async function work() {
  while ((running = jobs.shift())) await send(running).catch(console.error);
  await popped;
  if (running) return; // there is more by now, and it comes back here
  if (ready) swap(ready);
  if (again) checkDay();
}

async function send(job) {
  let page, url;
  const slow = setTimeout(say, 2000, 'Waiting for Errand…');
  const late = setTimeout(() => job.stop.abort(), 10000);
  try {
    const res = await fetch(job.url, { ...job.options, signal: job.stop.signal });
    page = new DOMParser().parseFromString(await res.text(), 'text/html');
    url = res.url;
  } catch { /* no page */ }
  clearTimeout(slow);
  clearTimeout(late);
  say();
  if (job.dropped) return;

  if (!page) {
    // The rest would only wait as long, one after the other.
    for (const j of [job, ...jobs.splice(0)]) j.undo?.();
    say(job.options ? 'Errand didn’t answer, so your last change may not be saved.' : 'Errand can’t be reached. Try again in a moment.');
    return;
  }
  if (!page.getElementById('lists')) {
    job.undo?.();
    say(page.getElementById('problem')?.textContent || 'Errand can’t do that now. Try again in a moment.');
    return;
  }

  const focused = theme.contains(document.activeElement);
  document.documentElement.dataset.theme = page.documentElement.dataset.theme;
  // One theme button has taken the other's place. Focusing the hidden one does nothing.
  if (focused) for (const b of theme.elements) b.focus();
  if (job.only || job.stale) return;

  if (!job.back) history[place(url) === place(location) ? 'replaceState' : 'pushState'](null, '', url);
  shown = address();
  ready = { page, job };
}

/* ---------- Messages ---------- */

function say(text) {
  $('trouble').querySelector('.now')?.remove();
  if (text) $('trouble').prepend(line(text, 'now'));
}

// A task that wasn't added, when its text can't go back in the field.
function unsaved(job, text) {
  const p = line('Not added: ' + text, 'unsaved');
  for (const [label, act] of [['Try again', () => go(job)], ['Discard', () => {}]]) {
    const b = document.createElement('button');
    b.className = 'btn btn-small';
    b.textContent = label;
    b.onclick = () => {
      p.remove();
      $('heading').focus({ preventScroll: true });
      act();
    };
    p.append(b);
  }
  $('trouble').append(p);
}

function line(text, name) {
  const p = document.createElement('p');
  const span = document.createElement('span');
  p.className = name;
  span.textContent = text;
  p.append(span);
  return p;
}

/* ---------- Swapping ---------- */

function swap({ page, job }) {
  ready = null;
  const moved = place(location) !== view;
  view = place(location);
  const next = focusAfter();
  const forms = [...document.querySelectorAll('details[open]')].map((d) => keep(d, moved));
  const across = $('lists').firstElementChild.scrollLeft;
  for (const id of ['lists', 'head', 'view', 'notice']) $(id).replaceChildren(...page.getElementById(id).childNodes);
  $('lists').firstElementChild.scrollLeft = across;
  document.title = page.title;
  Object.assign(document.body.dataset, page.body.dataset);
  theme.action = page.getElementById('theme').getAttribute('action');

  const to = page.getElementById('add');
  add.action = to.getAttribute('action');
  title.placeholder = to.elements.title.placeholder;
  title.ariaLabel = to.elements.title.ariaLabel;
  // Another list clears the draft, but not what was typed since it was asked for.
  if (add.dataset.list !== to.dataset.list && draft() === job.draft) add.reset();
  add.dataset.list = to.dataset.list;

  if (moved) {
    if (!job.back) scrollTo(0, 0);
    showList();
  }
  // Someone who is typing keeps the cursor, even if an edit has opened.
  if (forms.map((restore) => restore()).some(Boolean) || add.contains(document.activeElement)) return;
  const edit = $('edit-title');
  if (edit) {
    edit.focus();
    edit.setSelectionRange(edit.value.length, edit.value.length);
  } else if (next) {
    next.some((id) => {
      $(id)?.focus({ preventScroll: true });
      return document.activeElement === $(id);
    });
  }
}

// Remembers an open New list or Edit list form, and gives a function that opens it again
// in the new page and says if it has the focus.
function keep(details, moved) {
  const path = (form) => new URL(form.action).pathname;
  const form = details.querySelector('form');
  const { name } = form.elements;
  const cursor = document.activeElement === name && [name.selectionStart, name.selectionEnd];
  if (form.dataset.sent || (moved && name.value === name.defaultValue)) return () => false;
  return () => {
    const now = $(details.firstElementChild.id)?.parentElement;
    const same = now?.querySelector('form');
    if (!same || path(same) !== path(form)) return false;
    now.dataset.kept = 1;
    now.open = true;
    same.elements.name.value = name.value;
    if (cursor) {
      same.elements.name.focus({ preventScroll: true });
      same.elements.name.setSelectionRange(...cursor);
    }
    return Boolean(cursor);
  };
}

// Where the focus goes if the swap takes it away, best first: the same control, the same
// task, the next task, the one before, the heading.
function focusAfter() {
  const from = document.activeElement;
  if (from === document.body || add.contains(from)) return null;
  const ids = [from.id];
  const task = from.closest('.task');
  if (task) {
    const all = [...task.parentElement.children].map((t) => t.dataset.id);
    const i = all.indexOf(task.dataset.id);
    ids.push('edit-' + all[i], ...[...all.slice(i + 1), ...all.slice(0, i).reverse()].map((id) => 'done-' + id));
  }
  return [...ids, 'heading'].filter(Boolean);
}

const showList = () => document.querySelector('#lists [aria-current]').scrollIntoView({ block: 'nearest', inline: 'nearest' });

/* ---------- Events ---------- */

document.addEventListener('submit', (e) => {
  const form = e.target;
  e.preventDefault();
  if (form.dataset.sent) return; // a double click
  const body = new URLSearchParams(new FormData(form, e.submitter));
  const job = { url: form.action, options: { method: 'POST', body, keepalive: true } };
  if (form === add) {
    // Emptied at once, so the next task can be typed while this one is on its way.
    const typed = [title.value, due.value];
    const { list } = add.dataset;
    add.reset();
    title.focus();
    job.undo = () => {
      if (draft() === '\n' && add.dataset.list === list && !jobs.length && !ready) [title.value, due.value] = typed;
      else unsaved(job, typed[0]);
    };
  } else if (form === theme) {
    job.only = true; // the rest stays, with whatever is being typed
  } else {
    form.dataset.sent = 1;
    const check = form.querySelector('.check[aria-checked="false"]');
    if (check) {
      check.ariaChecked = 'true';
      check.classList.add('pop');
      popped = Promise.allSettled(check.firstElementChild.getAnimations().map((a) => a.finished));
    }
    job.undo = () => {
      delete form.dataset.sent;
      if (check) check.ariaChecked = 'false';
      check?.classList.remove('pop');
    };
  }
  go(job);
});

document.addEventListener('click', (e) => {
  const a = e.target.closest('a');
  if (!a || a.hash || a.origin !== location.origin || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  go({ url: a.href });
});

document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape' || e.isComposing) return;
  const cancel = e.target.closest('.edit')?.querySelector('[data-cancel]');
  const details = e.target.closest('details[open]');
  if (cancel) cancel.click();
  else if (details) {
    details.open = false;
    details.firstElementChild.focus();
  }
});

// Opening a form puts the cursor in it, unless a swap opened it again. A toggle event
// doesn't bubble.
document.addEventListener('toggle', ({ target }) => {
  if (target.open && !target.dataset.kept) target.querySelector('input').focus();
  delete target.dataset.kept;
}, true);

addEventListener('popstate', () => {
  dropPages();
  if (address() === shown) return; // only the hash is different
  // What is still on its way belongs to a page that the person has left.
  for (const j of [running, ...jobs]) if (j) j.stale = true;
  ready = null;
  go({ url: location.href, back: true });
});

// Closing the page sends what is still waiting, all at once.
addEventListener('pagehide', () => {
  for (const { url, options } of jobs.splice(0)) if (options) fetch(url, options).catch(() => {});
});
addEventListener('beforeunload', (e) => {
  if ([running, ...jobs].some((j) => j?.options) || document.querySelector('.unsaved')) e.preventDefault();
});

// The server names the days, so it has to know the zone. If the zone or the day is not
// what this page was made for, get it again, but never during an edit.
function checkDay(e) {
  again = false;
  if (document.visibilityState !== 'visible') return;
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || '';
  const now = new Date();
  const today = [now.getFullYear(), now.getMonth() + 1, now.getDate()].map((n) => String(n).padStart(2, '0')).join('-');
  document.cookie = `tz=${zone}; path=/; max-age=31536000; samesite=strict`;
  const { zone: madeFor, today: madeOn } = document.body.dataset;
  // A page that the browser kept for its Back button may be long out of date.
  if (zone === madeFor && today === madeOn && !e?.persisted) return;
  if (running || ready) again = true;
  else if (!editing()) go({ url: location.href, back: true });
}
addEventListener('pageshow', checkDay);
document.addEventListener('visibilitychange', checkDay);
showList();
