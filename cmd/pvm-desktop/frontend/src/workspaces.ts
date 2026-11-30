import { backend, errorText, type VM, type Workspace } from "./api";
import {
  badge,
  banner,
  button,
  checkbox,
  dialog,
  dot,
  empty,
  field,
  h,
  held,
  iconButton,
  input,
  keyed,
  loading,
  mono,
  moreButton,
  redraw,
  select,
  setFieldError,
  stagger,
  type MenuItem,
} from "./dom";
import { language, t } from "./i18n";
import { icon } from "./icons";
import { act, actStart, busy, data, following, nav, onlyFollowed, toast } from "./store";
import { appDialog, openTerminal, readiness, runIn, startDialog, strong } from "./vms";

// The CLI's rule, workspace.ValidID.
const idRule = /^[a-z0-9][a-z0-9-]{0,62}$/;
// An absolute Windows path, as the backend requires: a drive or a share.
const absolute = /^([a-zA-Z]:[\\/]|\\\\)/;

const modes = ["mount", "sync", "copy"] as const;

function createDialog(): void {
  const id = input({ class: "input input--mono", placeholder: "my-project" });
  const vm = select((data.vms ?? []).map((v) => ({ value: v.name, label: v.name })), data.settings?.default_vm ?? "");
  if (vm.value === "") {
    vm.selectedIndex = 0;
  }
  // the id and the VM share a row, and the line under it
  const idError = h("p", { class: "field-error", role: "alert" });
  // a VM that is not running yet is started or waited for first
  const vmNote = h("p", { class: "hint" });
  const chosen = () => data.vms?.find((v) => v.name === vm.value);
  const noteVM = () => {
    const need = readiness(chosen());
    vmNote.replaceChildren(...(need === "start" ? t.workspaces.startCreate(strong(vm.value)) : need === "wait" ? t.workspaces.waitCreate(strong(vm.value)) : []));
    vmNote.hidden = need === "now";
  };
  noteVM();
  vm.addEventListener("change", noteVM);
  const guest = mono("/workspace/<id>");
  id.addEventListener("input", () => (guest.textContent = "/workspace/" + (id.value === "" ? "<id>" : id.value)));

  const radios = modes.map((mode, i) => {
    const box = h("input", { type: "radio", name: "workspace-mode", value: mode });
    box.checked = i === 0;
    return { box, el: h("label", { class: "check" }, box, h("span", null, h("strong", { lang: "en" }, mode), t.workspaces[mode])) };
  });
  const mode = () => radios.find((r) => r.box.checked)?.box.value ?? "mount";

  const path = input({ class: "input input--mono" });
  const choose = button(
    t.workspaces.choose,
    () => {
      backend()
        .PickFolder()
        .then(
          (folder) => {
            if (folder !== "") {
              path.value = folder;
              path.dispatchEvent(new Event("input", { bubbles: true }));
            }
          },
          (e) => form.fail(t.workspaces.chooseError + errorText(e)),
        );
    },
    { icon: "folder" },
  );
  const readOnly = checkbox([t.workspaces.readOnlyCheck], false);
  const confirmed = checkbox([t.workspaces.confirmCheck], false);
  // read-only is a property of a mount
  const modeChanged = () => {
    readOnly.box.disabled = mode() !== "mount";
    readOnly.el.toggleAttribute("data-disabled", readOnly.box.disabled);
    if (readOnly.box.disabled) {
      readOnly.box.checked = false;
    }
  };
  radios.forEach((r) => r.box.addEventListener("change", modeChanged));

  const form = dialog({
    title: [t.workspaces.newTitle],
    content: [
      h(
        "div",
        { class: "form-grid form-grid--id" },
        field(t.workspaces.id, id),
        field(t.workspaces.vm, vm),
        h("div", { class: "field field--span field--tight" }, idError, h("p", { class: "hint" }, ...t.workspaces.idHint(guest)), vmNote),
      ),
      h("div", { class: "field", role: "radiogroup", "aria-labelledby": "workspace-mode" }, h("span", { class: "label", id: "workspace-mode" }, t.workspaces.mode), ...radios.map((r) => r.el)),
      field(t.workspaces.hostFolder, h("div", { class: "input-row" }, path, choose)),
      h("div", { class: "field" }, readOnly.el, confirmed.el),
    ],
    submit: t.workspaces.newSubmit,
    validate: () => {
      const taken = data.workspaces?.some((w) => w.id === id.value);
      setFieldError(id, !idRule.test(id.value) ? t.workspaces.idBad : taken ? t.workspaces.idTaken(id.value) : "", idError);
      setFieldError(path, absolute.test(path.value.trim()) ? "" : t.workspaces.hostBad);
      if (id.hasAttribute("aria-invalid") || path.hasAttribute("aria-invalid")) {
        return false;
      }
      if (vm.value === "") {
        form.fail(t.workspaces.vmFirst);
        return false;
      }
      return true;
    },
    // the dialog stays open until the workspace is made, so that a failure
    // keeps what was entered
    onSubmit: async () => {
      const name = vm.value;
      const need = readiness(chosen());
      const create = (start: boolean) =>
        backend().CreateWorkspace({
          id: id.value,
          vm: name,
          mode: mode(),
          host_path: path.value.trim(),
          read_only: readOnly.box.checked,
          confirmed: confirmed.box.checked,
          start,
        });
      const keys = ["workspace:" + id.value];
      const quiet = true;
      const outcome = need === "now" ? await act(keys, () => create(false), quiet) : await actStart(name, () => create(true), quiet);
      const problem = outcome.error ?? (outcome.task && !outcome.task.ok ? outcome.task.error || t.common.failed(outcome.task.title) : "");
      if (problem !== "" && !form.isOpen()) {
        toast(t.common.failed(t.workspaces.newSubmit), problem);
      }
      return problem;
    },
  });
}

function removeDialog(ws: Workspace): void {
  dialog({
    title: t.workspaces.removeTitle(mono(ws.id)),
    content: [h("p", null, ...t.workspaces.removeText(h("strong", { lang: "en" }, ws.id)))],
    submit: t.workspaces.removeSubmit(ws.id),
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => void act(["workspace:" + ws.id], () => backend().RemoveWorkspace(ws.id, true)),
  });
}

// ago says how long since a transfer; the exact time is in the tooltip.
function ago(stamp: string): string {
  const at = new Date(stamp).getTime();
  if (stamp === "" || Number.isNaN(at)) {
    return t.workspaces.never;
  }
  const minutes = Math.max(0, Math.round((Date.now() - at) / 60000));
  if (minutes < 1) {
    return t.workspaces.justNow;
  }
  if (minutes < 60) {
    return t.workspaces.minutesAgo(minutes);
  }
  const hours = Math.round(minutes / 60);
  return hours < 24 ? t.workspaces.hoursAgo(hours) : t.workspaces.daysAgo(Math.round(hours / 24));
}

function when(stamp: string): HTMLElement {
  const at = new Date(stamp);
  if (stamp === "" || Number.isNaN(at.getTime())) {
    return h("span", null, t.workspaces.never);
  }
  return h("time", { datetime: stamp, "data-tip": at.toLocaleString(language(), { dateStyle: "medium", timeStyle: "short" }) }, ago(stamp));
}

// vmState says what the VM of a workspace is doing when it is not ready:
// what needs it then starts it first or waits for it.
const vmState = (vm: VM): HTMLElement =>
  h(
    "span",
    { class: "ws-vm", "data-state": vm.state },
    h("span", { class: "glyph glyph--sm", "data-state": vm.state, "aria-hidden": "true" }),
    vm.state === "starting" && vm.stage !== "" ? t.vms.startingAt(vm.stage) : t.vms.state[vm.state],
  );

// What a row shows of its VM, so that the row follows it.
function vmShows(name: string): unknown {
  const vm = data.vms?.find((v) => v.name === name);
  return [vm?.state, vm?.stage, busy.count("vm:" + name), following.count(name)];
}

const pathLine = (name: string, path: string): HTMLElement =>
  h("span", { class: "path" }, h("span", { class: "path-key" }, name), h("span", { class: "mono", lang: "en", "data-tip": path }, path));

function row(ws: Workspace): HTMLElement {
  const key = ["workspace:" + ws.id];
  const working = busy.has(key[0]);
  const vm = data.vms?.find((v) => v.name === ws.vm);
  const need = readiness(vm);
  // what needs the VM waits for the VM's own actions, as on its row; the
  // wait of a start leaves the terminal free
  const vmWorking = busy.has("vm:" + ws.vm);
  const vmWaiting = vmWorking && onlyFollowed(ws.vm) && vm?.state === "starting";
  const k = (action: string) => "workspace:" + ws.id + ":" + action;
  const transfers = ws.mode !== "mount";
  const sync = (direction: "push" | "pull") => () => void act(key, () => backend().SyncWorkspace(ws.id, direction));
  const mode = badge(ws.mode);
  mode.lang = "en";
  const menu: MenuItem[] = [
    ...(transfers
      ? [
          { label: t.workspaces.push, icon: "upload" as const, action: sync("push") },
          { label: t.workspaces.pull, icon: "download" as const, action: sync("pull") },
        ]
      : []),
    { label: t.workspaces.remove, icon: "trash", action: () => removeDialog(ws), danger: true, divided: transfers },
  ];
  return h(
    "article",
    { class: "item item--workspace", "data-busy": working ? "true" : undefined },
    working && h("div", { class: "busybar", role: "progressbar", "aria-label": t.common.workingOn(ws.id) }),
    h(
      "div",
      { class: "item-row" },
      h(
        "div",
        { class: "item-id" },
        h(
          "div",
          { class: "item-title" },
          h("h2", { class: "item-name", lang: "en" }, ws.id),
          mode,
          ws.read_only && badge(t.workspaces.readOnly, "outline", icon("lock")),
        ),
        h(
          "p",
          { class: "item-sub" },
          icon("server", "sm"),
          ws.vm === "" ? h("span", null, t.workspaces.noVm) : h("span", { lang: "en" }, ws.vm),
          vm && vm.state !== "ready" && vmState(vm),
        ),
      ),
      h(
        "div",
        { class: "item-meta" },
        h("div", { class: "meta meta--paths" }, pathLine(t.workspaces.host, ws.host_path), pathLine(t.workspaces.vm, ws.guest_path)),
        h(
          "div",
          { class: "meta meta--time" },
          h("span", { class: "meta-label" }, t.workspaces.lastTransfer),
          h("span", { class: "meta-value" }, transfers ? when(ws.last_transfer) : badge(t.workspaces.live, "ok", dot())),
        ),
      ),
      h(
        "div",
        { class: "item-actions" },
        iconButton("folder", t.workspaces.folderOf(ws.id), () => void act([], () => backend().OpenWorkspaceFolder(ws.id)), {
          tip: t.workspaces.folder,
          disabled: working,
          key: k("folder"),
        }),
        // a stopped VM is started first, once the user agrees; a starting
        // one is waited for
        iconButton(
          "terminal",
          t.workspaces.terminalIn(ws.id),
          () =>
            openTerminal(
              vm,
              ws.vm,
              () => t.workspaces.startTerminal(strong(ws.vm), mono(ws.guest_path)),
              () => backend().OpenWorkspaceTerminal(ws.id),
            ),
          { tip: t.common.terminal, disabled: working || (vmWorking && !vmWaiting), key: k("terminal") },
        ),
        iconButton(
          "window",
          t.workspaces.appIn(ws.id),
          () =>
            appDialog({
              title: t.workspaces.runTitle(mono(ws.id)),
              text: t.workspaces.runText(mono(ws.guest_path)),
              need,
              vm: ws.vm,
              run: (target) => runIn(ws.vm, key, need, (start) => backend().RunWorkspaceApp(ws.id, target, start)),
            }),
          { tip: t.common.app, disabled: working || vmWorking, key: k("app") },
        ),
        iconButton(
          "files",
          t.workspaces.filesOf(ws.id),
          () => {
            const run = () => runIn(ws.vm, key, need, (start) => backend().OpenWorkspaceFiles(ws.id, start));
            if (need === "start") {
              startDialog(ws.vm, t.workspaces.startFiles(strong(ws.vm), mono(ws.guest_path)), run);
            } else {
              run();
            }
          },
          { tip: t.common.files, disabled: working || vmWorking, key: k("files") },
        ),
        moreButton(t.common.moreFor(ws.id), menu, { disabled: working, key: k("more") }),
      ),
    ),
  );
}

const head = h("header", { class: "page-head" });
const notice = h("div", { class: "slot" });
const rest = h("div", { class: "slot" });
const list = h("div", { class: "list" });
const page = h("div", { class: "page" }, head, h("div", { class: "page-body" }, notice, rest, list));

export function enter(): void {
  stagger(list);
}

export function render(): HTMLElement {
  const all = data.workspaces;
  const error = data.errors.workspaces ?? "";
  const noVMs = data.vms?.length === 0;
  redraw(head, all?.length, () => [
    h("h1", { class: "page-title" }, t.workspaces.title),
    all && all.length > 0 && h("span", { class: "page-sub" }, t.workspaces.summary(all.length)),
    all &&
      all.length > 0 &&
      h("div", { class: "page-actions" }, button(t.workspaces.create, createDialog, { kind: "primary", icon: "plus", key: "workspaces:new" })),
  ]);
  redraw(notice, error, () => [error !== "" && banner(t.workspaces.readError, error)]);
  redraw(rest, [all === null, all?.length === 0, error !== "", noVMs], () => {
    if (!all) {
      return [error === "" && loading()];
    }
    const first = noVMs
      ? button(t.workspaces.vmFirst, () => nav.go("create"), { kind: "primary", key: "workspaces:vm" })
      : button(t.workspaces.create, createDialog, { kind: "primary", icon: "plus", key: "workspaces:first" });
    return [all.length === 0 && empty("folder", t.workspaces.emptyTitle, t.workspaces.emptyText, first)];
  });
  list.hidden = !all || all.length === 0;
  keyed(
    list,
    all ?? [],
    (ws) => ws.id,
    // the age of the last transfer is part of what the row shows
    (ws) => [ws, busy.has("workspace:" + ws.id), ws.mode === "mount" ? "" : ago(ws.last_transfer), vmShows(ws.vm)],
    row,
  );
  return page;
}

// The ages grow while nothing else changes.
window.setInterval(() => {
  if (page.isConnected && held.count === 0) {
    render();
  }
}, 60000);
