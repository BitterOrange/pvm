import { backend, copyText, errorText, type CatalogApp, type VM, type Workspace, type WorkspaceFolderInspection, type WorkspaceFolderMatch } from "./api";
import { badge, button, callout, checkbox, dialog, edges, focusKey, h, iconButton, loading, mono, select, type Child } from "./dom";
import type { Part } from "./en";
import { language, onLanguage, t } from "./i18n";
import { icon, type IconName } from "./icons";
import { act, actStart, data, onChange, toast } from "./store";
import { motion } from "./theme";
import { readiness, runIn, strong } from "./vms";

// The CLI's rule, workspace.ValidID.
const idRule = /^[a-z0-9][a-z0-9-]{0,62}$/;

const modeKind = { mount: "info", sync: "accent", copy: "" } as const;
const stateKind = { ready: "ok", starting: "info", failed: "danger", stopped: "" } as const;
const stateDot = { ready: "ok", starting: "info", failed: "danger", stopped: "off" } as const;

const calmMedia = window.matchMedia("(prefers-reduced-motion: reduce)");
const easeOut = "cubic-bezier(0.2, 0.8, 0.2, 1)";

function isCalm(): boolean {
  const m = motion();
  return m === "reduce" || (m === "system" && calmMedia.matches);
}

type ViewName = "loading" | "error" | "create" | "open" | "blocked";
type Mode = "mount" | "sync" | "copy";

interface CreateFormState {
  id: string;
  vm: string;
  mode: Mode;
  readOnly: boolean;
  confirmed: boolean;
}

interface DialogState {
  dir: string;
  inspection: WorkspaceFolderInspection | null;
  loadError: string;
  view: ViewName;
  picked: number;
  from: "" | "another" | "sub";
  form: CreateFormState;
  idError: string;
  submitError: string;
  submitting: boolean;
  cli: boolean;
  target: string;
  targetError: string;
  apps: Map<string, CatalogApp[]>;
  appsLoading: Set<string>;
}

interface ViewSpec {
  wide?: boolean;
  title: Child[];
  desc?: Child[] | null;
  body: Child[];
  foot: Child[];
  submit?: () => void;
  first?: string;
}

let active: DialogSession | null = null;

// Single module-level subscriptions avoid leaking listeners across dialog opens.
onLanguage(() => {
  active?.onLanguageChanged();
});

onChange(() => {
  active?.onDataChanged();
});

function vmNamed(name: string): VM | undefined {
  return data.vms?.find((v) => v.name === name);
}

function vmStateOf(vm: VM | undefined): VM["state"] {
  return vm?.state ?? "stopped";
}

function listNodes(nodes: Part[]): Part[] {
  return nodes.flatMap((n, at) => [at === 0 ? "" : at === nodes.length - 1 ? t.wsDialog.and : t.wsDialog.comma, n]);
}

function ago(stamp: string): string {
  const at = new Date(stamp).getTime();
  if (stamp === "" || Number.isNaN(at)) {
    return t.wsDialog.open.never;
  }
  const minutes = Math.max(0, Math.round((Date.now() - at) / 60000));
  if (minutes < 1) {
    return t.wsDialog.open.justNow;
  }
  if (minutes < 60) {
    return t.wsDialog.open.minutesAgo(minutes);
  }
  const hours = Math.round(minutes / 60);
  return hours < 24 ? t.wsDialog.open.hoursAgo(hours) : t.wsDialog.open.daysAgo(Math.round(hours / 24));
}

function lastTransfer(ws: Workspace): Child[] {
  if (ws.mode === "mount") {
    return [t.wsDialog.open.live];
  }
  const stamp = ws.last_transfer;
  const formatted = stamp === "" ? undefined : new Date(stamp).toLocaleString(language());
  return [
    ws.mode === "copy" ? t.wsDialog.open.lastCopy : t.wsDialog.open.lastSync,
    h("time", { datetime: stamp, title: formatted }, ago(stamp)),
  ];
}

function splitBase(path: string): [string, string] {
  const clean = path.replace(/[\\/]+$/, "");
  const sep = Math.max(clean.lastIndexOf("\\"), clean.lastIndexOf("/"));
  return sep < 0 ? ["", path] : [path.slice(0, sep + 1), path.slice(sep + 1)];
}

function copier(text: string | (() => string), label: string, key: string, said?: HTMLElement): HTMLButtonElement {
  let timer = 0;
  const el = iconButton(
    "copy",
    label,
    () => {
      const value = typeof text === "function" ? text() : text;
      void copyText(value)
        .then(
          (ok) => ok !== false,
          () => false,
        )
        .then((done) => {
          if (said) {
            said.textContent = done ? t.common.copied : t.common.copyFailed;
            said.toggleAttribute("data-failed", !done);
          }
          el.replaceChildren(icon(done ? "check" : "copy", "sm"));
          window.clearTimeout(timer);
          timer = window.setTimeout(() => {
            if (said) {
              said.textContent = "";
            }
            el.replaceChildren(icon("copy", "sm"));
          }, 1600);
        });
    },
    { small: true, key },
  );
  return el;
}

function whereRow(i: WorkspaceFolderInspection, m: WorkspaceFolderMatch | null, blocked = false): HTMLElement {
  let pathNodes: Child[];
  if (m && !m.exact) {
    const rootPath = m.workspace.host_path.replace(/[\\/]+$/, "");
    const [lead, root] = splitBase(rootPath);
    const rest = i.host_path.slice(rootPath.length).replace(/^[\\/]+/, "");
    const sepChar = i.host_path.slice(rootPath.length, rootPath.length + 1) || (rootPath.includes("\\") ? "\\" : "/");
    pathNodes = [lead, h("b", null, root), sepChar, h("mark", null, rest)];
  } else {
    const [lead, last] = splitBase(i.host_path);
    pathNodes = [lead, h("b", null, last)];
  }
  const said = h("span", { class: "ws-where-said", role: "status" });
  return h(
    "div",
    { class: blocked ? "ws-where ws-where--blocked" : "ws-where" },
    icon(blocked ? "alert" : "folder"),
    h("span", { class: "ws-where-path" }, h("span", { class: "sr-only" }, t.wsDialog.where.host + " "), h("span", { lang: "en" }, ...pathNodes)),
    said,
    copier(i.host_path, t.wsDialog.where.copy, "where:copy", said),
  );
}

function fieldErrorEl(text: string, id: string): HTMLElement {
  return h("p", { class: "field-error", role: "alert", id }, text !== "" && icon("alert", "sm"), text !== "" && h("span", null, text));
}

function dotEl(kind: string): HTMLElement {
  return h("span", { class: "dot dot--" + kind, "aria-hidden": "true" });
}

function formFor(i: WorkspaceFolderInspection, from: "" | "another" | "sub"): CreateFormState {
  const vms = data.vms ?? [];
  const used = new Set(i.matches.map((m) => m.workspace.vm));
  const free = vms.find((v) => !used.has(v.name));
  const defaultVM =
    from === "another" && free
      ? free.name
      : vms.some((v) => v.name === i.default_vm)
        ? i.default_vm
        : vms[0]?.name ?? "";
  return {
    id: i.suggested_id,
    vm: defaultVM,
    mode: "mount",
    readOnly: false,
    confirmed: false,
  };
}

function blockedKind(i: WorkspaceFolderInspection): "" | "home" | "root" | "cred" | "data" | "missing" | "notDir" {
  if (!i.exists) {
    return "missing";
  }
  if (!i.is_dir) {
    return "notDir";
  }
  const reason = i.blocked_reason;
  if (/home directory/i.test(reason)) {
    return "home";
  }
  if (/file system root|drive root/i.test(reason)) {
    return "root";
  }
  if (/credential directory/i.test(reason)) {
    return "cred";
  }
  if (/data directory/i.test(reason)) {
    return "data";
  }
  return "";
}

function viewForInspection(i: WorkspaceFolderInspection): ViewName {
  if (!i.exists || !i.is_dir || i.blocked_reason !== "") {
    return "blocked";
  }
  return i.matches.length > 0 ? "open" : "create";
}

function heldKey(root: HTMLElement): string | undefined {
  const el = document.activeElement;
  return el instanceof HTMLElement && root.contains(el) ? el.dataset.key : undefined;
}

class DialogSession {
  readonly el: HTMLDialogElement;
  readonly opener: string | undefined;
  state: DialogState;
  view: ViewSpec | null = null;
  sizing: Animation | null = null;
  parts = new Set<string>();
  token = 0;
  vmSig = "";
  closed = false;

  constructor(dir: string) {
    this.opener = (document.activeElement as HTMLElement | null)?.dataset.key;
    this.state = {
      dir,
      inspection: null,
      loadError: "",
      view: "loading",
      picked: 0,
      from: "",
      form: { id: "", vm: "", mode: "mount", readOnly: false, confirmed: false },
      idError: "",
      submitError: "",
      submitting: false,
      cli: false,
      target: "",
      targetError: "",
      apps: new Map(),
      appsLoading: new Set(),
    };
    this.el = h("dialog", {
      class: "dialog dialog--ws",
      "aria-labelledby": "ws-dialog-title",
      onclose: () => {
        this.closed = true;
        this.token++;
        this.sizing?.cancel();
        this.el.remove();
        if (active === this) {
          active = null;
        }
        if (document.activeElement === document.body) {
          focusKey(this.opener);
        }
      },
    });
    this.vmSig = this.currentVMSig();
    document.body.append(this.el);
    this.draw("part");
    this.el.showModal();
    this.inspect(dir, "part");
  }

  close(): void {
    if (!this.closed && this.el.open) {
      this.el.close();
    }
  }

  currentVMSig(): string {
    return JSON.stringify((data.vms ?? []).map((v) => [v.name, v.state, v.stage]));
  }

  onLanguageChanged(): void {
    if (!this.closed) {
      this.draw("part");
    }
  }

  onDataChanged(): void {
    if (this.closed) {
      return;
    }
    const nextSig = this.currentVMSig();
    if (nextSig === this.vmSig) {
      return;
    }
    this.vmSig = nextSig;
    if (this.state.view === "open" || this.state.view === "create") {
      this.draw("part");
    }
  }

  inspect(dir: string, how: "part" | "swap"): void {
    const reqToken = ++this.token;
    this.state.dir = dir;
    if (this.state.view !== "loading" && !this.state.inspection) {
      this.state.view = "loading";
      this.draw("part");
    }
    backend()
      .InspectWorkspaceFolder(dir)
      .then(
        (res) => {
          if (this.closed || reqToken !== this.token) {
            return;
          }
          this.state.inspection = res;
          this.state.loadError = "";
          this.state.picked = 0;
          this.state.from = "";
          this.state.idError = "";
          this.state.submitError = "";
          this.state.submitting = false;
          this.state.target = "";
          this.state.targetError = "";
          this.state.form = formFor(res, "");
          this.state.view = viewForInspection(res);
          const nextHow = this.state.view === "loading" ? "part" : how;
          this.draw(nextHow);
          this.focusFirst();
          if (this.state.view === "open" && res.matches.length > 0) {
            this.ensureApps(res.matches[0].workspace.vm);
          }
        },
        (err) => {
          if (this.closed || reqToken !== this.token) {
            return;
          }
          this.state.inspection = null;
          this.state.loadError = errorText(err);
          this.state.view = "error";
          this.draw("swap");
        },
      );
  }

  ensureApps(vmName: string): void {
    if (vmName === "" || this.state.apps.has(vmName) || this.state.appsLoading.has(vmName)) {
      return;
    }
    const reqToken = this.token;
    this.state.appsLoading.add(vmName);
    backend()
      .InstalledApps(vmName)
      .then(
        (apps) => {
          this.state.appsLoading.delete(vmName);
          if (this.closed || reqToken !== this.token) {
            return;
          }
          this.state.apps.set(vmName, apps);
          if (this.state.view === "open") {
            const current = this.state.inspection?.matches[this.state.picked];
            if (current && current.workspace.vm === vmName && apps.length > 0) {
              this.draw("part");
            }
          }
        },
        () => {
          this.state.appsLoading.delete(vmName);
        },
      );
  }

  focusFirst(): void {
    const key = this.view?.first;
    if (key) {
      this.el.querySelector<HTMLElement>(`[data-key="${key}"]`)?.focus();
    }
  }

  focusLocal(key: string | undefined): void {
    if (key !== undefined) {
      this.el.querySelector<HTMLElement>(`[data-key="${key}"]`)?.focus();
    }
  }

  resize(from: DOMRect): void {
    this.sizing?.cancel();
    const now = this.el.getBoundingClientRect();
    if (isCalm() || !this.el.open || from.height === 0 || (Math.abs(from.height - now.height) < 1 && Math.abs(from.width - now.width) < 1)) {
      return;
    }
    this.sizing = this.el.animate(
      [
        { width: from.width + "px", height: from.height + "px" },
        { width: now.width + "px", height: now.height + "px" },
      ],
      { duration: 200, easing: easeOut },
    );
    this.el.toggleAttribute("data-sizing", true);
    const settled = () => this.el.toggleAttribute("data-sizing", false);
    this.sizing.finished.then(settled, settled);
  }

  buildView(): ViewSpec {
    switch (this.state.view) {
      case "loading":
        return {
          title: [t.wsDialog.create.title],
          body: [loading()],
          foot: [button(t.common.cancel, () => this.close(), { key: "foot:cancel" })],
        };
      case "error":
        return {
          title: [t.wsDialog.blocked.title],
          body: [callout("danger", "alert", t.wsDialog.inspectError, h("span", { lang: "en" }, this.state.loadError))],
          foot: [
            button(t.common.cancel, () => this.close(), { key: "foot:cancel" }),
            button(t.wsDialog.blocked.submit, () => this.pickAnotherFolder(), { kind: "primary", icon: "folder", key: "blocked:choose" }),
          ],
          first: "blocked:choose",
        };
      case "create":
        return this.createView();
      case "open":
        return this.openView();
      case "blocked":
        return this.blockedView();
    }
  }

  pickAnotherFolder(): void {
    backend()
      .PickFolder()
      .then(
        (picked) => {
          if (this.closed || picked === "") {
            return;
          }
          this.inspect(picked, "swap");
        },
        (err) => {
          toast(t.workspaces.chooseError, errorText(err));
        },
      );
  }

  askStart(vmName: string, text: Child[], submitLabel: string, note: string, run: () => void): void {
    dialog({
      title: t.wsDialog.ask.title(mono(vmName)),
      content: [h("p", null, ...text), h("p", { class: "hint" }, note)],
      submit: submitLabel,
      submitIcon: "play",
      narrow: true,
      onSubmit: () => {
        this.close();
        run();
      },
    });
  }

  createView(): ViewSpec {
    const i = this.state.inspection!;
    const f = this.state.form;
    const vms = data.vms ?? [];
    const vm = vmNamed(f.vm);
    const m = i.matches[this.state.picked];
    const hits = f.mode === "mount" ? i.mount_credential_hits : i.sync_credential_hits;
    const refused = hits.length > 0;
    const noVMs = vms.length === 0;

    const guest = mono("");
    const suggested = h("span", { class: "hint" }, t.wsDialog.create.suggested);
    const idError = fieldErrorEl(this.state.idError, "ws-id-error");
    const idInput = h("input", {
      type: "text",
      class: "input input--mono",
      id: "ws-id",
      value: f.id,
      placeholder: "my-project",
      spellcheck: "false",
      autocomplete: "off",
      "aria-describedby": "ws-id-error ws-id-hint",
      "aria-invalid": this.state.idError !== "" ? "true" : undefined,
      "data-key": "id",
    }) as HTMLInputElement;

    const vmSelect = select(
      vms.map((v) => ({ value: v.name, label: v.name })),
      f.vm,
      { id: "ws-vm", "data-key": "vm", disabled: noVMs },
    );
    vmSelect.addEventListener("change", () => {
      f.vm = vmSelect.value;
      this.state.submitError = "";
      this.draw("part");
    });

    const setMode = (mode: Mode) => {
      f.mode = mode;
      if (mode === "mount") {
        f.confirmed = false;
      } else {
        f.readOnly = false;
      }
      this.state.submitError = "";
      this.draw("part");
    };

    const credFlag = (mode: Mode): HTMLElement | null => {
      if (i.mount_credential_hits.length === 0) {
        return null;
      }
      const carried = (mode === "mount" ? i.mount_credential_hits : i.sync_credential_hits).length;
      const says = carried > 0 ? t.wsDialog.creds.carries(carried) : t.wsDialog.creds.leavesOut;
      return h(
        "span",
        { class: "mode-flag mode-flag--" + (carried > 0 ? "warn" : "ok"), title: says },
        icon(carried > 0 ? "warning" : "shield"),
        carried > 0 ? String(carried) : false,
        h("span", { class: "sr-only" }, says),
      );
    };

    const modes = (["mount", "sync", "copy"] as const).map((mode) => {
      const radio = h("input", {
        type: "radio",
        name: "ws-mode",
        id: "ws-mode-" + mode,
        value: mode,
        "data-key": "mode:" + mode,
        onchange: () => setMode(mode),
      }) as HTMLInputElement;
      radio.checked = f.mode === mode;
      return h(
        "label",
        { class: "radio-card radio-card--stack" },
        h("span", { class: "radio-card-top" }, radio, h("strong", null, t.workspaces.modes[mode]), credFlag(mode)),
        h("span", { class: "hint" }, t.wsDialog.create.modeText[mode]),
      );
    });

    let creds: Child = null;
    if (i.mount_credential_hits.length > 0) {
      const files = (names: string[]) => listNodes(names.map(mono));
      if (f.mode === "mount") {
        const el = callout(
          "warn",
          "alert",
          h("strong", null, ...t.wsDialog.creds.warnTitle(files(hits))),
          h("p", null, t.wsDialog.creds.warnText),
          i.sync_credential_hits.length === 0 &&
            button(
              t.wsDialog.creds.switch,
              () => {
                setMode("sync");
                this.focusLocal("mode:sync");
              },
              { icon: "refresh", key: "creds:switch" },
            ),
        );
        el.dataset.part = "creds:warn";
        creds = el;
      } else if (refused) {
        const el = callout("warn", "alert", h("p", null, ...t.wsDialog.creds.uploadText(files(hits))));
        el.dataset.part = "creds:upload";
        creds = el;
      } else {
        creds = h(
          "p",
          { class: "ws-safe", role: "status", "data-part": "creds:safe" },
          icon("shield"),
          h("span", null, h("strong", null, t.wsDialog.creds.safeIn(t.workspaces.modes[f.mode])), ...t.wsDialog.creds.safeText(files(i.mount_credential_hits))),
        );
      }
    }

    const readOnlyCtrl = checkbox([t.wsDialog.create.readOnlyCheck], f.readOnly, {
      id: "ws-read-only",
      "data-key": "read-only",
      disabled: f.mode !== "mount",
    });
    readOnlyCtrl.el.toggleAttribute("data-disabled", f.mode !== "mount");
    if (f.mode !== "mount") {
      readOnlyCtrl.el.title = t.wsDialog.create.readOnlyOff;
    }

    const confirmCtrl = checkbox([t.wsDialog.create.confirmCheck], f.confirmed, {
      id: "ws-confirmed",
      "data-key": "confirmed",
      disabled: f.mode === "mount",
    });
    confirmCtrl.el.toggleAttribute("data-disabled", f.mode === "mount");
    if (f.mode === "mount") {
      confirmCtrl.el.title = t.wsDialog.create.confirmOff;
    }

    const peek = h("code", { class: "cli-peek", lang: "en" });
    const line = h("code", { class: "cli-text", lang: "en" });
    const argv = (): string[] => {
      const path = /\s/.test(i.host_path) ? '"' + i.host_path + '"' : i.host_path;
      return [
        "pvm",
        "workspace",
        "create",
        f.id || "...",
        f.vm || "...",
        "--mode",
        f.mode,
        "--path",
        path,
        ...(f.readOnly ? ["--read-only"] : []),
        ...(f.confirmed ? ["-y"] : []),
      ];
    };
    const copied = h("span", { class: "sr-only", role: "status" });
    const cli = h(
      "details",
      { class: "cli" },
      h(
        "summary",
        {
          "data-key": "cli",
          onclick: (e) => {
            e.preventDefault();
            const from = this.el.getBoundingClientRect();
            cli.open = !cli.open;
            this.state.cli = cli.open;
            this.resize(from);
          },
        },
        icon("chevronRight", "sm"),
        h("span", { class: "cli-label" }, t.wsDialog.create.cli),
        peek,
      ),
      h("div", { class: "cli-term" }, line, copied, copier(() => argv().join(" "), t.wsDialog.create.copyCommand, "cli:copy", copied)),
    ) as HTMLDetailsElement;
    cli.open = this.state.cli;

    const patchCreate = () => {
      guest.textContent = "/workspace/" + (f.id === "" ? "<id>" : f.id);
      suggested.hidden = f.id !== i.suggested_id;
      const words = argv();
      peek.textContent = words.join(" ");
      line.replaceChildren(
        h("span", { class: "cli-prompt", "aria-hidden": "true" }, "> "),
        ...words.flatMap((w, at) => [at > 0 ? " " : "", w.startsWith("-") ? h("span", { class: "cli-flag" }, w) : w]),
      );
    };
    idInput.addEventListener("input", () => {
      f.id = idInput.value;
      this.state.idError = "";
      this.state.submitError = "";
      idInput.removeAttribute("aria-invalid");
      idError.replaceChildren();
      patchCreate();
    });
    readOnlyCtrl.box.addEventListener("change", () => {
      f.readOnly = readOnlyCtrl.box.checked;
      patchCreate();
    });
    confirmCtrl.box.addEventListener("change", () => {
      f.confirmed = confirmCtrl.box.checked;
      patchCreate();
    });
    patchCreate();

    const submit = () => {
      if (refused || this.state.submitting) {
        return;
      }
      if (f.vm === "") {
        this.state.submitError = t.workspaces.vmFirst;
        this.draw("part");
        return;
      }
      const taken = (data.workspaces ?? []).some((w) => w.id === f.id) || i.matches.some((x) => x.workspace.id === f.id);
      this.state.idError = !idRule.test(f.id) ? t.wsDialog.create.idBad : taken ? t.wsDialog.create.idTaken(f.id) : "";
      if (this.state.idError !== "") {
        this.draw("part");
        this.focusLocal("id");
        return;
      }
      this.state.submitting = true;
      this.state.submitError = "";
      this.draw("part");
      const need = readiness(vmNamed(f.vm));
      const create = (start: boolean) =>
        backend().CreateWorkspace({
          id: f.id,
          vm: f.vm,
          mode: f.mode,
          host_path: i.host_path,
          read_only: f.readOnly,
          confirmed: f.confirmed,
          start,
        });
      const keys = ["workspace:" + f.id];
      const run = need === "now" ? act(keys, () => create(false), true) : actStart(f.vm, () => create(true), true);
      void run.then((outcome) => {
        const problem = outcome.error ?? (outcome.task && !outcome.task.ok ? outcome.task.error || t.common.failed(outcome.task.title) : "");
        if (problem === "") {
          this.close();
          return;
        }
        if (this.closed) {
          toast(t.common.failed(t.wsDialog.create.submit), problem);
          return;
        }
        this.state.submitting = false;
        this.state.submitError = problem;
        this.draw("part");
      });
    };

    const back = () => {
      this.state.view = "open";
      this.state.submitError = "";
      this.draw("swap");
      this.focusLocal("foot:create");
    };

    const submitBtn = h(
      "button",
      {
        type: "submit",
        class: "btn btn--primary",
        disabled: refused || noVMs || this.state.submitting,
        "data-key": "foot:submit",
      },
      t.wsDialog.create.submit,
    );

    const submitErrEl = this.state.submitError !== "" && callout("danger", "alert", h("span", { lang: "en" }, this.state.submitError));

    return {
      title: [t.wsDialog.create.title],
      desc:
        this.state.from === "another" && m
          ? t.wsDialog.create.descAnother(mono(m.workspace.id))
          : this.state.from === "sub" && m
            ? t.wsDialog.create.descSub(mono(m.rel_path), mono(m.workspace.id))
            : null,
      body: [
        whereRow(i, null),
        h(
          "div",
          { class: "form-grid form-grid--id" },
          h("div", { class: "field" }, h("div", { class: "label-row" }, h("label", { class: "label", for: "ws-id" }, t.wsDialog.create.id), suggested), idInput),
          h("div", { class: "field" }, h("div", { class: "label-row" }, h("label", { class: "label", for: "ws-vm" }, t.wsDialog.create.vm)), vmSelect),
          h(
            "div",
            { class: "field field--span field--tight" },
            idError,
            h("p", { class: "hint", id: "ws-id-hint" }, ...t.wsDialog.create.idHint(guest)),
            vm && vm.state === "stopped" && h("p", { class: "hint", "data-part": "vm:" + vm.name }, ...t.wsDialog.create.startCreate(strong(vm.name))),
          ),
        ),
        h(
          "div",
          { class: "field", role: "radiogroup", "aria-labelledby": "ws-mode-label" },
          h("span", { class: "label", id: "ws-mode-label" }, t.wsDialog.create.mode),
          h("div", { class: "mode-grid" }, ...modes),
        ),
        creds,
        i.scan_truncated && h("p", { class: "hint", "data-part": "scan:truncated" }, t.wsDialog.create.scanTruncated),
        h("div", { class: "field" }, readOnlyCtrl.el, confirmCtrl.el),
        cli,
        submitErrEl,
      ],
      foot: [
        this.state.from !== "" && h("span", { class: "dialog-back" }, button(t.common.back, back, { kind: "ghost", icon: "arrowLeft", key: "foot:back" })),
        button(t.common.cancel, () => this.close(), { key: "foot:cancel" }),
        submitBtn,
      ],
      submit,
      first: "id",
    };
  }

  openView(): ViewSpec {
    const i = this.state.inspection!;
    const many = i.matches.length > 1;
    if (this.state.picked >= i.matches.length) {
      this.state.picked = 0;
    }
    const m = i.matches[this.state.picked];
    const ws = m.workspace;
    const vm = vmNamed(ws.vm);
    const vmState = vmStateOf(vm);
    const need = readiness(vm);
    const stopped = need === "start";
    const dir = i.host_path;
    const folder = () => mono(m.guest_target_path);

    this.ensureApps(ws.vm);
    const installed = this.state.apps.get(ws.vm) ?? [];

    const startThen = (call: () => Promise<void>) => {
      void actStart(ws.vm, () => backend().StartVM(ws.vm)).then((outcome) => {
        if (outcome.task?.ok) {
          void act([], call);
        }
      });
    };

    const onTerminal = () => {
      if (stopped) {
        this.askStart(ws.vm, t.wsDialog.ask.terminal(strong(ws.vm), folder()), t.wsDialog.ask.submit, t.wsDialog.ask.note, () => {
          startThen(() => backend().OpenWorkspaceTerminalAt(ws.id, dir));
        });
      } else {
        this.close();
        void act([], () => backend().OpenWorkspaceTerminalAt(ws.id, dir));
      }
    };

    const onFiles = () => {
      if (stopped) {
        this.askStart(ws.vm, t.wsDialog.ask.files(strong(ws.vm), folder()), t.wsDialog.ask.submit, t.wsDialog.ask.note, () => {
          runIn(ws.vm, ["workspace:" + ws.id], "start", (start) => backend().OpenWorkspaceFilesAt(ws.id, dir, start));
        });
      } else {
        this.close();
        runIn(ws.vm, ["workspace:" + ws.id], need, (start) => backend().OpenWorkspaceFilesAt(ws.id, dir, start));
      }
    };

    const onApp = (a: CatalogApp) => {
      if (!a.window) {
        if (stopped) {
          this.askStart(ws.vm, t.wsDialog.ask.app(strong(ws.vm), strong(a.name), folder()), t.wsDialog.ask.submit, t.wsDialog.ask.note, () => {
            startThen(() => backend().OpenWorkspaceTerminalApp(ws.id, dir, a.id));
          });
        } else {
          this.close();
          void act([], () => backend().OpenWorkspaceTerminalApp(ws.id, dir, a.id));
        }
      } else if (stopped) {
        this.askStart(ws.vm, t.wsDialog.ask.app(strong(ws.vm), strong(a.name), folder()), t.wsDialog.ask.submit, t.wsDialog.ask.note, () => {
          runIn(ws.vm, ["workspace:" + ws.id], "start", (start) => backend().RunWorkspaceCatalogApp(ws.id, dir, a.id, start));
        });
      } else {
        this.close();
        runIn(ws.vm, ["workspace:" + ws.id], need, (start) => backend().RunWorkspaceCatalogApp(ws.id, dir, a.id, start));
      }
    };

    const onSync = (direction: "push" | "pull") => {
      if (stopped) {
        const label = direction === "push" ? t.wsDialog.ask.submitPush : t.wsDialog.ask.submitPull;
        this.askStart(ws.vm, t.wsDialog.ask[direction](strong(ws.vm)), label, t.wsDialog.ask.noteSync, () => {
          void actStart(ws.vm, () => backend().StartVM(ws.vm)).then((outcome) => {
            if (outcome.task?.ok) {
              void act(["workspace:" + ws.id], () => backend().SyncWorkspace(ws.id, direction));
            }
          });
        });
      } else {
        this.close();
        void act(["workspace:" + ws.id], () => backend().SyncWorkspace(ws.id, direction));
      }
    };

    const onRun = () => {
      const target = this.state.target.trim();
      if (target === "") {
        this.state.targetError = t.wsDialog.open.runEmpty;
        this.draw("part");
        this.focusLocal("target");
        return;
      }
      if (stopped) {
        this.askStart(ws.vm, t.wsDialog.ask.command(strong(ws.vm), folder()), t.wsDialog.ask.submitRun, t.wsDialog.ask.note, () => {
          runIn(ws.vm, ["workspace:" + ws.id], "start", (start) => backend().RunWorkspaceAppAt(ws.id, dir, target, start));
        });
      } else {
        this.close();
        runIn(ws.vm, ["workspace:" + ws.id], need, (start) => backend().RunWorkspaceAppAt(ws.id, dir, target, start));
      }
    };

    const line = h(
      "div",
      { class: "ws-line" },
      h("div", { class: "ws-path", lang: "en" }, icon(ws.mode === "mount" ? "link" : "refresh", "sm"), h("span", null, ws.vm + ":" + ws.guest_path)),
      ws.mode === "sync" && button(t.wsDialog.open.push, () => onSync("push"), { size: "sm", icon: "upload", key: "sync:push", title: t.wsDialog.open.pushHint }),
      ws.mode === "sync" && button(t.wsDialog.open.pull, () => onSync("pull"), { size: "sm", icon: "download", key: "sync:pull", title: t.wsDialog.open.pullHint }),
    );

    const map =
      !m.exact &&
      h(
        "p",
        { class: "ws-map", lang: "en" },
        h("b", null, m.rel_path),
        icon("arrowRight", "sm"),
        h("span", { class: "sr-only", lang: language() }, t.wsDialog.open.mapsTo),
        h("span", null, ws.guest_path + "/", h("b", null, m.rel_path)),
      );

    const pick =
      many &&
      h(
        "div",
        { class: "ws-pick", role: "radiogroup", "aria-label": t.wsDialog.open.pick },
        ...i.matches.map((x, at) => {
          const ofState = vmStateOf(vmNamed(x.workspace.vm));
          const radio = h("input", {
            type: "radio",
            name: "ws-pick",
            id: "ws-pick-" + at,
            value: String(at),
            "data-key": "pick:" + at,
            onchange: () => {
              this.state.picked = at;
              this.ensureApps(x.workspace.vm);
              this.draw("part");
            },
          }) as HTMLInputElement;
          radio.checked = at === this.state.picked;
          return h(
            "label",
            { class: "radio-card" },
            radio,
            h(
              "span",
              null,
              h("span", { class: "ws-opt-head" }, h("strong", { lang: "en" }, x.workspace.id), badge(t.workspaces.modes[x.workspace.mode], modeKind[x.workspace.mode])),
              h("span", { class: "ws-opt-vm" }, dotEl(stateDot[ofState]), h("span", { lang: "en" }, x.workspace.vm), "· " + t.vms.state[ofState]),
              h("span", { class: "hint" }, ...lastTransfer(x.workspace)),
            ),
          );
        }),
      );

    const stoppedNote = stopped ? callout("info", "note", ...t.wsDialog.open.stopped(strong(ws.vm))) : null;
    if (stoppedNote) {
      stoppedNote.dataset.part = "stopped:" + ws.vm;
    }

    const bound = many
      ? h("div", { class: "ws-bound", "data-part": "bound:" + ws.id }, line, map)
      : h(
          "section",
          { class: "ws-bound", "aria-label": t.wsDialog.open.pick + " " + ws.id },
          h(
            "div",
            { class: "ws-head" },
            h("h3", { class: "ws-name", lang: "en" }, ws.id),
            badge(t.workspaces.modes[ws.mode], modeKind[ws.mode]),
            badge(ws.vm, "outline", icon("server", "sm")),
            badge(t.vms.state[vmState], stateKind[vmState]),
            ws.read_only && badge(t.wsDialog.open.readOnly, "outline", icon("lock", "sm")),
            h("span", { class: "hint ws-last" }, ...lastTransfer(ws)),
          ),
          line,
          map,
        );

    const appsSection =
      installed.length > 0 &&
      h(
        "div",
        { class: "field", role: "group", "aria-labelledby": "ws-apps-label" },
        h("div", { class: "label-row" }, h("span", { class: "label", id: "ws-apps-label" }, t.wsDialog.open.apps), h("span", { class: "hint" }, t.wsDialog.open.appsHint)),
        h(
          "div",
          { class: "app-pills", "data-part": "apps:" + ws.vm },
          ...installed.map((a) =>
            h(
              "button",
              {
                type: "button",
                class: "app-pill",
                "aria-label": a.window ? t.wsDialog.open.appWindow(a.name) : t.wsDialog.open.appTerminal(a.name),
                title: a.window ? t.wsDialog.open.appWindow(a.name) : t.wsDialog.open.appTerminal(a.name),
                "data-key": "app:" + a.id,
                onclick: () => onApp(a),
              },
              icon(a.window ? "window" : "terminal", "sm"),
              h("span", { lang: "en" }, a.name),
            ),
          ),
        ),
      );

    const targetError = fieldErrorEl(this.state.targetError, "ws-target-error");
    const targetInput = h("input", {
      type: "text",
      class: "input input--mono",
      id: "ws-target",
      value: this.state.target,
      placeholder: t.wsDialog.open.runPlaceholder,
      spellcheck: "false",
      autocomplete: "off",
      "aria-describedby": "ws-target-error",
      "aria-invalid": this.state.targetError !== "" ? "true" : undefined,
      "data-key": "target",
    }) as HTMLInputElement;
    targetInput.addEventListener("input", () => {
      this.state.target = targetInput.value;
      if (this.state.targetError !== "") {
        const from = this.el.getBoundingClientRect();
        this.state.targetError = "";
        targetInput.removeAttribute("aria-invalid");
        targetError.replaceChildren();
        this.resize(from);
      }
    });

    const toCreate = (from: "another" | "sub") => () => {
      this.state.view = "create";
      this.state.from = from;
      this.state.form = formFor(i, from);
      this.state.idError = "";
      this.state.submitError = "";
      this.draw("swap");
      this.focusLocal("id");
    };

    const runBtn = h("button", { type: "submit", class: "btn", "data-key": "run" }, t.wsDialog.open.run);

    return {
      wide: many,
      title: many ? [t.wsDialog.open.titleMulti] : m.exact ? t.wsDialog.open.titleExact(mono(ws.id)) : t.wsDialog.open.titleSub(mono(ws.id)),
      desc: many ? [t.wsDialog.open.descMulti(i.matches.length)] : m.exact ? null : t.wsDialog.open.descSub(mono(m.rel_path)),
      body: [
        whereRow(i, m),
        pick,
        bound,
        stoppedNote,
        h(
          "div",
          { class: "ws-go" },
          button(t.wsDialog.open.terminal, onTerminal, { kind: "primary", size: "lg", icon: "terminal", key: "go:terminal" }),
          button(t.wsDialog.open.files, onFiles, { size: "lg", icon: "files", key: "go:files" }),
        ),
        appsSection,
        h(
          "div",
          { class: "field" },
          h("label", { class: "label", for: "ws-target" }, t.wsDialog.open.runLabel),
          h("div", { class: "input-row" }, targetInput, runBtn),
          targetError,
        ),
      ],
      foot: [
        h(
          "span",
          { class: "dialog-back" },
          m.exact
            ? button(t.wsDialog.open.another, toCreate("another"), { kind: "ghost", icon: "plus", key: "foot:create" })
            : h(
                "button",
                { type: "button", class: "btn btn--ghost", "data-key": "foot:create", onclick: () => toCreate("sub")() },
                icon("plus"),
                ...t.wsDialog.open.bindSub(mono(m.rel_path)),
              ),
        ),
        button(t.wsDialog.close, () => this.close(), { key: "foot:cancel" }),
      ],
      submit: onRun,
      first: "go:terminal",
    };
  }

  blockedView(): ViewSpec {
    const i = this.state.inspection!;
    const kind = blockedKind(i);
    const glyphs: Record<"home" | "root" | "cred" | "data", IconName> = {
      home: "home",
      root: "drive",
      cred: "key",
      data: "box",
    };
    const showRules = i.exists && i.is_dir && i.blocked_reason !== "";
    const reasonNode: Child = kind === "" ? h("span", { lang: "en" }, i.blocked_reason + ".") : t.wsDialog.blocked.reason[kind];
    return {
      title: [t.wsDialog.blocked.title],
      body: [
        whereRow(i, null, true),
        h(
          "p",
          { role: "alert" },
          h("strong", null, reasonNode),
          showRules && (kind === "" ? " " : t.common.gap),
          showRules && t.wsDialog.blocked.intro,
        ),
        showRules &&
          h(
            "ul",
            { class: "ws-rules" },
            ...(Object.entries(t.wsDialog.blocked.rules) as ["home" | "root" | "cred" | "data", [string, string]][]).map(([rule, [what, why]]) =>
              h(
                "li",
                { class: "ws-rule", "data-current": rule === kind },
                icon(glyphs[rule]),
                h("span", null, h("strong", null, what), why),
                rule === kind && badge(t.wsDialog.blocked.current),
              ),
            ),
          ),
        h("p", { class: "hint" }, t.wsDialog.blocked.advice),
      ],
      foot: [
        button(t.common.cancel, () => this.close(), { key: "foot:cancel" }),
        button(t.wsDialog.blocked.submit, () => this.pickAnotherFolder(), { kind: "primary", icon: "folder", key: "blocked:choose" }),
      ],
      first: "blocked:choose",
    };
  }

  draw(how: "part" | "swap"): void {
    const key = heldKey(this.el);
    const before = this.el.getBoundingClientRect();
    this.sizing?.cancel();
    const old = this.el.querySelector<HTMLElement>(":scope > .dialog-form:not(.dialog-ghost)");
    const scrolled = old?.querySelector(".dialog-body")?.scrollTop ?? 0;
    for (const ghost of this.el.querySelectorAll(".dialog-ghost")) {
      ghost.remove();
    }

    this.view = this.buildView();
    const body = h("div", { class: "dialog-body" }, ...this.view.body);
    const form = h(
      "form",
      {
        method: "dialog",
        class: "dialog-form",
        novalidate: true,
        onsubmit: (e) => {
          e.preventDefault();
          this.view?.submit?.();
        },
      },
      h(
        "div",
        { class: "dialog-head" },
        h("h2", { class: "dialog-title", id: "ws-dialog-title" }, ...this.view.title),
        this.view.desc && h("p", { class: "dialog-desc" }, ...this.view.desc),
      ),
      body,
      h("div", { class: "dialog-foot" }, ...this.view.foot),
    );

    const moving = !isCalm() && this.el.open && before.height > 0;
    if (how === "swap" && old && moving) {
      old.classList.add("dialog-ghost");
      old.inert = true;
      old.setAttribute("aria-hidden", "true");
      for (const el of old.querySelectorAll("[id]")) {
        el.removeAttribute("id");
      }
      this.el.append(form);
      old.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 120, easing: "ease-out", fill: "forwards" }).onfinish = () => old.remove();
      form.animate(
        [
          { opacity: 0, transform: "translateY(6px)" },
          { opacity: 1, transform: "none" },
        ],
        { duration: 200, delay: 50, easing: easeOut, fill: "backwards" },
      );
    } else {
      this.el.replaceChildren(form);
    }
    this.el.classList.toggle("dialog--pick", this.view.wide === true);
    if (old) {
      this.resize(before);
    }

    const shown = new Set<string>();
    for (const el of form.querySelectorAll<HTMLElement>("[data-part]")) {
      const partName = el.dataset.part ?? "";
      shown.add(partName);
      if (how === "part" && moving && !this.parts.has(partName)) {
        el.classList.add("enter");
      }
    }
    this.parts = shown;
    body.scrollTop = how === "swap" ? 0 : scrolled;
    edges(body);
    this.focusLocal(key);
  }
}

export function openWorkspaceFolderDialog(dir: string): void {
  if (active && !active.closed) {
    active.inspect(dir, "swap");
    return;
  }
  active = new DialogSession(dir);
}
