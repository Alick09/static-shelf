const $ = (id) => document.getElementById(id);
const MAX_ROWS = 300;
const CLOTHS = ['#8c2f39', '#2f6b58', '#27406b', '#a8741a', '#6b3f69', '#4d6472', '#9a4a24', '#3d6b2f'];
const LOCK =
  '<svg width="12" height="14" viewBox="0 0 12 14" aria-hidden="true"><path fill="#fff" d="M2 6V4a4 4 0 0 1 8 0v2h.5A1.5 1.5 0 0 1 12 7.5v5a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 0 12.5v-5A1.5 1.5 0 0 1 1.5 6zm1.8 0h4.4V4a2.2 2.2 0 0 0-4.4 0z"/></svg>';

const state = { pages: [], maxUpload: Infinity, current: null, files: [] };

// Helpers

function el(tag, props = {}, ...children) {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...children);
  return node;
}

const encodePath = (path) => path.split('/').map(encodeURIComponent).join('/');
const pageURL = (name) => `${location.origin}/${encodeURIComponent(name)}/`;
const plural = (n, word) => `${n.toLocaleString('en')} ${word}${n === 1 ? '' : 's'}`;

function formatSize(bytes) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (bytes >= 1000 && i < units.length - 1) {
    bytes /= 1024;
    i++;
  }
  return `${bytes.toLocaleString('en', { maximumFractionDigits: bytes < 10 && i > 0 ? 1 : 0 })} ${units[i]}`;
}

function formatAge(date) {
  const seconds = (Date.now() - date) / 1000;
  if (seconds < 60) return 'just now';
  const relative = new Intl.RelativeTimeFormat('en', { style: 'short' });
  if (seconds < 3600) return relative.format(-Math.floor(seconds / 60), 'minute');
  if (seconds < 86400) return relative.format(-Math.floor(seconds / 3600), 'hour');
  if (seconds < 30 * 86400) return relative.format(-Math.floor(seconds / 86400), 'day');
  return date.toLocaleDateString('en', { year: 'numeric', month: 'short', day: 'numeric' });
}

function hash(text) {
  let h = 2166136261;
  for (const char of text) h = Math.imul(h ^ char.codePointAt(0), 16777619) >>> 0;
  return h;
}

const cloth = (name) => CLOTHS[hash(name) % CLOTHS.length];

function showError(node, message) {
  node.textContent = message || '';
  node.hidden = !message;
}

let toastTimer;
function toast(message) {
  const node = $('toast');
  node.textContent = message;
  // Reopening puts the message above any dialog opened since.
  if (node.matches(':popover-open')) node.hidePopover();
  node.showPopover();
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => node.hidePopover(), 3500);
}

async function api(method, path, body) {
  let response;
  try {
    response = await fetch(`/-/api/${path}`, {
      method,
      headers: body ? { 'Content-Type': 'application/json' } : {},
      body: body && JSON.stringify(body),
    });
  } catch {
    throw new Error('The server does not respond. Check your connection.');
  }
  if (response.status === 401) location.reload();
  const data = response.status === 204 ? null : await response.json().catch(() => null);
  if (!response.ok) throw new Error(data?.error || `The server answered with status ${response.status}.`);
  return data;
}

const pageAPI = (name, rest = '') => `pages/${encodeURIComponent(name)}${rest}`;

for (const button of document.querySelectorAll('[data-close]')) {
  button.addEventListener('click', () => button.closest('dialog').close());
}

// Asks for confirmation, or for a value if there is a label. `action` runs
// while the dialog is open, so its errors can be shown and corrected.
function ask({ title, text = '', label = '', value = '', submit, danger = false, action }) {
  const input = $('ask-input');
  $('ask-title').textContent = title;
  $('ask-text').textContent = text;
  $('ask-text').hidden = !text;
  $('ask-label').textContent = label;
  $('ask-row').hidden = !label;
  input.value = value;
  input.required = Boolean(label);
  $('ask-submit').textContent = submit;
  $('ask-submit').classList.toggle('primary', !danger);
  $('ask-submit').classList.toggle('danger', danger);
  showError($('ask-error'));
  $('ask-form').onsubmit = async (event) => {
    event.preventDefault();
    $('ask-submit').disabled = true;
    try {
      await action(input.value);
      $('ask-dialog').close();
    } catch (error) {
      showError($('ask-error'), error.message);
    } finally {
      $('ask-submit').disabled = false;
    }
  };
  $('ask-dialog').showModal();
  if (label) {
    input.focus();
    // Keep the extension out of the selection when renaming a file.
    const dot = value.lastIndexOf('.');
    input.setSelectionRange(value.lastIndexOf('/') + 1, dot > 0 ? dot : value.length);
  }
}

// Shelf and list

async function loadPages() {
  const data = await api('GET', 'pages');
  state.pages = data.pages;
  state.maxUpload = data.maxUpload;
  renderPages();
}

function renderPages() {
  const { pages } = state;
  const total = pages.reduce((sum, page) => sum + page.size, 0);
  $('summary').textContent = pages.length ? `${plural(pages.length, 'page')}, ${formatSize(total)}` : 'No pages yet';
  $('empty').hidden = pages.length > 0;
  $('search').hidden = pages.length < 8;
  const query = $('search').hidden ? '' : $('search').value.trim().toLowerCase();
  const visible = pages.filter((page) => page.name.toLowerCase().includes(query));
  $('no-match').hidden = visible.length > 0 || pages.length === 0;

  const add = el('button', { className: 'book add', onclick: () => openUpload('create') }, el('span', { textContent: 'Add page' }));
  add.style.setProperty('--width', '3rem');
  add.style.setProperty('--height', 'calc(var(--row) * 0.7)');
  $('shelf').replaceChildren(...visible.map(renderBook), add);
  $('pages').replaceChildren(...visible.map(renderRow));
}

function renderBook(page) {
  const book = el('button', { className: 'book', title: `${page.name}, ${formatSize(page.size)}` }, el('span', { textContent: page.name }));
  if (page.locked) book.insertAdjacentHTML('beforeend', LOCK);
  // Tall enough for the title; very long titles get smaller letters.
  const titleLength = [...page.name].length;
  book.style.setProperty('--title', `${Math.max(0.85, Math.min(1.25, 21 / titleLength))}rem`);
  // From 2.1rem for a few kilobytes to 4.6rem for a gigabyte.
  const weight = Math.min(1, Math.max(0, Math.log10(page.size / 4096 + 1) / 5.4));
  book.style.setProperty('--width', `${2.1 + weight * 2.5}rem`);
  book.style.setProperty('--height', `calc(var(--row) * ${Math.min(0.88, 0.7 + (hash(`${page.name}#`) % 5) * 0.045 + Math.max(0, titleLength - 9) * 0.03)})`);
  book.style.setProperty('--cloth', cloth(page.name));
  book.onclick = () => openPage(page.name);
  return book;
}

function renderRow(page) {
  const modified = new Date(page.modified);
  const access = page.hasIndex ? (page.locked ? 'Password' : 'Public') : 'No index.html';
  const row = el(
    'button',
    { className: 'row', onclick: () => openPage(page.name) },
    el('i'),
    el('strong', { textContent: page.name }),
    el('span', { className: page.hasIndex ? 'access' : 'access warn', textContent: access }),
    el('span', { className: 'count', textContent: plural(page.files, 'file') }),
    el('span', { className: 'size', textContent: formatSize(page.size) }),
    page.files
      ? el('span', { className: 'updated', textContent: formatAge(modified), title: modified.toLocaleString() })
      : el('span', { className: 'updated' }),
  );
  row.firstChild.style.setProperty('--cloth', cloth(page.name));
  const open = el('a', { href: pageURL(page.name), target: '_blank', rel: 'noopener', textContent: 'Open' });
  open.setAttribute('aria-label', `Open ${page.name}`);
  return el('li', {}, row, open);
}

// Page drawer

async function openPage(name) {
  state.current = name;
  state.files = [];
  $('files-search').value = '';
  renderPage();
  $('page-dialog').showModal();
  $('page-dialog').scrollTop = 0;
  await refresh();
}

// Reloads the list and the open drawer after a change.
async function refresh() {
  try {
    await loadPages();
    if (!state.current || !$('page-dialog').open) return;
    const name = state.current;
    if (!state.pages.some((page) => page.name === name)) {
      $('page-dialog').close();
      return;
    }
    const { files } = await api('GET', pageAPI(name, '/files'));
    if (state.current !== name) return;
    state.files = files;
    renderPage();
  } catch (error) {
    toast(error.message);
  }
}

function renderPage() {
  const page = state.pages.find((p) => p.name === state.current);
  $('page-title').textContent = page.name;
  $('page-open').href = pageURL(page.name);
  $('page-no-index').hidden = page.hasIndex;
  $('page-access').textContent = page.locked
    ? 'Visitors need a password to open this page.'
    : 'Anyone who knows the address can open this page.';
  $('password-set').textContent = page.locked ? 'Change password' : 'Set password';
  $('password-remove').hidden = !page.locked;
  renderFiles();
}

function renderFiles() {
  $('files-search').hidden = state.files.length < 12;
  const query = $('files-search').hidden ? '' : $('files-search').value.trim().toLowerCase();
  const matching = state.files.filter((file) => file.path.toLowerCase().includes(query));
  $('files').replaceChildren(...matching.slice(0, MAX_ROWS).map(renderFile));
  const rest = matching.length - MAX_ROWS;
  $('files-more').hidden = rest <= 0;
  $('files-more').textContent = `${plural(rest, 'more file')} not shown. Use the search to find them.`;
}

function renderFile(file) {
  const page = state.current;
  const slash = file.path.lastIndexOf('/') + 1;
  const link = el(
    'a',
    { href: pageURL(page) + encodePath(file.path), target: '_blank', rel: 'noopener' },
    el('span', { textContent: file.path.slice(0, slash) }),
    el('b', { textContent: file.path.slice(slash) }),
  );
  const tool = (textContent, onclick, className = '') => {
    const button = el('button', { textContent, onclick, className });
    button.setAttribute('aria-label', `${textContent} ${file.path}`);
    return button;
  };
  return el(
    'li',
    {},
    link,
    el('span', { textContent: formatSize(file.size), title: new Date(file.modified).toLocaleString() }),
    el('div', { className: 'tools' },
      tool('Update', () => updateFile(file.path)),
      tool('Rename', () => renameFile(file.path)),
      tool('Delete', () => deleteFile(file.path), 'danger'),
    ),
  );
}

function updateFile(path) {
  const page = state.current;
  const input = el('input', { type: 'file' });
  input.onchange = async () => {
    if (!input.files.length) return;
    try {
      toast(`Uploading ${input.files[0].name}`);
      await sendUpload({ page, mode: 'merge', items: [{ path, file: input.files[0] }] });
      toast(`Updated ${path}`);
    } catch (error) {
      toast(error.message);
    }
    refresh();
  };
  input.click();
}

function renameFile(path) {
  const page = state.current;
  ask({
    title: 'Rename file',
    text: 'Use slashes to move the file to another folder.',
    label: 'Path inside the page',
    value: path,
    submit: 'Rename file',
    action: async (to) => {
      await api('PATCH', pageAPI(page, '/files'), { from: path, to });
      toast('File renamed');
      refresh();
    },
  });
}

function deleteFile(path) {
  const page = state.current;
  ask({
    title: `Delete ${path}?`,
    text: 'This cannot be undone.',
    submit: 'Delete file',
    danger: true,
    action: async () => {
      await api('DELETE', pageAPI(page, `/files?path=${encodeURIComponent(path)}`));
      toast('File deleted');
      refresh();
    },
  });
}

$('page-dialog').addEventListener('close', () => (state.current = null));
$('files-search').addEventListener('input', renderFiles);
$('files-add').addEventListener('click', () => openUpload('merge'));
$('files-replace').addEventListener('click', () => openUpload('replace'));

$('page-copy').addEventListener('click', async () => {
  const url = pageURL(state.current);
  try {
    await navigator.clipboard.writeText(url);
    toast('Link copied');
  } catch {
    ask({ title: 'Copy link', label: 'Address', value: url, submit: 'Done', action: async () => {} });
    $('ask-input').select();
  }
});

$('password-set').addEventListener('click', () => {
  const page = state.current;
  ask({
    title: `Password for ${page}`,
    text: 'Everyone who opened the page with an earlier password will have to enter this one.',
    label: 'New password',
    submit: 'Save password',
    action: async (password) => {
      await api('PUT', pageAPI(page, '/password'), { password });
      toast('Password saved');
      refresh();
    },
  });
});

$('password-remove').addEventListener('click', () => {
  const page = state.current;
  ask({
    title: 'Remove the password?',
    text: `Anyone who knows the address will be able to open ${page}.`,
    submit: 'Remove password',
    danger: true,
    action: async () => {
      await api('DELETE', pageAPI(page, '/password'));
      toast('Password removed');
      refresh();
    },
  });
});

$('page-rename').addEventListener('click', () => {
  const page = state.current;
  ask({
    title: 'Rename page',
    text: 'The address changes too, so old links stop working.',
    label: 'New name',
    value: page,
    submit: 'Rename page',
    action: async (name) => {
      await api('PATCH', pageAPI(page), { name });
      state.current = name;
      toast('Page renamed');
      refresh();
    },
  });
});

$('page-delete').addEventListener('click', () => {
  const page = state.current;
  ask({
    title: `Delete ${page}?`,
    text: `The page and all its files (${state.files.length}) will be deleted. This cannot be undone.`,
    submit: 'Delete page',
    danger: true,
    action: async () => {
      await api('DELETE', pageAPI(page));
      toast('Page deleted');
      await refresh();
    },
  });
});

// Upload dialog

const UPLOAD = {
  create: { title: () => 'Add a page', hint: 'Pick a folder with an index.html, or a ZIP of one.', submit: 'Add page', done: 'Page added' },
  merge: { title: (page) => `Update ${page}`, hint: 'Files with the same path are overwritten. Everything else stays.', submit: 'Upload files', done: 'Files uploaded' },
  replace: { title: (page) => `Replace ${page}`, hint: 'All current files are deleted and the new ones take their place. The address and password stay.', submit: 'Replace everything', done: 'Page replaced' },
};

let upload = null; // { mode, page, items, request }

function openUpload(mode) {
  const text = UPLOAD[mode];
  upload = { mode, page: state.current, items: [], request: null };
  $('upload-title').textContent = text.title(upload.page);
  $('upload-hint').textContent = text.hint;
  $('upload-submit').textContent = text.submit;
  $('upload-name-row').hidden = mode !== 'create';
  $('upload-name').value = '';
  $('upload-host').textContent = `${location.host}/`;
  $('upload-dir-row').hidden = mode !== 'merge';
  $('upload-dir').value = '';
  const dirs = new Set(state.files.map((f) => f.path.split('/').slice(0, -1).join('/')).filter(Boolean));
  $('dirs').replaceChildren(...[...dirs].map((value) => el('option', { value })));
  $('upload-progress').hidden = true;
  $('unpack').checked = true;
  showError($('upload-error'));
  renderUpload();
  $('upload-dialog').showModal();
}

const isArchive = () => upload.items.length === 1 && /\.zip$/i.test(upload.items[0].path);
const willUnpack = () => isArchive() && (upload.mode !== 'merge' || $('unpack').checked);

function renderUpload() {
  const { items, mode } = upload;
  const size = items.reduce((sum, item) => sum + item.file.size, 0);
  $('drop-text').textContent = !items.length
    ? 'Drop a folder, files or a ZIP here.'
    : items.length === 1
      ? `${items[0].path}, ${formatSize(size)}`
      : `${plural(items.length, 'file')}, ${formatSize(size)}`;
  $('unpack-row').hidden = !(isArchive() && mode === 'merge');
  $('upload-no-index').hidden =
    mode === 'merge' || !items.length || willUnpack() || items.some((item) => item.path === 'index.html');
  $('upload-submit').disabled = !items.length;
  showError($('upload-error'), size > state.maxUpload ? `This is more than the upload limit of ${formatSize(state.maxUpload)}.` : '');
}

function setItems(items, folderName) {
  upload.items = items.filter(({ path }) => !path.split('/').includes('.git'));
  if (upload.mode === 'create' && !$('upload-name').value) {
    const source = folderName || (isArchive() ? upload.items[0].path.replace(/\.zip$/i, '') : '');
    $('upload-name').value = source.trim().replace(/\s+/g, '-').replace(/^\.+/, '');
  }
  renderUpload();
}

// Files from a folder come as "folder/path"; the folder itself is not needed.
function fromFolder(items) {
  const top = items[0]?.path.split('/')[0];
  const wrapped = items.length > 0 && items.every(({ path }) => path.startsWith(`${top}/`));
  if (!wrapped) return setItems(items);
  setItems(items.map(({ path, file }) => ({ path: path.slice(top.length + 1), file })), top);
}

$('pick-folder').addEventListener('click', () => $('folder-input').click());
$('pick-files').addEventListener('click', () => $('files-input').click());
$('folder-input').addEventListener('change', (event) => {
  fromFolder([...event.target.files].map((file) => ({ path: file.webkitRelativePath || file.name, file })));
  event.target.value = '';
});
$('files-input').addEventListener('change', (event) => {
  setItems([...event.target.files].map((file) => ({ path: file.name, file })));
  event.target.value = '';
});
$('unpack').addEventListener('change', renderUpload);

async function readEntry(entry, prefix = '') {
  if (entry.isFile) {
    const file = await new Promise((resolve, reject) => entry.file(resolve, reject));
    return [{ path: prefix + entry.name, file }];
  }
  if (entry.name === '.git') return [];
  const reader = entry.createReader();
  const items = [];
  for (;;) {
    // readEntries returns at most 100 entries per call.
    const batch = await new Promise((resolve, reject) => reader.readEntries(resolve, reject));
    if (!batch.length) return items;
    for (const child of batch) items.push(...(await readEntry(child, `${prefix}${entry.name}/`)));
  }
}

const hasFiles = (event) => event.dataTransfer?.types.includes('Files');
addEventListener('dragover', (event) => {
  if (!hasFiles(event)) return;
  event.preventDefault();
  document.body.classList.add('dragging');
});
addEventListener('dragleave', (event) => {
  if (!event.relatedTarget) document.body.classList.remove('dragging');
});
addEventListener('drop', async (event) => {
  if (!hasFiles(event)) return;
  event.preventDefault();
  document.body.classList.remove('dragging');
  // Entries must be taken before the first await; the list is emptied after it.
  const entries = [...event.dataTransfer.items].map((item) => item.webkitGetAsEntry()).filter(Boolean);
  if ($('ask-dialog').open || upload?.request) return;
  if (!$('upload-dialog').open) openUpload(state.current ? 'merge' : 'create');
  try {
    const items = (await Promise.all(entries.map((entry) => readEntry(entry)))).flat();
    if (entries.length === 1 && entries[0].isDirectory) fromFolder(items);
    else setItems(items);
  } catch {
    showError($('upload-error'), 'The browser could not read these files. Try choosing them instead.');
  }
});

// fetch cannot report upload progress, XMLHttpRequest can.
function sendUpload({ page, mode, items, dir = '', unpack = false, onProgress, onStart }) {
  return new Promise((resolve, reject) => {
    const request = new XMLHttpRequest();
    const query = new URLSearchParams({ mode, dir });
    request.open('POST', `/-/api/${pageAPI(page, '/upload')}?${query}`);
    let body;
    if (unpack) {
      request.setRequestHeader('Content-Type', 'application/zip');
      body = items[0].file;
    } else {
      body = new FormData();
      for (const { path, file } of items) body.append(path, file, 'file');
    }
    request.upload.onprogress = (event) => event.lengthComputable && onProgress?.(event.loaded / event.total);
    request.onload = () => {
      if (request.status === 200) return resolve();
      if (request.status === 401) location.reload();
      let message = `The server answered with status ${request.status}.`;
      try {
        message = JSON.parse(request.responseText).error || message;
      } catch {
        // Not from this service, probably a proxy error page.
      }
      reject(new Error(message));
    };
    request.onerror = () => reject(new Error('The connection was lost. If this keeps happening, check the upload limits of your proxy.'));
    request.onabort = () => reject(new Error('Upload cancelled.'));
    onStart?.(request);
    request.send(body);
  });
}

$('upload-form').addEventListener('submit', async (event) => {
  event.preventDefault();
  const job = upload;
  const page = job.mode === 'create' ? $('upload-name').value.trim() : job.page;
  if (!page) {
    showError($('upload-error'), 'Enter an address for the page.');
    $('upload-name').focus();
    return;
  }
  if (job.mode === 'create' && state.pages.some((p) => p.name === page)) {
    showError($('upload-error'), 'This name is already taken. To update that page, open it on the shelf.');
    return;
  }
  showError($('upload-error'));
  $('upload-submit').disabled = true;
  $('upload-progress').hidden = false;
  $('upload-progress').value = 0;
  try {
    await sendUpload({
      page,
      mode: job.mode,
      items: job.items,
      dir: job.mode === 'merge' ? $('upload-dir').value : '',
      unpack: willUnpack(),
      onStart: (request) => (job.request = request),
      onProgress: (value) => ($('upload-progress').value = value),
    });
    job.request = null;
    $('upload-dialog').close();
    await refresh();
    if (job.mode === 'create' && state.pages.some((p) => p.name === page)) openPage(page);
    toast(UPLOAD[job.mode].done);
  } catch (error) {
    job.request = null;
    showError($('upload-error'), error.message);
  } finally {
    $('upload-submit').disabled = false;
    $('upload-progress').hidden = true;
  }
});

$('upload-dialog').addEventListener('close', () => upload?.request?.abort());

// Start

$('add-page').addEventListener('click', () => openUpload('create'));
$('search').addEventListener('input', renderPages);
$('sign-out').addEventListener('click', async () => {
  await api('POST', 'logout').catch(() => {});
  location.reload();
});

loadPages().catch((error) => toast(error.message));
