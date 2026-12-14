"use strict";

// gitcue browse: a single page app over the server's /_/api endpoints.
// Page URLs are /<repo>/-/<path>, so every file, folder and line has one.

const $ = (id) => document.getElementById(id);
const isMac = /Mac/.test(navigator.platform);
const shortcut = (keys) => (isMac ? "⌘" : "Ctrl+") + keys;

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (value === undefined || value === null || value === false) continue;
    if (key === "class") node.className = value;
    else if (key === "dataset") Object.assign(node.dataset, value);
    else if (key.startsWith("on")) node.addEventListener(key.slice(2), value);
    else node.setAttribute(key, value === true ? "" : value);
  }
  node.append(...children.filter((c) => c !== null && c !== undefined));
  return node;
}

const state = {
  repos: null,
  repo: null,
  tree: null,
  finderPaths: [],
  expanded: new Set(),
  path: "",
  nav: 0,
  // status is the repo's GitHub page and uncommitted changes; changedDirs
  // maps each folder holding a change to the change shown on it.
  status: { github: "", ref: "", changes: {} },
  changedDirs: new Map(),
  // view is the file on screen, with its blame once a line is clicked.
  view: null,
};

// ---- URLs and routing ----

const encodeSegments = (p) => p.split("/").map(encodeURIComponent).join("/");
const decodeSegments = (p) => p.split("/").map(decodeURIComponent).join("/");
const repoURL = (repo) => "/" + encodeSegments(repo) + "/-/";
const fileURL = (repo, path) => repoURL(repo) + encodeSegments(path);
const dirURL = (repo, path) => (path ? fileURL(repo, path) + "/" : repoURL(repo));
const rawURL = (repo, path) => "/_/api/raw?" + new URLSearchParams({ repo, path });

function parseRoute() {
  const p = location.pathname;
  if (p === "/") return { repo: null, path: "" };
  const i = p.indexOf("/-/");
  const repoPart = i < 0 ? p.slice(1).replace(/\/$/, "") : p.slice(1, i);
  const pathPart = i < 0 ? "" : p.slice(i + 3);
  try {
    return { repo: decodeSegments(repoPart), path: decodeSegments(pathPart) };
  } catch {
    return { repo: null, path: "" };
  }
}

function navigate(url, replace = false) {
  if (replace) history.replaceState(null, "", url);
  else history.pushState(null, "", url);
  route();
}

// keepClearOf makes scrolling to a heading or line stop below the page's
// sticky header, as tall as it grows, instead of underneath it.
const headSize = new ResizeObserver(([entry]) => {
  $("content").style.scrollPaddingTop = `${entry.target.offsetHeight}px`;
});

function keepClearOf(head) {
  headSize.disconnect();
  headSize.observe(head);
}

async function route() {
  hideCard();
  const r = parseRoute();
  try {
    if (!r.repo) return await showHome();
    if (r.repo !== state.repo && !(await openRepo(r.repo))) return;
    state.path = r.path.replace(/\/$/, "");
    if (r.path === "" || r.path.endsWith("/") || findDir(state.path)) await showDir(state.path);
    else await showFile(state.path);
  } catch (e) {
    showError(e);
  }
}

// ---- Access token ----
// gitcue browse prints a URL with the token in its fragment. The page keeps
// the token in its own storage, which browsers keep apart by port, and sends
// it with every API request.

const tokenKey = "gitcue-browse-token";
let tokenInMemory = "";

function takeToken() {
  const m = location.hash.match(/^#token=([0-9a-f]{64})$/);
  if (!m) return;
  tokenInMemory = m[1];
  try {
    localStorage.setItem(tokenKey, m[1]);
  } catch {
    // Storage can be off, as in a private window: the token lasts this visit.
  }
  history.replaceState(null, "", location.pathname + location.search);
}

function token() {
  try {
    return localStorage.getItem(tokenKey) || tokenInMemory;
  } catch {
    return tokenInMemory;
  }
}

const authHeaders = () => ({ Authorization: `Bearer ${token()}` });

class NoTokenError extends Error {
  constructor() {
    super("This browser doesn't have gitcue browse's access token.");
  }
}

// showTokenHelp gives the command that prints the URL with the token, with
// a button to copy the command.
function showTokenHelp() {
  const port = location.port || "80";
  const command = port === "7070" ? "gitcue browse --url" : `gitcue browse --url --addr :${port}`;
  const copy = el("button", { type: "button" }, "Copy");
  copy.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(command);
      copy.textContent = "Copied";
    } catch {
      copy.textContent = "Select the command to copy it";
    }
    setTimeout(() => (copy.textContent = "Copy"), 2000);
  });
  $("content").replaceChildren(
    el(
      "div",
      { class: "page token-help" },
      el("h1", {}, "Access token needed"),
      el("p", {}, "This browser doesn't have gitcue browse's access token yet. Run this command where gitcue browse is running, then open the URL the command prints:"),
      el("div", { class: "command" }, el("code", {}, command), copy),
    ),
  );
}

// apiFetch calls one of the server's endpoints, turning a failure into an
// Error with the server's message.
async function apiFetch(endpoint, params, signal) {
  const res = await fetch(`/_/api/${endpoint}?` + new URLSearchParams(params), { signal, headers: authHeaders() });
  if (res.ok) return res;
  if (res.status === 401) throw new NoTokenError();
  const type = res.headers.get("Content-Type") || "";
  const message = type.includes("json") ? (await res.json()).error : await res.text();
  throw new Error(message || res.statusText);
}

async function api(endpoint, params, signal) {
  return (await apiFetch(endpoint, params, signal)).json();
}

// loadImage shows one of the repo's images. An <img> can't send the token,
// so the image is fetched and shown from a blob: URL.
async function loadImage(img, url) {
  try {
    const res = await fetch(url, { headers: authHeaders() });
    if (!res.ok) return;
    const src = URL.createObjectURL(await res.blob());
    img.addEventListener("load", () => URL.revokeObjectURL(src), { once: true });
    img.src = src;
  } catch {
    // A missing image leaves the alt text showing.
  }
}

function showError(e) {
  if (e instanceof NoTokenError) showTokenHelp();
  else showMessage(e.message);
}

function showMessage(text) {
  $("content").replaceChildren(el("p", { class: "message" }, text));
}

function formatSize(n) {
  if (n < 1024) return `${n} bytes`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

// ---- Home: the repo picker ----

async function loadRepos() {
  state.repos = (await api("repos", {})).repos;
}

// setRepoChrome shows the sidebar and repo buttons for an open repo, or
// hides them on the home page.
function setRepoChrome(repo) {
  for (const id of ["side", "open-finder", "reload"]) $(id).hidden = !repo;
  $("repo-name").textContent = !repo ? "" : repo.branch ? `${repo.name} · ${repo.branch}` : repo.name;
}

async function showHome() {
  state.repo = null;
  document.title = "gitcue browse";
  setRepoChrome(null);
  await loadRepos();

  const mains = state.repos.filter((r) => !r.worktreeOf);
  const cards = mains.map((main) => repoCard(main, state.repos.filter((r) => r.worktreeOf === main.name)));
  const count = (n, one, many) => `${n} ${n === 1 ? one : many}`;
  const summary = `${count(mains.length, "repo", "repos")} · ${count(state.repos.length - mains.length, "worktree", "worktrees")}`;

  const filter = el("input", { type: "search", class: "repo-filter", placeholder: "Filter repos, worktrees and branches", autocomplete: "off", spellcheck: "false" });
  const none = el("p", { class: "message", hidden: true }, "No repo, worktree or branch matches the filter.");
  filter.addEventListener("input", () => {
    const q = filter.value.trim().toLowerCase();
    let shown = 0;
    for (const card of cards) shown += filterCard(card, q) ? 1 : 0;
    none.hidden = shown > 0;
  });
  filter.addEventListener("keydown", (e) => {
    if (e.key !== "Enter") return;
    const first = $("content").querySelector(".repo-card:not([hidden]) a.tree-link.match");
    if (first) navigate(first.getAttribute("href"));
  });

  const page = el(
    "div",
    { class: "page home-page" },
    el("div", { class: "home-head" }, el("h1", {}, "Repos"), el("span", { class: "meta" }, summary)),
  );
  if (state.repos.length) page.append(filter, el("div", { class: "repo-cards" }, ...cards), none);
  else page.append(el("p", { class: "message" }, "No git repos in this folder."));
  $("content").replaceChildren(page);
  filter.focus();
  showUncommitted();
}

// showUncommitted marks each tree on the repo list with its count of
// uncommitted changes, one request per tree so a slow repo delays only its
// own mark.
function showUncommitted() {
  lastRefresh = Date.now();
  for (const link of document.querySelectorAll(".home-page a.tree-link")) {
    api("uncommitted", { repo: link.dataset.repo })
      .then(({ count }) => {
        const mark = count ? el("span", { class: "uncommitted", title: "Changes not committed yet" }, `${count} uncommitted`) : null;
        link.querySelector(".uncommitted")?.remove();
        if (mark) link.querySelector(".tree-line").insertBefore(mark, link.querySelector(".when"));
      })
      .catch(() => {});
  }
}

// repoCard shows a repo and its worktrees, each a link with its branch and
// latest commit.
function repoCard(main, trees) {
  const card = el("section", { class: "repo-card" }, treeLink(main, main.name, true));
  if (trees.length) {
    card.append(el("div", { class: "worktrees" }, ...trees.map((t) => treeLink(t, t.name.split(/[/@]/).pop(), false))));
  }
  return card;
}

function treeLink(repo, label, isMain) {
  // A worktree's branch is usually named after its folder, so it's only
  // shown when the two differ.
  const showBranch = repo.branch && (isMain || repo.branch !== label);
  const usual = ["main", "master"].includes(repo.branch);
  const link = el(
    "a",
    { class: "tree-link" + (isMain ? " main" : ""), href: repoURL(repo.name), dataset: { repo: repo.name, search: `${repo.name} ${repo.branch}`.toLowerCase() } },
    el(
      "span",
      { class: "tree-line" },
      el("span", { class: "tree-name" }, label),
      showBranch ? el("span", { class: "branch-pill" + (usual ? "" : " unusual") }, repo.branch) : null,
      repo.commitTime ? el("span", { class: "when", title: new Date(repo.commitTime * 1000).toLocaleString() }, timeAgo(repo.commitTime)) : null,
    ),
    repo.commitSubject ? el("span", { class: "subject" }, repo.commitSubject) : null,
  );
  return link;
}

// filterCard marks the card's links that match q and hides the worktrees
// that don't. The repo's own link stays while any of its worktrees match.
function filterCard(card, q) {
  const links = [...card.querySelectorAll("a.tree-link")];
  for (const link of links) link.classList.toggle("match", q === "" || link.dataset.search.includes(q));
  const [, ...trees] = links;
  for (const t of trees) t.hidden = !t.classList.contains("match");
  card.hidden = !links.some((link) => link.classList.contains("match"));
  return !card.hidden;
}

const relativeTime = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });

function timeAgo(unixSeconds) {
  const seconds = unixSeconds - Date.now() / 1000;
  const units = [
    ["year", 31536000],
    ["month", 2592000],
    ["week", 604800],
    ["day", 86400],
    ["hour", 3600],
    ["minute", 60],
  ];
  for (const [unit, size] of units) {
    if (Math.abs(seconds) >= size) return relativeTime.format(Math.round(seconds / size), unit);
  }
  return "just now";
}

// ---- Opening a repo ----

// openRepo makes name the current repo, and reports whether it still is once
// its files have loaded, since a later navigation can open another meanwhile.
async function openRepo(name) {
  if (!state.repos) await loadRepos();
  let repo = state.repos.find((r) => r.name === name);
  if (!repo) {
    await loadRepos();
    repo = state.repos.find((r) => r.name === name);
  }
  if (!repo) {
    state.repo = null;
    showMessage(`There's no repo called ${name}.`);
    return false;
  }
  state.repo = name;
  state.expanded = new Set();
  resetSearch();
  const loaded = await loadRepo(name);
  if (state.repo !== name) return false;
  showRepo(loaded);
  lastRefresh = Date.now();
  setRepoChrome(repo);
  return true;
}

// loadRepo fetches a repo's files and asks git which have changed. The tree
// only marks the changes, so a failed status leaves it unmarked.
async function loadRepo(name) {
  const [files, status] = await Promise.all([
    api("files", { repo: name }),
    api("status", { repo: name }).catch(() => ({ github: "", ref: "", changes: {} })),
  ]);
  return { files, status };
}

function showRepo({ files: { files, ignored, ignoredDirs }, status }) {
  state.tree = buildTree(files, ignored, ignoredDirs);
  state.finderPaths = [...files, ...ignored];
  state.status = status;
  state.changedDirs = new Map();
  for (const [path, change] of Object.entries(state.status.changes)) {
    const parts = path.split("/");
    for (let i = 1; i < parts.length; i++) {
      const dir = parts.slice(0, i).join("/");
      if (state.changedDirs.get(dir) !== "M") state.changedDirs.set(dir, change === "M" ? "M" : "U");
    }
  }
}

async function reloadFiles() {
  const button = $("reload");
  button.disabled = true;
  try {
    await refreshRepo();
  } catch (e) {
    showError(e);
  } finally {
    button.disabled = false;
  }
}

// refreshRepo asks git again for the files and their changes, then shows the
// page again where it was, with the blamed line still blamed, unless you've
// moved to another page meanwhile.
async function refreshRepo() {
  lastRefresh = Date.now();
  const name = state.repo;
  const href = location.href;
  const top = $("content").scrollTop;
  const left = document.querySelector(".source")?.scrollLeft || 0;
  const current = document.querySelector(".line.current");
  const blamed = current && lineNumber(current);
  const loaded = await loadRepo(name);
  if (state.repo !== name || location.href !== href) return;
  showRepo(loaded);
  await route();
  if (location.href !== href) return;
  $("content").scrollTop = top;
  const source = document.querySelector(".source");
  if (source) source.scrollLeft = left;
  const line = blamed && $(`L${blamed}`)?.parentElement;
  if (line) showBlame(line);
}

let lastRefresh = 0;

// refreshOnReturn refreshes the repo, or the repo list's uncommitted counts,
// when you come back to the tab, unless a dialog or menu is open.
function refreshOnReturn() {
  if (document.hidden || Date.now() - lastRefresh < 2000) return;
  if ($("finder").open || document.querySelector(":popover-open")) return;
  if (state.repo) refreshRepo().catch(showError);
  else if (document.querySelector(".home-page")) showUncommitted();
}

// ---- File tree ----

function newDir(name, path, ignored = false, lazy = false) {
  return { name, path, dirs: new Map(), files: [], ignored, lazy, loading: false };
}

// buildTree nests the file lists into folders, sorted once here. A wholly
// ignored folder's contents load only when the folder is expanded.
function buildTree(files, ignored, ignoredDirs) {
  const root = newDir("", "");
  const parentOf = (path) => {
    let node = root;
    for (const name of path.split("/").slice(0, -1)) {
      let child = node.dirs.get(name);
      if (!child) {
        child = newDir(name, node.path ? `${node.path}/${name}` : name);
        node.dirs.set(name, child);
      }
      node = child;
    }
    return node;
  };
  const baseName = (path) => path.slice(path.lastIndexOf("/") + 1);
  for (const p of files) parentOf(p).files.push({ name: baseName(p), path: p, ignored: false });
  for (const p of ignored) parentOf(p).files.push({ name: baseName(p), path: p, ignored: true });
  for (const p of ignoredDirs) {
    const parent = parentOf(p);
    if (!parent.dirs.has(baseName(p))) parent.dirs.set(baseName(p), newDir(baseName(p), p, true, true));
  }
  sortTree(root);
  markIgnored(root);
  return root;
}

function sortTree(node) {
  node.dirs = new Map([...node.dirs.entries()].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)));
  node.files.sort(byName);
  node.dirs.forEach(sortTree);
}

// markIgnored dims folders that hold nothing but ignored files.
function markIgnored(node) {
  let all = node.files.every((f) => f.ignored);
  for (const d of node.dirs.values()) {
    if (!markIgnored(d)) all = false;
  }
  if (node.dirs.size || node.files.length) node.ignored = node.ignored || all;
  return node.ignored;
}

function findDir(path) {
  if (!state.tree) return null;
  if (path === "") return state.tree;
  let node = state.tree;
  for (const name of path.split("/")) {
    node = node.dirs.get(name);
    if (!node) return null;
  }
  return node;
}

async function loadDir(node) {
  if (!node.lazy || node.loading) return;
  node.loading = true;
  try {
    // The server sends folders first, each group sorted by name.
    const data = await api("dir", { repo: state.repo, path: node.path });
    for (const e of data.entries) {
      const path = `${node.path}/${e.name}`;
      if (e.dir) node.dirs.set(e.name, newDir(e.name, path, true, true));
      else node.files.push({ name: e.name, path, ignored: true });
    }
    node.lazy = false;
  } finally {
    node.loading = false;
  }
}

// expandTo opens every folder above path, loading ignored folders on the way.
async function expandTo(path, includeSelf = false) {
  const parts = path.split("/");
  const upTo = includeSelf ? parts.length : parts.length - 1;
  let node = state.tree;
  for (let i = 0; i < upTo && node; i++) {
    if (node.lazy) await loadDir(node);
    node = node.dirs.get(parts[i]);
    if (node) state.expanded.add(node.path);
  }
  if (node && node.lazy) await loadDir(node);
}

const byName = (a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);

const changeNames = { M: "Modified", A: "Added", U: "Untracked" };

function renderTree() {
  $("tree").replaceChildren(...renderChildren(state.tree, 0));
  const selected = $("tree").querySelector(".row.selected");
  if (selected) selected.scrollIntoView({ block: "nearest" });
}

function renderChildren(node, depth) {
  const items = [...node.dirs.values()].map((d) => renderDir(d, depth));
  for (const f of node.files) {
    const change = state.status.changes[f.path];
    const cls = "row" + (f.path === state.path ? " selected" : "") + (change ? ` change-${change}` : "");
    items.push(
      el(
        "li",
        { class: f.ignored ? "ignored" : "" },
        el(
          "a",
          { class: cls, href: fileURL(state.repo, f.path), style: `--depth:${depth}`, title: change ? changeNames[change] : null },
          el("span", { class: "twisty" }),
          el("span", { class: "name" }, f.name),
          change ? el("span", { class: "git-mark" }, change) : null,
        ),
      ),
    );
  }
  return items;
}

function renderDir(d, depth) {
  const open = state.expanded.has(d.path);
  const change = state.changedDirs.get(d.path);
  const li = el(
    "li",
    { class: d.ignored ? "ignored" : "" },
    el(
      "button",
      {
        type: "button",
        class: "row" + (d.path === state.path ? " selected" : "") + (change ? ` change-${change}` : ""),
        style: `--depth:${depth}`,
        "aria-expanded": String(open),
        title: change ? "Holds changes not committed yet" : null,
        onclick: () => toggleDir(d),
      },
      el("span", { class: "twisty" }),
      el("span", { class: "name" }, d.name),
      change ? el("span", { class: "git-dot" }) : null,
    ),
  );
  if (!open) return li;
  if (d.lazy) {
    if (!d.loading) loadDir(d).then(renderTree, (e) => showError(e));
    li.append(el("div", { class: "note", style: `--depth:${depth + 1}` }, "Loading…"));
    return li;
  }
  const children = renderChildren(d, depth + 1);
  li.append(children.length ? el("ul", { style: `--depth:${depth + 1}` }, ...children) : el("div", { class: "note", style: `--depth:${depth + 1}` }, "Empty"));
  return li;
}

function toggleDir(d) {
  if (state.expanded.has(d.path)) state.expanded.delete(d.path);
  else state.expanded.add(d.path);
  renderTree();
}

// ---- Folder and file pages ----

function crumbs(path, isDir) {
  const nav = el("nav", { class: "crumbs" }, el("a", { href: repoURL(state.repo) }, state.repo));
  const parts = path ? path.split("/") : [];
  parts.forEach((name, i) => {
    const sub = parts.slice(0, i + 1).join("/");
    const last = i === parts.length - 1;
    nav.append(" / ", last && !isDir ? el("span", {}, name) : el("a", { href: dirURL(state.repo, sub) }, name));
  });
  return nav;
}

async function showDir(path) {
  const nav = ++state.nav;
  const node = findDir(path);
  if (!node) return showMessage(`There's no folder ${path} in ${state.repo}.`);
  if (path) await expandTo(path, true);
  if (nav !== state.nav) return;
  renderTree();
  document.title = `${path || state.repo} · gitcue browse`;

  // The file tree already lists the folder, so the page shows its README.
  const head = el("div", { class: "file-head" }, el("div", { class: "head-row" }, crumbs(path, true), el("span", { class: "meta" }, folderSummary(node))));
  keepClearOf(head);
  const page = el("div", {}, head);
  $("content").replaceChildren(page);
  $("content").scrollTop = 0;
  const hint = el("p", { class: "message" }, `Pick a file from the tree, press ${shortcut("P")} to go to a file, or ${shortcut("⇧F")} to search.`);

  const readme = node.files.find((f) => /^readme\.(md|markdown)$/i.test(f.name));
  let v = null;
  if (readme) {
    try {
      v = await api("file", { repo: state.repo, path: readme.path });
    } catch {
      // A README that can't be shown leaves the hint on its own.
    }
  }
  if (nav !== state.nav) return;
  page.append(v?.preview ? previewBody(v) : hint);
}

function folderSummary(node) {
  const count = (n, one, many) => `${n.toLocaleString()} ${n === 1 ? one : many}`;
  return `${count(node.dirs.size, "folder", "folders")} · ${count(node.files.length, "file", "files")}`;
}

async function showFile(path) {
  const nav = ++state.nav;
  await expandTo(path);
  if (nav !== state.nav) return;
  renderTree();
  document.title = `${path.split("/").pop()} · ${state.repo}`;
  let v;
  try {
    v = await api("file", { repo: state.repo, path, view: viewMode() === "preview" ? "preview" : "source" });
  } catch (e) {
    if (nav === state.nav) showError(e);
    return;
  }
  if (nav !== state.nav) return;
  rememberFile(v.path);
  renderFile(v);
}

// viewMode is the URL's ?view: "source", "changes", or "preview", which a
// file that isn't Markdown shows as its source.
function viewMode() {
  const view = new URLSearchParams(location.search).get("view");
  return view === "source" || view === "changes" ? view : "preview";
}

const commitParam = () => new URLSearchParams(location.search).get("commit");

function renderFile(v) {
  state.view = { path: v.path, blame: null };
  const mode = viewMode();
  const commit = mode === "changes" ? commitParam() : null;
  const actions = el("span", { class: "actions" });
  const lastCommit = el("div", { class: "last-commit", hidden: true });
  const head = el(
    "div",
    { class: "file-head" },
    el("div", { class: "head-row" }, crumbs(v.path, false), el("span", { class: "meta" }, formatSize(v.size)), actions),
    lastCommit,
  );
  keepClearOf(head);

  const page = el("div", {}, head);
  if (mode !== "changes") {
    if (v.cut === "start") {
      page.append(el("p", { class: "notice" }, `Showing the end of this log, from line ${v.firstLine.toLocaleString()}.`));
    } else if (v.cut === "end") {
      page.append(el("p", { class: "notice" }, "This file is large, so only its start is shown."));
    }
  }

  const changed = Boolean(state.status.changes[v.path]);
  if (mode === "changes") {
    page.append(changesView(v.path, commit));
  } else if (v.kind === "image") {
    const img = el("img", { alt: v.path });
    loadImage(img, rawURL(state.repo, v.path));
    page.append(el("div", { class: "image-view" }, img));
  } else if (v.kind === "binary") {
    page.append(el("p", { class: "message" }, "This is a binary file."));
  } else if (v.preview) {
    const body = previewBody(v);
    const headings = [...body.querySelectorAll("h1[id], h2[id], h3[id], h4[id]")];
    if (headings.length > 1) {
      const items = headings.map((h) => ({ label: h.textContent, depth: Number(h.tagName[1]) - 1, onSelect: () => (location.hash = h.id) }));
      actions.append(...menu("outline-menu", "Outline", items));
    }
    page.append(body);
  } else {
    page.append(renderSource(v, changed));
    actions.append(wrapButton());
  }

  // The view toggle offers Preview for Markdown, Source for text, and
  // Changes for a file with uncommitted changes or a commit picked from
  // its history.
  const views = [];
  if (v.kind === "markdown") views.push(["preview", "Preview"]);
  if (v.kind === "markdown" || v.kind === "text") views.push(["source", "Source"]);
  if (changed || commit) views.push(["changes", "Changes"]);
  const current = mode === "changes" ? "changes" : v.preview ? "preview" : "source";
  if (views.length > 1) {
    const toggle = ([name, label]) =>
      el("button", { type: "button", "aria-pressed": String(current === name), onclick: () => setViewMode(name) }, label);
    actions.append(el("span", { class: "view-toggle" }, ...views.map(toggle)));
  }
  actions.append(...historyMenu(v.path), ...copyMenu(v.path));

  $("content").replaceChildren(page);
  $("content").scrollTop = 0;
  showTarget();
  showLastCommit(v.path, lastCommit, state.view);
}

function renderSource(v, changed) {
  const source = el("div", { class: "source" + (wrapLines() ? " wrap" : "") });
  source.innerHTML = v.html;
  addIndentGuides(source);
  source.addEventListener("click", clickSource);
  if (changed && state.status.changes[v.path] !== "U") {
    const view = state.view;
    api("diff", { repo: state.repo, path: v.path })
      .then((d) => state.view === view && markChanges(source, d))
      .catch(() => {});
  }
  return source;
}

// markChanges puts VS Code's change bars beside the lines changed since the
// last commit: green for added lines, blue for changed ones, and a red
// marker where lines were deleted.
function markChanges(source, d) {
  const line = (n) => source.querySelector(`#L${n}`)?.parentElement;
  const mark = (n, cls) => line(n)?.classList.add(cls);
  for (const h of d.hunks) {
    let next = Number(h.header.match(/\+(\d+)/)?.[1] || 1);
    let removed = 0;
    let added = [];
    const flush = () => {
      for (const n of added) mark(n, removed ? "chg-modified" : "chg-added");
      if (removed && !added.length) {
        if (line(next)) mark(next, "chg-deleted");
        else mark(next - 1, "chg-deleted-below");
      }
      removed = 0;
      added = [];
    };
    for (const l of h.lines) {
      if (l.kind === "removed") {
        removed++;
      } else if (l.kind === "added") {
        added.push(l.new);
        next = l.new + 1;
      } else if (l.kind === "context") {
        flush();
        next = l.new + 1;
      }
    }
    flush();
  }
}

// changesView shows a file's uncommitted changes, or the ones a commit made.
function changesView(path, hash) {
  const box = el("div", {}, el("p", { class: "message" }, "Loading the changes…"));
  const view = state.view;
  (async () => {
    const params = { repo: state.repo, path };
    if (hash) params.commit = hash;
    let d;
    try {
      d = await api("diff", params);
    } catch (e) {
      if (state.view === view) box.replaceChildren(el("p", { class: "message" }, e.message));
      return;
    }
    if (state.view !== view) return;
    const parts = [];
    if (hash) parts.push(await commitNotice(path, hash));
    if (d.binary) parts.push(el("p", { class: "message" }, "This is a binary file, so there are no lines to show."));
    else if (!d.hunks.length) parts.push(el("p", { class: "message" }, hash ? "This commit didn't change this file." : "No changes since the last commit."));
    else parts.push(renderDiff(d, path, !hash));
    if (d.cut) parts.push(el("p", { class: "notice" }, "This diff is long, so only its start is shown."));
    if (state.view === view) box.replaceChildren(...parts);
  })();
  return box;
}

async function commitNotice(path, hash) {
  const c = await commitDetails(hash);
  const back = el("a", { href: fileURL(state.repo, path) + "?view=changes" }, "the uncommitted changes");
  const file = el("a", { href: fileURL(state.repo, path) }, "the file");
  const what = c ? [el("strong", {}, ...linkIssues(c.subject)), `, by ${c.you ? "you" : c.author}, ${timeAgo(c.time)}`] : [hash.slice(0, 7)];
  const changed = Boolean(state.status.changes[path]);
  const notice = el("p", { class: "notice" }, "This file's changes in ", ...what, ". Back to ", changed ? back : null, changed ? " or " : null, file, ".");
  if (c) hoverCard(notice.querySelector("strong"), c);
  return notice;
}

// renderDiff shows hunks with both sides' line numbers. For uncommitted
// changes, a new line's number links to the line in the file.
function renderDiff(d, path, linkLines) {
  const box = el("div", { class: "diff chroma" });
  const sourceURL = fileURL(state.repo, path) + (/\.(md|markdown)$/i.test(path) ? "?view=source" : "");
  for (const h of d.hunks) {
    box.append(el("div", { class: "hunk-head" }, h.header));
    for (const l of h.lines) {
      const code = el("span", { class: "dcode" });
      code.innerHTML = l.html;
      const newNum = l.new && linkLines ? el("a", { class: "dn", href: `${sourceURL}#L${l.new}` }, String(l.new)) : el("span", { class: "dn" }, l.new ? String(l.new) : "");
      const sign = { added: "+", removed: "−", context: "", note: "" }[l.kind];
      box.append(el("div", { class: `dline ${l.kind}` }, el("span", { class: "dn" }, l.old ? String(l.old) : ""), newNum, el("span", { class: "sign" }, sign), code));
    }
  }
  return box;
}

// historyMenu lists the latest commits that changed the file, loaded when
// the menu first opens. Picking one shows what that commit changed.
function historyMenu(path) {
  let loaded = false;
  const [button, pop] = menu("history-menu", "History", []);
  pop.append(el("p", { class: "menu-note" }, "Loading…"));
  pop.addEventListener("beforetoggle", async (e) => {
    if (e.newState !== "open" || loaded) return;
    loaded = true;
    let commits = [];
    try {
      commits = (await api("history", { repo: state.repo, path })).commits;
    } catch {
      // An empty history says so below.
    }
    if (!commits.length) {
      pop.replaceChildren(el("p", { class: "menu-note" }, "No commits have changed this file yet."));
      return;
    }
    pop.replaceChildren(
      ...commits.map((c) => {
        const item = el(
          "button",
          { type: "button", role: "menuitem", class: "history-item" },
          el("span", { class: "history-subject" }, c.subject),
          el("span", { class: "history-meta" }, `${c.you ? "You" : c.author}, ${timeAgo(c.time)} · ${c.hash.slice(0, 7)}`),
        );
        item.addEventListener("click", () => {
          pop.hidePopover();
          navigate(`${fileURL(state.repo, path)}?view=changes&commit=${c.hash}`);
        });
        hoverCard(item, c);
        return item;
      }),
    );
  });
  return [button, pop];
}

const lineNumber = (line) => Number(line.querySelector(".ln").id.slice(1));

// clickSource shows who last changed the clicked line. A click on a line's
// number also selects the line, and a shift-click selects a range.
function clickSource(e) {
  const line = e.target.closest(".line");
  if (!line || e.target.closest(".blame")) return;
  if (e.target.closest("a.lnlinks")) {
    e.preventDefault();
    const n = lineNumber(line);
    const from = e.shiftKey ? lineRange()?.[0] : null;
    const [lo, hi] = from ? [Math.min(from, n), Math.max(from, n)] : [n, n];
    history.replaceState(null, "", location.pathname + location.search + (lo === hi ? `#L${lo}` : `#L${lo}-L${hi}`));
    showTarget(false);
  } else if (!getSelection().isCollapsed) {
    return;
  }
  showBlame(line);
}

// ---- Wrapping ----

const wrapKey = "gitcue-browse-wrap";

function wrapLines() {
  try {
    return localStorage.getItem(wrapKey) === "1";
  } catch {
    return false;
  }
}

function wrapButton() {
  const on = wrapLines();
  return el("button", { type: "button", id: "wrap", "aria-pressed": String(on), title: `Wrap long lines (${isMac ? "⌥" : "Alt+"}Z)`, onclick: toggleWrap }, "Wrap");
}

function toggleWrap() {
  const source = document.querySelector(".source");
  if (!source) return;
  const on = !source.classList.contains("wrap");
  source.classList.toggle("wrap", on);
  $("wrap")?.setAttribute("aria-pressed", String(on));
  try {
    localStorage.setItem(wrapKey, on ? "1" : "0");
  } catch {
    // Without storage the setting lasts until the next file.
  }
}

// ---- Menus, copying and the toast ----

// menu returns a button and the popover menu it opens. Each item has a
// label, an onSelect and, for an outline, a depth.
function menu(id, label, items) {
  const pop = el("div", { class: "menu", id, popover: "auto", role: "menu" });
  for (const item of items) {
    const onclick = () => {
      pop.hidePopover();
      item.onSelect();
    };
    pop.append(el("button", { type: "button", role: "menuitem", style: `--depth:${item.depth || 0}`, onclick }, item.label));
  }
  const button = el("button", { type: "button", class: "menu-button", popovertarget: id, "aria-haspopup": "menu" }, label);
  pop.addEventListener("beforetoggle", (e) => {
    if (e.newState !== "open") return;
    const r = button.getBoundingClientRect();
    pop.style.top = `${r.bottom + 4}px`;
    pop.style.right = `${Math.max(8, window.innerWidth - r.right)}px`;
    pop.style.maxHeight = `${window.innerHeight - r.bottom - 16}px`;
  });
  return [button, pop];
}

function copyMenu(path) {
  const items = [{ label: "Copy relative path", onSelect: () => copyText(path, path) }];
  if (state.status.github && state.status.ref) {
    items.push({ label: "Copy GitHub URL", onSelect: () => copyText(gitHubFileURL(path, lineRange()), "the GitHub URL") });
  }
  return menu("copy-menu", "Copy", items);
}

// gitHubFileURL links to the file on the branch GitHub has, with the
// selected lines. Markdown needs ?plain=1 for GitHub to show line numbers.
function gitHubFileURL(path, range) {
  let url = `${state.status.github}/blob/${encodeSegments(state.status.ref)}/${encodeSegments(path)}`;
  if (!range) return url;
  if (/\.(md|markdown)$/i.test(path)) url += "?plain=1";
  return url + (range[0] === range[1] ? `#L${range[0]}` : `#L${range[0]}-L${range[1]}`);
}

async function copyText(text, what) {
  try {
    await navigator.clipboard.writeText(text);
    toast(`Copied ${what}`);
  } catch {
    toast("The browser didn't allow copying.");
  }
}

let toastTimer = null;

function toast(text) {
  const t = $("toast");
  t.textContent = text;
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (t.hidden = true), 2000);
}

// ---- Commits: blame, the file's last commit and the commit card ----

const uncommitted = "0000000000000000000000000000000000000000";
const longDate = (t) => new Date(t * 1000).toLocaleString(undefined, { dateStyle: "long", timeStyle: "short" });

// showBlame marks the line and shows who last changed it, as GitLens does.
async function showBlame(line) {
  for (const old of document.querySelectorAll(".line.current")) {
    old.classList.remove("current");
    old.querySelector(".blame")?.remove();
  }
  line.classList.add("current");
  const view = state.view;
  view.blame ||= api("blame", { repo: state.repo, path: view.path }).catch(() => null);
  const b = await view.blame;
  if (!b || state.view !== view || !line.classList.contains("current")) return;

  let c = null;
  let text;
  if (!b.committed) {
    text = state.status.changes[view.path] === "U" ? "You • Not committed yet" : "Not in git";
  } else {
    c = b.commits[b.lines[lineNumber(line) - 1]];
    if (!c) return;
    text = c.hash === uncommitted ? "You • Uncommitted changes" : `${c.you ? "You" : c.author}, ${timeAgo(c.time)} • ${c.subject}`;
  }
  const note = el("span", { class: "blame" }, text);
  if (c && c.hash !== uncommitted) hoverCard(note, c);
  line.append(note);
}

async function showLastCommit(path, holder, view) {
  let c = null;
  try {
    c = (await api("last-commit", { repo: state.repo, path })).commit;
  } catch {
    return;
  }
  if (state.view !== view) return;
  if (!c) {
    if (state.status.changes[path] !== "U") return;
    holder.replaceChildren("Not committed yet");
  } else {
    holder.replaceChildren(
      el("span", { class: "who" }, c.you ? "You" : c.author),
      ", ",
      el("span", { title: longDate(c.time) }, timeAgo(c.time)),
      " · ",
      ...linkIssues(c.subject),
    );
    if (state.status.github) holder.append(" · ", externalLink(`${state.status.github}/commit/${c.hash}`, c.hash.slice(0, 7), "hash"));
    hoverCard(holder, c);
  }
  holder.hidden = false;
}

function externalLink(href, text, cls) {
  return el("a", { href, class: cls, target: "_blank", rel: "noopener noreferrer" }, text);
}

// linkIssues returns text with each #123 linked to the issue or pull
// request on GitHub, matching the server's rule for commit bodies.
function linkIssues(text) {
  if (!state.status.github) return [text];
  const out = [];
  const re = /(^|[^\w&/#])(#(\d+))\b/g;
  let at = 0;
  for (let m; (m = re.exec(text)); ) {
    const start = m.index + m[1].length;
    out.push(text.slice(at, start), externalLink(`${state.status.github}/issues/${m[3]}`, m[2]));
    at = start + m[2].length;
  }
  out.push(text.slice(at));
  return out;
}

const commitBodies = new Map();
let cardTimer = null;
let cardHash = null;

// commitDetails fetches a commit with its rendered body, once per commit
// unless the fetch fails, so a later card can try again.
function commitDetails(hash) {
  const key = `${state.repo} ${hash}`;
  if (!commitBodies.has(key)) {
    commitBodies.set(key, api("commit", { repo: state.repo, hash }).catch(() => {
      commitBodies.delete(key);
      return null;
    }));
  }
  return commitBodies.get(key);
}

const cardOpen = () => $("commit-card").matches(":popover-open");

// hoverCard opens the commit's card while the pointer rests on target or
// on the card itself.
function hoverCard(target, c) {
  target.addEventListener("mouseenter", () => {
    clearTimeout(cardTimer);
    cardTimer = setTimeout(() => showCard(target, c), 300);
  });
  target.addEventListener("mouseleave", hideCardSoon);
}

function hideCardSoon() {
  clearTimeout(cardTimer);
  cardTimer = setTimeout(hideCard, 250);
}

function hideCard() {
  clearTimeout(cardTimer);
  if (cardOpen()) $("commit-card").hidePopover();
  cardHash = null;
}

async function showCard(target, c) {
  const card = $("commit-card");
  cardHash = c.hash;
  card.replaceChildren(...cardContent(c, null));
  // Showing the card again puts it above any menu that's open.
  if (cardOpen()) card.hidePopover();
  card.showPopover();
  placeCard(card, target);
  const full = await commitDetails(c.hash);
  if (cardHash !== c.hash || !cardOpen() || !full?.body) return;
  card.replaceChildren(...cardContent(c, full.body));
  placeCard(card, target);
}

// placeCard puts the card below target, or above it in the bottom half of
// the window. For an entry in a menu, it goes beside the menu instead.
function placeCard(card, target) {
  const r = target.getBoundingClientRect();
  const width = Math.min(640, window.innerWidth - 32);
  card.style.width = `${width}px`;
  const menu = target.closest(".menu")?.getBoundingClientRect();
  if (menu && menu.left - width - 8 >= 8) {
    card.style.left = `${menu.left - width - 8}px`;
    card.style.bottom = "";
    card.style.top = `${Math.max(8, Math.min(r.top, window.innerHeight - 200))}px`;
    card.style.maxHeight = `${window.innerHeight - 16 - Math.max(8, Math.min(r.top, window.innerHeight - 200))}px`;
    return;
  }
  card.style.left = `${Math.min(Math.max(16, r.left), window.innerWidth - width - 16)}px`;
  if (r.top > window.innerHeight / 2) {
    card.style.top = "";
    card.style.bottom = `${window.innerHeight - r.top + 6}px`;
    card.style.maxHeight = `${r.top - 22}px`;
  } else {
    card.style.bottom = "";
    card.style.top = `${r.bottom + 6}px`;
    card.style.maxHeight = `${window.innerHeight - r.bottom - 22}px`;
  }
}

function cardContent(c, bodyHTML) {
  const head = el(
    "div",
    { class: "card-head" },
    el("strong", {}, c.you ? "You" : c.author),
    c.you ? el("span", { class: "meta" }, ` (${c.author})`) : null,
    el("span", { class: "meta" }, ` · ${timeAgo(c.time)} (${longDate(c.time)})`),
  );
  const out = [head, el("div", { class: "card-subject" }, ...linkIssues(c.subject))];
  if (bodyHTML) {
    const template = document.createElement("template");
    template.innerHTML = bodyHTML;
    for (const a of template.content.querySelectorAll("a[href]")) {
      a.target = "_blank";
      a.rel = "noopener noreferrer";
    }
    const body = el("div", { class: "card-body markdown" });
    body.append(template.content);
    out.push(body);
  }
  const foot = el("div", { class: "card-foot" });
  if (state.status.github) foot.append(externalLink(`${state.status.github}/commit/${c.hash}`, `${c.hash.slice(0, 7)} on GitHub`), " · ");
  foot.append(el("button", { type: "button", onclick: () => copyText(c.hash, "the commit hash") }, "Copy hash"));
  out.push(foot);
  return out;
}

// ---- Recent files ----

const recentKey = "gitcue-browse-recent";

function readRecent() {
  try {
    return JSON.parse(localStorage.getItem(recentKey) || "{}");
  } catch {
    return {};
  }
}

function recentFiles() {
  return readRecent()[state.repo] || [];
}

function rememberFile(path) {
  const all = readRecent();
  all[state.repo] = [path, ...(all[state.repo] || []).filter((p) => p !== path)].slice(0, 20);
  try {
    localStorage.setItem(recentKey, JSON.stringify(all));
  } catch {
    // Without storage the finder just lists the repo's files.
  }
}

// ---- Occurrences ----

const escapeRegExp = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// highlightOccurrences marks every other place the selected text appears
// in the file, as VS Code does.
function highlightOccurrences() {
  if (!window.CSS?.highlights) return;
  CSS.highlights.delete("occurrence");
  const source = document.querySelector(".source");
  const sel = getSelection();
  if (!source || !sel.rangeCount || sel.isCollapsed || !source.contains(sel.getRangeAt(0).commonAncestorContainer)) return;
  const raw = sel.toString();
  const text = /^\s*\w+\s*$/.test(raw) ? raw.trim() : raw;
  if (!text.trim() || text.includes("\n") || text.length > 200) return;
  const re = new RegExp(/^\w+$/.test(text) ? `\\b${escapeRegExp(text)}\\b` : escapeRegExp(text), "g");

  const ranges = [];
  for (const cl of source.querySelectorAll(".cl")) {
    const lineText = cl.textContent;
    if (!lineText.includes(text)) continue;
    const nodes = [];
    const walker = document.createTreeWalker(cl, NodeFilter.SHOW_TEXT);
    for (let n, at = 0; (n = walker.nextNode()); at += n.length) nodes.push([n, at]);
    const point = (offset) => {
      let i = nodes.length - 1;
      while (i > 0 && nodes[i][1] > offset) i--;
      return [nodes[i][0], offset - nodes[i][1]];
    };
    for (const m of lineText.matchAll(re)) {
      const r = new Range();
      r.setStart(...point(m.index));
      r.setEnd(...point(m.index + text.length));
      ranges.push(r);
    }
    if (ranges.length > 5000) break;
  }
  if (ranges.length > 1) CSS.highlights.set("occurrence", new Highlight(...ranges));
}

// ---- Indent guides ----

const tabWidth = 4; // matches chroma's TabWidth on the server

function indentOf(text) {
  let cols = 0;
  for (const c of text) {
    if (c === " ") cols++;
    else if (c === "\t") cols += tabWidth - (cols % tabWidth);
    else return cols;
  }
  return null; // a blank line
}

// indentStep is the indent most often added from one line to the next, so
// odd steps such as the space before a doc comment's "*" don't count.
function indentStep(indents) {
  const counts = new Map();
  let prev = 0;
  for (const n of indents) {
    if (n === null) continue;
    const step = n - prev;
    if (step >= 2 && step <= 8) counts.set(step, (counts.get(step) || 0) + 1);
    prev = n;
  }
  let best = 0;
  let bestCount = 0;
  for (const [step, count] of counts) {
    if (count > bestCount) [best, bestCount] = [step, count];
  }
  return best;
}

// addIndentGuides draws a line at each indent level a line is indented
// past. A blank line takes the shallower of the lines around it.
function addIndentGuides(source) {
  const lines = [...source.querySelectorAll(".line")];
  const indents = lines.map((line) => indentOf(line.querySelector(".cl")?.textContent ?? ""));
  const step = indentStep(indents);
  if (!step) return;
  source.style.setProperty("--indent-step", `${step}ch`);

  const next = new Array(lines.length).fill(0);
  for (let i = lines.length - 1, after = 0; i >= 0; i--) {
    next[i] = after;
    if (indents[i] !== null) after = indents[i];
  }
  let before = 0;
  lines.forEach((line, i) => {
    const indent = indents[i] ?? Math.min(before, next[i]);
    if (indents[i] !== null) before = indents[i];
    const levels = Math.ceil(indent / step);
    if (levels > 0) line.style.setProperty("--levels", levels);
  });
}

function previewBody(v) {
  // A template's images don't load, so the repo's images can be swapped for
  // ones fetched with the token before the preview goes into the page.
  const template = document.createElement("template");
  template.innerHTML = v.preview;
  for (const img of template.content.querySelectorAll("img[src^='/_/api/raw?']")) {
    const url = img.getAttribute("src");
    img.removeAttribute("src");
    loadImage(img, url);
  }
  for (const a of template.content.querySelectorAll("a[href]")) {
    if (new URL(a.getAttribute("href"), location.href).origin !== location.origin) {
      a.target = "_blank";
      a.rel = "noreferrer noopener";
    }
  }
  for (const pre of template.content.querySelectorAll("pre")) {
    const block = el("div", { class: "code-block" });
    pre.replaceWith(block);
    const copy = el("button", { type: "button", class: "copy-code", title: "Copy the code" }, "Copy");
    copy.addEventListener("click", () => copyText(pre.textContent, "the code"));
    block.append(pre, copy);
  }
  const body = el("article", { class: "markdown" });
  body.append(template.content);
  return body;
}

function setViewMode(mode) {
  const url = new URL(location.href);
  if (mode === "preview") url.searchParams.delete("view");
  else url.searchParams.set("view", mode);
  url.searchParams.delete("commit");
  url.hash = "";
  navigate(url.pathname + url.search, true);
}

// lineRange returns the lines the URL's #L<n> or #L<n>-L<m> selects.
function lineRange() {
  const m = location.hash.match(/^#L(\d+)(?:-L(\d+))?$/);
  if (!m) return null;
  const a = Number(m[1]);
  const b = Number(m[2] || m[1]);
  return [Math.min(a, b), Math.max(a, b)];
}

// showTarget highlights the lines in the URL's fragment, or scrolls to a
// heading's anchor in rendered Markdown.
function showTarget(scroll = true) {
  for (const line of document.querySelectorAll(".line.hl")) line.classList.remove("hl");
  const range = lineRange();
  if (range) {
    const first = document.getElementById(`L${range[0]}`);
    for (let n = range[0]; n <= range[1]; n++) document.getElementById(`L${n}`)?.parentElement.classList.add("hl");
    if (scroll) first?.scrollIntoView({ block: "center" });
    return;
  }
  const id = decodeFragment(location.hash.slice(1));
  const target = id && document.getElementById(id);
  if (target && scroll) target.scrollIntoView({ block: "start" });
}

// decodeFragment decodes a #fragment, keeping one that isn't valid
// percent-encoding, such as #%E0, as it is.
function decodeFragment(fragment) {
  try {
    return decodeURIComponent(fragment);
  } catch {
    return fragment;
  }
}

// ---- Fuzzy file finder ----

let finderResults = [];
let finderActive = 0;

function openFinder() {
  if (!state.repo) return;
  $("finder-input").value = "";
  renderFinder();
  $("finder").showModal();
  $("finder-input").focus();
}

function isSubsequence(q, s) {
  let j = 0;
  for (const c of q) {
    j = s.indexOf(c, j);
    if (j < 0) return false;
    j++;
  }
  return true;
}

// wordStartBonus rewards a letter that starts a word: the first letter,
// one after a separator, or a capital after a lower-case letter.
function wordStartBonus(path, j, start) {
  if (j === start) return 8;
  const prev = path[j - 1];
  if ("/_-. ".includes(prev)) return 7;
  const c = path[j];
  if (c !== c.toLowerCase() && prev === prev.toLowerCase()) return 6;
  return 0;
}

// align finds the best placing of q's letters in lp from start onwards,
// scoring word starts and runs of consecutive letters, and returns the
// score with the matched positions, or null.
function align(q, path, lp, start) {
  const n = lp.length - start;
  const m = q.length;
  if (m > n) return null;
  const NONE = -1e9;
  const scores = [];
  const backs = [];
  for (let i = 0; i < m; i++) {
    const row = new Float64Array(n).fill(NONE);
    const back = new Int32Array(n).fill(-1);
    const above = scores[i - 1];
    let bestGap = NONE;
    let bestGapAt = -1;
    for (let j = 0; j < n; j++) {
      if (i > 0 && j >= 2 && above[j - 2] > bestGap) {
        bestGap = above[j - 2];
        bestGapAt = j - 2;
      }
      if (lp[start + j] !== q[i]) continue;
      const bonus = 1 + wordStartBonus(path, start + j, start);
      if (i === 0) {
        row[j] = bonus - j * 0.05;
        continue;
      }
      let best = NONE;
      let at = -1;
      if (j > 0 && above[j - 1] > NONE) {
        best = above[j - 1] + 6;
        at = j - 1;
      }
      if (bestGap > NONE && bestGap - 3 > best) {
        best = bestGap - 3;
        at = bestGapAt;
      }
      if (at < 0) continue;
      row[j] = best + bonus;
      back[j] = at;
    }
    scores.push(row);
    backs.push(back);
  }
  let end = -1;
  let score = NONE;
  scores[m - 1].forEach((v, j) => {
    if (v > score) {
      score = v;
      end = j;
    }
  });
  if (end < 0) return null;
  const pos = new Array(m);
  for (let i = m - 1, j = end; i >= 0; j = backs[i][j], i--) pos[i] = start + j;
  return { score, pos };
}

// fuzzy scores how well q matches path, preferring matches within the
// file's name. A query with a slash matches against the whole path.
function fuzzy(q, path) {
  const lp = path.toLowerCase();
  if (!isSubsequence(q, lp)) return null;
  const baseStart = lp.lastIndexOf("/") + 1;
  if (!q.includes("/")) {
    const m = align(q, path, lp, baseStart);
    if (m) {
      m.score += 20 + (lp.startsWith(q, baseStart) ? 15 : 0) - path.length * 0.02;
      return { path, ...m };
    }
  }
  const m = align(q, path, lp, 0);
  if (!m) return null;
  return { path, score: m.score - path.length * 0.02, pos: m.pos };
}

function renderFinder() {
  const q = $("finder-input").value.replace(/\s+/g, "").toLowerCase();
  if (!q) {
    const recent = recentFiles().filter((p) => p !== state.path);
    const seen = new Set(recent);
    const rest = state.finderPaths.filter((p) => !seen.has(p)).slice(0, Math.max(0, 50 - recent.length));
    finderResults = [...recent.map((path) => ({ path, pos: [], recent: true })), ...rest.map((path) => ({ path, pos: [] }))];
  } else {
    const found = [];
    for (const p of state.finderPaths) {
      const m = fuzzy(q, p);
      if (m) found.push(m);
    }
    found.sort((a, b) => b.score - a.score || a.path.length - b.path.length);
    finderResults = found.slice(0, 50);
  }
  finderActive = 0;
  const list = $("finder-list");
  if (!finderResults.length) {
    list.replaceChildren(el("li", { class: "empty" }, "No matching files"));
    return;
  }
  list.replaceChildren(
    ...finderResults.map((r, i) => {
      const baseStart = r.path.lastIndexOf("/") + 1;
      return el(
        "li",
        { class: i === 0 ? "active" : "", onmousedown: (e) => e.preventDefault(), onclick: () => finderOpen(i) },
        el("span", { class: "base" }, ...marked(r.path, baseStart, r.path.length, r.pos)),
        el("span", { class: "dir" }, ...marked(r.path, 0, Math.max(0, baseStart - 1), r.pos)),
        r.recent ? el("span", { class: "tag" }, "recently opened") : null,
      );
    }),
  );
}

// marked returns s[from:to] as text with the matched letters in <mark>.
function marked(s, from, to, pos) {
  const hits = new Set(pos);
  const out = [];
  let text = "";
  for (let i = from; i < to; i++) {
    if (hits.has(i)) {
      if (text) out.push(text);
      text = "";
      out.push(el("mark", {}, s[i]));
    } else {
      text += s[i];
    }
  }
  if (text) out.push(text);
  return out;
}

function finderMove(delta) {
  if (!finderResults.length) return;
  const items = $("finder-list").children;
  items[finderActive].classList.remove("active");
  finderActive = (finderActive + delta + finderResults.length) % finderResults.length;
  items[finderActive].classList.add("active");
  items[finderActive].scrollIntoView({ block: "nearest" });
}

function finderOpen(i) {
  const r = finderResults[i];
  if (!r) return;
  $("finder").close();
  navigate(fileURL(state.repo, r.path));
}

// ---- Search ----

let searchController = null;
let searchTimer = null;

function resetSearch() {
  searchController?.abort();
  $("search-input").value = "";
  $("search-results").replaceChildren();
  $("search-status").textContent = "";
}

function showTab(name) {
  const search = name === "search";
  $("tab-files").setAttribute("aria-selected", String(!search));
  $("tab-search").setAttribute("aria-selected", String(search));
  $("files-panel").hidden = search;
  $("search-panel").hidden = !search;
  if (search) {
    $("search-input").focus();
    $("search-input").select();
  }
}

function scheduleSearch() {
  // Each keystroke cancels the search before it straight away.
  searchController?.abort();
  clearTimeout(searchTimer);
  searchTimer = setTimeout(runSearch, 100);
}

async function runSearch() {
  const q = $("search-input").value;
  const status = $("search-status");
  const results = $("search-results");
  results.replaceChildren();
  if (q.length < 2) {
    status.textContent = q ? "Type at least 2 characters." : "";
    return;
  }
  const controller = new AbortController();
  searchController = controller;
  const pressed = (id) => ($(id).getAttribute("aria-pressed") === "true" ? "1" : "0");
  const params = {
    repo: state.repo,
    q,
    case: pressed("search-case"),
    regex: pressed("search-regex"),
    word: pressed("search-word"),
    include: $("search-include").value,
    exclude: $("search-exclude").value,
  };
  let files = 0;
  let matches = 0;
  status.textContent = "Searching…";
  try {
    const res = await apiFetch("search", params, controller.signal);
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffered = "";
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      buffered += decoder.decode(value, { stream: true });
      let nl;
      while ((nl = buffered.indexOf("\n")) >= 0) {
        const line = buffered.slice(0, nl);
        buffered = buffered.slice(nl + 1);
        if (!line) continue;
        const msg = JSON.parse(line);
        if (msg.done) {
          const summary = `${matches.toLocaleString()} ${matches === 1 ? "match" : "matches"} in ${files.toLocaleString()} ${files === 1 ? "file" : "files"}`;
          status.textContent = msg.limited ? `Showing the first ${summary}. Narrow the search to see the rest.` : summary + ". Logs aren't searched.";
          continue;
        }
        files++;
        matches += msg.matches.length;
        results.append(renderSearchFile(msg));
        status.textContent = `Searching… ${matches.toLocaleString()} so far`;
      }
    }
  } catch (e) {
    if (e.name !== "AbortError") status.textContent = e.message;
  }
}

function renderSearchFile(result) {
  const url = fileURL(state.repo, result.path);
  // A Markdown file opens rendered, which has no line numbers to jump to.
  const lineURL = /\.(md|markdown)$/i.test(result.path) ? `${url}?view=source` : url;
  const block = el("div", { class: "search-file" }, el("a", { class: "path", href: url }, result.path));
  for (const m of result.matches) {
    const text = el("span", { class: "text" });
    let at = 0;
    for (const [from, to] of m.ranges || []) {
      text.append(m.text.slice(at, from), el("mark", {}, m.text.slice(from, to)));
      at = to;
    }
    text.append(m.text.slice(at));
    block.append(el("a", { class: "hit", href: `${lineURL}#L${m.line}` }, el("span", { class: "num" }, String(m.line)), text));
  }
  return block;
}

function toggleOption(button) {
  const on = button.getAttribute("aria-pressed") !== "true";
  button.setAttribute("aria-pressed", String(on));
  scheduleSearch();
}

// ---- Resizable sidebar ----

const sideWidthKey = "gitcue-browse-side-width";
const defaultSideWidth = 300;
let sideWidth = defaultSideWidth;

// setSideWidth keeps the sidebar between 180px and leaving the code 320px,
// and remembers the width in this browser when save is set.
function setSideWidth(px, save = false) {
  const most = Math.max(180, window.innerWidth - 320);
  sideWidth = Math.round(Math.min(Math.max(px, 180), most));
  $("layout").style.setProperty("--side-width", `${sideWidth}px`);
  $("resizer").setAttribute("aria-valuenow", String(sideWidth));
  if (!save) return;
  try {
    localStorage.setItem(sideWidthKey, String(sideWidth));
  } catch {
    // Without storage the width lasts this visit.
  }
}

function initResizer() {
  let stored = NaN;
  try {
    stored = Number(localStorage.getItem(sideWidthKey));
  } catch {}
  setSideWidth(stored > 0 ? stored : defaultSideWidth);

  const handle = $("resizer");
  let dragging = false;
  handle.addEventListener("pointerdown", (e) => {
    e.preventDefault();
    handle.setPointerCapture(e.pointerId);
    dragging = true;
    document.body.classList.add("resizing");
  });
  handle.addEventListener("pointermove", (e) => {
    if (dragging) setSideWidth(e.clientX - $("layout").getBoundingClientRect().left);
  });
  const stop = () => {
    if (!dragging) return;
    dragging = false;
    document.body.classList.remove("resizing");
    setSideWidth(sideWidth, true);
  };
  handle.addEventListener("pointerup", stop);
  handle.addEventListener("pointercancel", stop);
  handle.addEventListener("dblclick", () => setSideWidth(defaultSideWidth, true));
  handle.addEventListener("keydown", (e) => {
    const step = { ArrowLeft: -16, ArrowRight: 16 }[e.key];
    if (!step) return;
    e.preventDefault();
    setSideWidth(sideWidth + step, true);
  });
}

// ---- Wiring ----

document.addEventListener("click", (e) => {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  const a = e.target.closest("a[href]");
  if (!a || a.target || a.hasAttribute("download")) return;
  const url = new URL(a.href, location.href);
  if (url.origin !== location.origin || url.pathname.startsWith("/_/")) return;
  if (url.pathname === location.pathname && url.search === location.search) return;
  e.preventDefault();
  navigate(url.pathname + url.search + url.hash);
});

document.addEventListener("keydown", (e) => {
  const mod = e.ctrlKey || e.metaKey;
  const key = e.key.toLowerCase();
  if (mod && !e.shiftKey && key === "p") {
    e.preventDefault();
    openFinder();
  } else if (mod && e.shiftKey && key === "f" && state.repo) {
    e.preventDefault();
    showTab("search");
  } else if (e.altKey && !mod && e.code === "KeyZ" && !e.target.closest("input, textarea")) {
    e.preventDefault();
    toggleWrap();
  }
});

let occurrenceFrame = 0;
document.addEventListener("selectionchange", () => {
  cancelAnimationFrame(occurrenceFrame);
  occurrenceFrame = requestAnimationFrame(highlightOccurrences);
});
$("commit-card").addEventListener("mouseenter", () => clearTimeout(cardTimer));
$("commit-card").addEventListener("mouseleave", hideCardSoon);

window.addEventListener("popstate", route);
document.addEventListener("visibilitychange", refreshOnReturn);
window.addEventListener("focus", refreshOnReturn);
window.addEventListener("hashchange", () => {
  if (!location.hash.startsWith("#token=")) return showTarget();
  takeToken();
  route();
});

$("open-finder").addEventListener("click", openFinder);
$("reload").addEventListener("click", reloadFiles);
$("tab-files").addEventListener("click", () => showTab("files"));
$("tab-search").addEventListener("click", () => showTab("search"));
$("search-input").addEventListener("input", scheduleSearch);
$("search-case").addEventListener("click", (e) => toggleOption(e.currentTarget));
$("search-regex").addEventListener("click", (e) => toggleOption(e.currentTarget));
$("search-word").addEventListener("click", (e) => toggleOption(e.currentTarget));
$("search-include").addEventListener("input", scheduleSearch);
$("search-exclude").addEventListener("input", scheduleSearch);
$("search-more").addEventListener("click", () => {
  const box = $("search-filters");
  box.hidden = !box.hidden;
  $("search-more").setAttribute("aria-expanded", String(!box.hidden));
  if (!box.hidden) $("search-include").focus();
});
$("finder-input").addEventListener("input", renderFinder);
$("finder-input").addEventListener("keydown", (e) => {
  if (e.key === "ArrowDown") {
    e.preventDefault();
    finderMove(1);
  } else if (e.key === "ArrowUp") {
    e.preventDefault();
    finderMove(-1);
  } else if (e.key === "Enter") {
    e.preventDefault();
    finderOpen(finderActive);
  }
});
$("finder").addEventListener("click", (e) => {
  if (e.target === e.currentTarget) e.currentTarget.close();
});

// Show Mac shortcuts on a Mac; the key handler accepts either.
if (isMac) {
  for (const kbd of document.querySelectorAll("kbd")) kbd.textContent = kbd.textContent.replace("Ctrl ", "⌘");
}

initResizer();
takeToken();
route();
