// The Apps page and the app menu of the top bar: the graphical programs of
// every VM in one place. A program is a catalog app installed in the VM,
// the VM's file manager, or a command the user opened before. Favorites,
// the recent list and the order are the window's own, kept by prefs.

import { backend, errorText, type CatalogApp, type Task, type VM } from "./api";
import { banner, button, empty, h, loading, menuButton, moreButton, type Child, type MenuItem } from "./dom";
import { t } from "./i18n";
import { icon } from "./icons";
import * as prefs from "./prefs";
import { data, nav, ready, touched } from "./store";
import { whenStopped } from "./theme";
import { appDialog, installDialog, readiness, runIn, startDialog, strong } from "./vms";

export interface AppEntry {
  // key is <vm>/<id> for a catalog app, <vm>/files, or <vm>/cmd:<command>.
  key: string;
  vm: string;
  kind: "catalog" | "files" | "command";
  id: string; // the catalog id, or the command
  name: string;
  // program is what the entry runs, for its icon: thunar, a catalog
  // app's command, or the first word of a command, without a path
  program: string;
}

// programOf is the name a command runs, as the daemon takes it.
export function programOf(command: string): string {
  const word = command.trim().split(/\s+/)[0] ?? "";
  return word.slice(word.lastIndexOf("/") + 1);
}
const programName = /^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$/;

// The icons of the VMs' programs, from their desktop entries in the
// guest, as data URLs. asked keeps what each VM was last asked in which
// state: one that comes up is asked again, as a stopped VM answers with
// what its guest showed last.
const icons = new Map<string, Record<string, string>>();
const asked = new Map<string, string>();

function readIcons(all: AppEntry[]): void {
  for (const vm of data.vms ?? []) {
    const programs = [...new Set(all.filter((e) => e.vm === vm.name).map((e) => e.program))].filter((p) => programName.test(p)).sort();
    const key = vm.state + " " + programs.join(",");
    if (programs.length === 0 || asked.get(vm.name) === key) {
      continue;
    }
    asked.set(vm.name, key);
    backend()
      .AppIcons(vm.name, programs)
      .then(
        (found) => {
          icons.set(vm.name, found);
          touched();
        },
        // an icon is decoration: the tile keeps its letter
        (e) => console.warn("icons of " + vm.name + ": " + errorText(e)),
      );
  }
}

// What the VMs have installed, read from the daemon, which keeps the list
// of a stopped VM too.
const installed = new Map<string, CatalogApp[]>();
const installedErrors = new Map<string, string>();
let reading: Promise<void> | null = null;

// The VMs the last read covered: a VM that came since is read too.
let readNames = "";

async function readInstalled(): Promise<void> {
  const names = (data.vms ?? []).map((vm) => vm.name);
  readNames = names.join(",");
  await Promise.all(
    names.map((name) =>
      backend()
        .InstalledApps(name)
        .then(
          (list) => {
            installed.set(name, list.filter((app) => app.window));
            installedErrors.delete(name);
          },
          (e) => installedErrors.set(name, errorText(e)),
        ),
    ),
  );
  for (const name of [...installed.keys()]) {
    if (!names.includes(name)) {
      installed.delete(name);
    }
  }
}

// reload reads the installed programs again, once at a time.
export function reload(): Promise<void> {
  reading ??= readInstalled().finally(() => {
    reading = null;
    loaded = true;
    touched();
  });
  return reading;
}
let loaded = false;

// The lists kept by prefs, as JSON arrays of keys.
function list(name: string): string[] {
  try {
    const v: unknown = JSON.parse(prefs.load(name) ?? "[]");
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : [];
  } catch {
    return [];
  }
}
const keep = (name: string, keys: string[]): void => prefs.save(name, keys.length === 0 ? null : JSON.stringify(keys));

const favorites = (): string[] => list("apps.favorites");
const recent = (): string[] => list("apps.recent");
const commands = (): string[] => list("apps.commands");
const recentKept = 8;

const commandKey = (vm: string, command: string): string => vm + "/cmd:" + command;

// entries lists every program of every VM, in the order the user gave.
export function entries(): AppEntry[] {
  const all: AppEntry[] = [];
  for (const vm of data.vms ?? []) {
    for (const app of installed.get(vm.name) ?? []) {
      all.push({ key: vm.name + "/" + app.id, vm: vm.name, kind: "catalog", id: app.id, name: app.name, program: programOf(app.start) });
    }
    all.push({ key: vm.name + "/files", vm: vm.name, kind: "files", id: "files", name: t.apps.files, program: "thunar" });
  }
  for (const key of commands()) {
    const [vm, command] = [key.slice(0, key.indexOf("/")), key.slice(key.indexOf("/cmd:") + 5)];
    if ((data.vms ?? []).some((v) => v.name === vm)) {
      all.push({ key, vm, kind: "command", id: command, name: command.split(/\s+/)[0], program: programOf(command) });
    }
  }
  const order = list("apps.order");
  const rank = (e: AppEntry): number => {
    const i = order.indexOf(e.key);
    return i < 0 ? order.length : i;
  };
  return all.map((e, i) => ({ e, i })).sort((a, b) => rank(a.e) - rank(b.e) || a.i - b.i).map(({ e }) => e);
}

function bumpRecent(key: string): void {
  keep("apps.recent", [key, ...recent().filter((k) => k !== key)].slice(0, recentKept));
}

function toggleFavorite(e: AppEntry): void {
  const now = favorites();
  keep("apps.favorites", now.includes(e.key) ? now.filter((k) => k !== e.key) : [...now, e.key]);
  touched();
}

function forget(e: AppEntry): void {
  keep("apps.commands", commands().filter((k) => k !== e.key));
  keep("apps.favorites", favorites().filter((k) => k !== e.key));
  keep("apps.recent", recent().filter((k) => k !== e.key));
  touched();
}

// move puts key before or after target in the named list ("order" or
// "favorites"); for the order, every program is ranked from what shows.
function move(name: "apps.order" | "apps.favorites", key: string, target: string, after: boolean): void {
  const keys = name === "apps.favorites" ? favorites() : entries().map((e) => e.key);
  const from = keys.indexOf(key);
  if (from < 0 || key === target) {
    return;
  }
  keys.splice(from, 1);
  const to = keys.indexOf(target);
  keys.splice(to < 0 ? keys.length : to + (after ? 1 : 0), 0, key);
  keep(name, keys);
  touched();
}

// opening holds the programs whose open runs, for their tiles.
const opening = new Set<string>();

function call(e: AppEntry, start: boolean): Promise<Task> {
  switch (e.kind) {
    case "catalog":
      return backend().RunCatalogApp(e.vm, e.id, start);
    case "files":
      return backend().OpenFiles(e.vm, start);
  }
  return backend().RunApp(e.vm, e.id, start);
}

// launch opens a program. A stopped VM starts first, or, as Settings may
// say, after the user agrees.
export function launch(e: AppEntry): void {
  toggleLauncher(false);
  const vm = data.vms?.find((v) => v.name === e.vm);
  const need = readiness(vm);
  const go = (): void => {
    bumpRecent(e.key);
    opening.add(e.key);
    touched();
    runIn(e.vm, ["vm:" + e.vm], need, (start) =>
      call(e, start).finally(() => {
        opening.delete(e.key);
        touched();
      }),
    );
  };
  if (need === "start" && whenStopped() === "ask") {
    startDialog(e.vm, t.apps.startFirst(strong(e.vm), e.name), go);
  } else {
    go();
  }
}

// openCommand asks for a command line or a URL to open in a VM, and keeps
// a command as a program of that VM.
function openCommand(vm: VM): void {
  const need = readiness(vm);
  appDialog({
    title: t.vms.runTitle(h("span", { class: "mono", lang: "en" }, vm.name)),
    need,
    vm: vm.name,
    run: (target) => {
      const line = target.trim().replace(/\s+/g, " ");
      if (!/^https?:\/\//i.test(line)) {
        const key = commandKey(vm.name, line);
        keep("apps.commands", [...commands().filter((k) => k !== key), key]);
        bumpRecent(key);
      }
      runIn(vm.name, ["vm:" + vm.name], need, (start) => backend().RunApp(vm.name, target, start));
      touched();
    },
  });
}

// Each program has a colour of its own, from its name: tiles tell apart
// at a glance, and the same program looks the same on every VM.
const hues = ["#C6613F", "#3B6FB6", "#7A4FB5", "#3F7D4E", "#8A6A3B", "#B0476A", "#2F7F86", "#6B6A64"];
function hue(name: string): string {
  let n = 0;
  for (const c of name) {
    n = (n * 31 + c.charCodeAt(0)) >>> 0;
  }
  return hues[n % hues.length];
}

function appIcon(e: AppEntry, size = ""): HTMLElement {
  const src = icons.get(e.vm)?.[e.program];
  if (src) {
    return h("span", { class: "appicon appicon--image" + (size ? " appicon--" + size : ""), "aria-hidden": "true" }, h("img", { src, alt: "", draggable: "false" }));
  }
  const el = h(
    "span",
    { class: "appicon" + (size ? " appicon--" + size : ""), "aria-hidden": "true" },
    e.kind === "files" ? icon("folder", "lg") : e.kind === "command" ? icon("terminal", "lg") : e.name.slice(0, 1).toUpperCase(),
  );
  el.style.setProperty("--c", e.kind === "files" ? "#8A6A3B" : e.kind === "command" ? "#5E5D59" : hue(e.id));
  return el;
}

function state(e: AppEntry): { line: Child; say: string; busy: boolean } {
  const vm = data.vms?.find((v) => v.name === e.vm);
  if (opening.has(e.key)) {
    return { line: h("span", { class: "tile-state" }, h("span", { class: "dot dot--pulse" }), t.apps.opening), say: t.apps.opening, busy: true };
  }
  switch (vm?.state) {
    case "failed":
      return { line: h("span", { class: "tile-state tile-state--danger" }, icon("alert", "sm"), t.apps.failed), say: t.apps.failed, busy: false };
    case "starting":
      return { line: h("span", { class: "tile-state" }, h("span", { class: "dot dot--info" }), t.apps.starting), say: t.apps.starting, busy: false };
    case "stopped":
      return { line: h("span", { class: "tile-state" }, h("span", { class: "dot" }), t.apps.stopped), say: t.apps.stoppedSay, busy: false };
  }
  return { line: h("span", { class: "tile-state" }), say: "", busy: false };
}

function menuItems(e: AppEntry): MenuItem[] {
  const fav = favorites().includes(e.key);
  const items: MenuItem[] = [
    { label: t.apps.open, icon: "play", action: () => launch(e) },
    { label: fav ? t.apps.unpin : t.apps.pin, icon: "star", action: () => toggleFavorite(e) },
    { label: t.apps.toVM(e.vm), icon: "server", action: () => nav.go("vm", e.vm), divided: true },
  ];
  if (e.kind === "command") {
    items.push({ label: t.apps.forget, icon: "trash", action: () => forget(e) });
  }
  return items;
}

// tile draws one program. where names the list it sits in, so a key is
// unique on the page and a drag stays inside its list.
function tile(e: AppEntry, where: string, drag?: "apps.order" | "apps.favorites"): HTMLElement {
  const st = state(e);
  const key = where + ":" + e.key;
  const fav = favorites().includes(e.key) && where !== "favorites";
  const open = h(
    "button",
    {
      type: "button",
      class: "tile-btn",
      "data-key": "tile:" + key,
      "aria-label": t.apps.openNamed(e.name, e.vm) + (st.say ? ", " + st.say : ""),
      onclick: () => launch(e),
      onkeydown: (ev: Event) => {
        const k = ev as KeyboardEvent;
        if (drag && k.altKey && (k.key === "ArrowLeft" || k.key === "ArrowRight")) {
          k.preventDefault();
          const keys = drag === "apps.favorites" ? favorites() : entries().map((x) => x.key);
          const i = keys.indexOf(e.key);
          const j = i + (k.key === "ArrowLeft" ? -1 : 1);
          if (i >= 0 && j >= 0 && j < keys.length) {
            move(drag, e.key, keys[j], k.key === "ArrowRight");
          }
        }
      },
    },
  );
  const el = h(
    "li",
    { class: "tile" + (st.busy ? " tile--busy" : ""), draggable: drag ? "true" : undefined, "data-app": e.key },
    open,
    fav && h("span", { class: "tile-fav", "aria-hidden": "true" }, icon("star", "sm")),
    // the tag keeps the first letters of the VM; the label says all of it
    h("span", { class: "tile-icon" }, appIcon(e), h("span", { class: "vmtag", lang: "en", title: e.vm }, e.vm.slice(0, 5))),
    h("span", { class: "tile-name", lang: e.kind === "files" ? undefined : "en" }, e.name),
    st.line,
    moreButton(t.apps.moreFor(e.name, e.vm), menuItems(e), { key: "more:" + key }),
  );
  if (drag) {
    el.addEventListener("dragstart", (ev) => {
      ev.dataTransfer?.setData("text/plain", e.key);
      dragging = { key: e.key, list: drag };
      el.classList.add("tile--dragging");
    });
    el.addEventListener("dragend", () => {
      dragging = null;
      el.classList.remove("tile--dragging");
      document.querySelectorAll(".tile--before, .tile--after").forEach((x) => x.classList.remove("tile--before", "tile--after"));
    });
    el.addEventListener("dragover", (ev) => {
      if (dragging?.list !== drag || dragging.key === e.key) {
        return;
      }
      ev.preventDefault();
      const box = el.getBoundingClientRect();
      const after = ev.clientX > box.left + box.width / 2;
      el.classList.toggle("tile--before", !after);
      el.classList.toggle("tile--after", after);
    });
    el.addEventListener("dragleave", () => el.classList.remove("tile--before", "tile--after"));
    el.addEventListener("drop", (ev) => {
      if (dragging?.list !== drag) {
        return;
      }
      ev.preventDefault();
      const after = el.classList.contains("tile--after");
      move(drag, dragging.key, e.key, after);
    });
  }
  return el;
}
let dragging: { key: string; list: string } | null = null;

const grid = (...tiles: HTMLElement[]): HTMLElement => h("ul", { class: "app-grid" }, ...tiles);
const groupHead = (title: Child[], ...rest: Child[]): HTMLElement => h("div", { class: "group-head" }, h("h2", null, ...title), ...rest);

const matches = (e: AppEntry, q: string): boolean => q === "" || e.name.toLowerCase().includes(q) || e.vm.toLowerCase().includes(q) || e.id.toLowerCase().includes(q);

// The page keeps its search field across redraws; only the results are
// built again.
let query = "";
let vmFilter = "all";
let grouped = prefs.load("apps.grouped") === "true";

function results(): Child[] {
  const all = entries();
  readIcons(all);
  const q = query.trim().toLowerCase();
  if (q !== "" || vmFilter !== "all") {
    const hits = all.filter((e) => (vmFilter === "all" || e.vm === vmFilter) && matches(e, q));
    return [
      groupHead([q !== "" ? t.apps.results(query.trim()) : t.apps.onVM(vmFilter)], h("span", { class: "hint" }, t.apps.count(hits.length))),
      hits.length > 0 ? grid(...hits.map((e) => tile(e, "search"))) : h("p", { class: "hint" }, t.apps.nothing),
    ];
  }
  const byKey = new Map(all.map((e) => [e.key, e]));
  const favs = favorites().flatMap((k) => byKey.get(k) ?? []);
  const recents = recent().flatMap((k) => byKey.get(k) ?? []).slice(0, 6);
  const out: Child[] = [
    h(
      "section",
      { class: "section", "aria-labelledby": "apps-favorites" },
      groupHead([icon("star", "sm"), h("span", { id: "apps-favorites" }, t.apps.favorites)], favs.length > 1 && h("span", { class: "hint" }, t.apps.reorder)),
      favs.length > 0 ? grid(...favs.map((e) => tile(e, "favorites", "apps.favorites"))) : h("p", { class: "hint" }, t.apps.noFavorites),
    ),
  ];
  if (recents.length > 0) {
    out.push(
      h(
        "section",
        { class: "section", "aria-labelledby": "apps-recent" },
        groupHead([icon("clock", "sm"), h("span", { id: "apps-recent" }, t.apps.recent)]),
        h("ul", { class: "recent-row" }, ...recents.map((e) => tile(e, "recent"))),
      ),
    );
  }
  if (grouped) {
    for (const vm of data.vms ?? []) {
      const mine = all.filter((e) => e.vm === vm.name);
      out.push(
        h(
          "section",
          { class: "section", "aria-labelledby": "apps-vm-" + vm.name },
          groupHead([icon("server", "sm"), h("span", { id: "apps-vm-" + vm.name, lang: "en" }, vm.name)], vmChip(vm), installedErrors.has(vm.name) && h("span", { class: "hint" }, t.apps.readError)),
          grid(...mine.map((e) => tile(e, "vm"))),
        ),
      );
    }
  } else {
    out.push(
      h(
        "section",
        { class: "section", "aria-labelledby": "apps-all" },
        groupHead([icon("grid", "sm"), h("span", { id: "apps-all" }, t.apps.all)], h("span", { class: "hint" }, t.apps.dragHint)),
        grid(...all.map((e) => tile(e, "all", "apps.order"))),
      ),
    );
  }
  const failed = [...installedErrors.keys()];
  if (failed.length > 0 && !grouped) {
    out.push(h("p", { class: "hint" }, t.apps.readErrors(failed.join(", "))));
  }
  return out;
}

export function vmChip(vm: VM): HTMLElement {
  const kind = { stopped: "", starting: "info", ready: "ok", failed: "danger" }[vm.state];
  return h("span", { class: "badge" + (kind ? " badge--" + kind : "") }, t.vms.state[vm.state]);
}

const search = h("input", {
  class: "input",
  type: "search",
  "data-key": "apps:search",
  oninput: () => {
    query = search.value;
    resultsBox.replaceChildren(...(results().filter(Boolean) as (Node | string)[]));
  },
});
const filter = h("select", {
  class: "select",
  "data-key": "apps:vm",
  onchange: () => {
    vmFilter = filter.value;
    touched();
  },
});
const flat = h("button", { type: "button", "data-key": "apps:flat", onclick: () => setGrouped(false) });
const byVM = h("button", { type: "button", "data-key": "apps:grouped", onclick: () => setGrouped(true) });
function setGrouped(on: boolean): void {
  grouped = on;
  prefs.save("apps.grouped", on ? "true" : null);
  touched();
}
const resultsBox = h("div", { class: "app-results" });
const head = h("header", { class: "page-head" });
const toolbar = h("div", { class: "toolbar", role: "search" }, h("label", { class: "search" }, icon("search"), search), filter, h("div", { class: "seg", role: "group" }, flat, byVM));
const body = h("div", { class: "page-body" });
const page = h("div", { class: "page" }, head, body);

export function enter(): void {
  void reload();
}

function installButton(): HTMLElement | false {
  const list = data.vms ?? [];
  if (list.length === 0) {
    return false;
  }
  if (list.length === 1) {
    return button(t.apps.install, () => installDialog(list[0]), { icon: "download", key: "apps:install" });
  }
  return menuButton(
    t.apps.install,
    list.map((vm) => ({ label: vm.name, icon: "server", action: () => installDialog(vm) })),
    { icon: "download", key: "apps:install" },
  );
}

function openButton(): HTMLElement | false {
  const list = data.vms ?? [];
  if (list.length === 0) {
    return false;
  }
  if (list.length === 1) {
    return button(t.apps.command, () => openCommand(list[0]), { icon: "terminal", key: "apps:command" });
  }
  return menuButton(
    t.apps.command,
    list.map((vm) => ({ label: vm.name, icon: "server", action: () => openCommand(vm) })),
    { icon: "terminal", key: "apps:command" },
  );
}

export function render(): HTMLElement {
  const vms = data.vms ?? [];
  if (data.vms !== null && vms.map((vm) => vm.name).join(",") !== readNames) {
    void reload();
  }
  head.replaceChildren(
    h("div", null, h("h1", { class: "page-title" }, t.apps.title), h("p", { class: "page-sub" }, t.apps.text)),
    h("div", { class: "page-actions" }, openButton(), installButton()),
  );
  if (data.vms === null && data.errors.vms) {
    body.replaceChildren(banner(t.vms.readError, data.errors.vms));
    return page;
  }
  if (data.vms !== null && vms.length === 0) {
    body.replaceChildren(empty("grid", t.apps.emptyTitle, t.apps.emptyText, button(t.apps.newVM, () => nav.go("create"), { kind: "primary", icon: "plus", key: "apps:create" })));
    return page;
  }
  search.placeholder = t.apps.search;
  search.setAttribute("aria-label", t.apps.search);
  if (search.value !== query) {
    search.value = query;
  }
  if (vmFilter !== "all" && !vms.some((vm) => vm.name === vmFilter)) {
    vmFilter = "all";
  }
  filter.replaceChildren(h("option", { value: "all" }, t.apps.allVMs), ...vms.map((vm) => h("option", { value: vm.name }, vm.name)));
  filter.value = vmFilter;
  filter.setAttribute("aria-label", t.apps.filter);
  flat.textContent = t.apps.flat;
  byVM.textContent = t.apps.grouped;
  flat.setAttribute("aria-pressed", String(!grouped));
  byVM.setAttribute("aria-pressed", String(grouped));
  toolbar.lastElementChild!.setAttribute("aria-label", t.apps.layout);
  resultsBox.replaceChildren(...((loaded ? results() : [loading()]).filter(Boolean) as (Node | string)[]));
  if (body.firstElementChild !== toolbar) {
    body.replaceChildren(toolbar, resultsBox);
  }
  return page;
}

// The app menu: the same programs over the current screen, searched as
// they are typed, and closed by Escape or a click outside.
const launcherSearch = h("input", {
  class: "input",
  type: "search",
  oninput: () => drawLauncher(),
  onkeydown: (e: Event) => {
    const k = e as KeyboardEvent;
    if (k.key === "Enter") {
      launcher.querySelector<HTMLButtonElement>(".tile-btn")?.click();
    }
  },
});
const launcherResults = h("div", { class: "launcher-results" });
const launcherClose = button("", () => toggleLauncher(false, true), { kind: "ghost", size: "sm" });
const launcherManage = button("", () => nav.go("apps"), { size: "sm", icon: "grid" });
export const launcher = h(
  "div",
  { class: "launcher", hidden: true, role: "dialog", "aria-modal": "false" },
  h("div", { class: "launcher-top" }, h("label", { class: "search" }, icon("search"), launcherSearch), launcherClose),
  launcherResults,
  h("div", { class: "launcher-foot" }, launcherManage),
);
launcher.addEventListener("keydown", (e) => {
  if (e.key === "Escape") {
    e.stopPropagation();
    toggleLauncher(false, true);
  }
});

function drawLauncher(): void {
  const all = entries();
  readIcons(all);
  const q = launcherSearch.value.trim().toLowerCase();
  if (all.length === 0) {
    launcherResults.replaceChildren(h("p", { class: "hint launcher-none" }, loaded ? t.apps.emptyText : t.common.loading));
    return;
  }
  if (q !== "") {
    const hits = all.filter((e) => matches(e, q));
    launcherResults.replaceChildren(hits.length > 0 ? grid(...hits.map((e) => tile(e, "lq"))) : h("p", { class: "hint launcher-none" }, t.apps.nothing));
    return;
  }
  const byKey = new Map(all.map((e) => [e.key, e]));
  const favs = favorites().flatMap((k) => byKey.get(k) ?? []);
  const recents = recent().flatMap((k) => byKey.get(k) ?? []).slice(0, 6);
  launcherResults.replaceChildren(
    ...([
      favs.length > 0 && groupHead([t.apps.favorites]),
      favs.length > 0 && grid(...favs.map((e) => tile(e, "lf"))),
      recents.length > 0 && groupHead([t.apps.recent]),
      recents.length > 0 && grid(...recents.map((e) => tile(e, "lr"))),
      groupHead([t.apps.all]),
      grid(...all.map((e) => tile(e, "la"))),
    ].filter(Boolean) as Node[]),
  );
}

const launcherListeners: ((open: boolean) => void)[] = [];
export const onLauncher = (f: (open: boolean) => void): void => void launcherListeners.push(f);
let launcherOpener: HTMLElement | null = null;

// toggleLauncher opens or closes the app menu; byUser returns the focus.
export function toggleLauncher(open: boolean = launcher.hidden === true, byUser = false): void {
  if (open === !launcher.hidden || (open && !ready())) {
    return;
  }
  if (open) {
    launcherOpener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    launcher.setAttribute("aria-label", t.apps.menu);
    launcherSearch.placeholder = t.apps.search;
    launcherSearch.setAttribute("aria-label", t.apps.search);
    launcherClose.textContent = t.apps.close;
    launcherManage.lastChild!.textContent = t.apps.manage;
    launcherSearch.value = "";
    launcher.hidden = false;
    drawLauncher();
    launcherSearch.focus();
    void reload();
  } else {
    launcher.hidden = true;
    if (byUser) {
      launcherOpener?.focus();
    }
  }
  launcherListeners.forEach((f) => f(open));
}

// redrawLauncher draws an open menu again, as states change.
export function redrawLauncher(): void {
  if (!launcher.hidden) {
    drawLauncher();
  }
}

document.addEventListener("pointerdown", (e) => {
  if (!launcher.hidden && e.target instanceof Node && !launcher.contains(e.target) && !(e.target instanceof Element && e.target.closest(".topbar-btn, .menu"))) {
    toggleLauncher(false);
  }
});
