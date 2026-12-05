// One VM's page: its state at a glance and, in tabs, its snapshot, port
// maps, mounts, programs and the settings that need a stop.

import { backend, errorText, type CatalogApp, type Mount, type PortMap, type Snapshot, type Task, type VM } from "./api";
import { badge, banner, button, callout, checkbox, command, dialog, dot, field, h, input, loading, mono, moreButton, setFieldError, type Child } from "./dom";
import { t } from "./i18n";
import { icon, type IconName } from "./icons";
import { launch, programOf } from "./apps";
import { act, actStart, busy, data, memory, nav } from "./store";
import {
  deleteDialog,
  exitDialog,
  installDialog,
  openFiles,
  openTerminal,
  qemuDialog,
  resizeDialog,
  settingsDialog,
  stageBars,
  stateKind,
  status,
  strong,
  vmAppDialog,
} from "./vms";

type Tab = "overview" | "snapshot" | "ports" | "mounts" | "apps" | "advanced";
const tabs: { id: Tab; icon: IconName }[] = [
  { id: "overview", icon: "server" },
  { id: "snapshot", icon: "camera" },
  { id: "ports", icon: "ports" },
  { id: "mounts", icon: "folder" },
  { id: "apps", icon: "grid" },
  { id: "advanced", icon: "sliders" },
];
let tab: Tab = "overview";

// What the tabs read for the VM shown, beyond its row in the VM list.
interface Detail {
  vm: string;
  snapshot?: Snapshot;
  ports?: PortMap[];
  mounts?: Mount[];
  apps?: CatalogApp[];
  errors: Partial<Record<"snapshot" | "ports" | "mounts" | "apps", string>>;
}
let detail: Detail = { vm: "", errors: {} };

async function load(name: string): Promise<void> {
  const d: Detail = { vm: name, errors: {} };
  const read = <T>(key: keyof Detail["errors"], call: () => Promise<T>, put: (v: T) => void): Promise<void> =>
    call().then(put, (e) => void (d.errors[key] = errorText(e)));
  await Promise.all([
    read("snapshot", () => backend().Snapshot(name), (v) => (d.snapshot = v)),
    read("ports", () => backend().Ports(name), (v) => (d.ports = v)),
    read("mounts", () => backend().Mounts(name), (v) => (d.mounts = v)),
    read("apps", () => backend().InstalledApps(name), (v) => (d.apps = v)),
  ]);
  if (nav.vm === name) {
    detail = d;
    redrawn = "";
    draw();
  }
}

// reload reads the tabs again after an action on the VM.
const reload = (): void => void load(nav.vm);

// run is act for the actions of this page: they re-read what it shows.
function run(keys: string[], call: () => Promise<Task>): void {
  void act(keys, call).then(reload);
}

export function enter(): void {
  if (detail.vm !== nav.vm) {
    detail = { vm: nav.vm, errors: {} };
    tab = "overview";
  }
  reload();
}

const current = (): VM | undefined => data.vms?.find((vm) => vm.name === nav.vm);

function head(vm: VM): HTMLElement {
  const { working, waiting } = status(vm);
  const locked = working && !waiting;
  const k = (a: string) => "vmpage:" + a;
  const starting = vm.state === "starting";
  return h(
    "header",
    { class: "page-head page-head--vm" },
    h(
      "button",
      { type: "button", class: "back", "data-key": k("back"), onclick: () => nav.go("vms") },
      icon("arrowLeft", "sm"),
      t.nav.vms,
    ),
    h(
      "div",
      { class: "vm-title" },
      h(
        "h1",
        { class: "page-title" },
        h("span", { lang: "en" }, vm.name),
        badge(starting && vm.stage !== "" ? t.vms.startingAt(vm.stage) : t.vms.state[vm.state], stateKind[vm.state], dot(starting)),
        vm.default && badge(t.common.isDefault, "accent"),
      ),
      h("p", { class: "page-sub" }, mono(vm.image)),
    ),
    h(
      "div",
      { class: "page-actions" },
      vm.state === "stopped"
        ? button(t.vms.start, () => void actStart(vm.name, () => backend().StartVM(vm.name)).then(reload), {
            kind: "primary",
            icon: "play",
            disabled: locked,
            key: k("power"),
          })
        : button(t.vms.stop, () => run(["vm:" + vm.name], () => backend().StopVM(vm.name)), { icon: "stop", disabled: locked, key: k("power") }),
      button(
        t.common.terminal,
        () => openTerminal(vm, vm.name, () => t.vms.startTerminal(strong(vm.name)), () => backend().OpenTerminal(vm.name)),
        { icon: "terminal", disabled: locked, key: k("terminal") },
      ),
      button(t.common.files, () => openFiles(vm), { icon: "files", disabled: working, key: k("files") }),
      moreButton(
        t.common.moreFor(vm.name),
        [
          { label: t.vms.runItem, icon: "window", action: () => vmAppDialog(vm), disabled: working },
          { label: t.vms.setDefault, icon: "star", action: () => run(["vm:" + vm.name], () => backend().SetDefaultVM(vm.name)), disabled: waiting || vm.default },
          { label: t.vms.remove, icon: "trash", action: () => deleteDialog(vm), danger: true, divided: true },
        ],
        { disabled: locked, key: k("more") },
      ),
    ),
    starting && h("div", { class: "vm-stages" }, stageBars(vm.stage, true)),
  );
}

function tabList(vm: VM): HTMLElement {
  const buttons = tabs.map(({ id, icon: name }) =>
    h(
      "button",
      {
        type: "button",
        role: "tab",
        id: "vmtab-" + id,
        "aria-controls": "vm-panel",
        "aria-selected": String(tab === id),
        tabindex: tab === id ? 0 : -1,
        "data-key": "vmtab:" + id,
        onclick: () => {
          tab = id;
          draw();
        },
      },
      icon(name, "sm"),
      t.vm.tabs[id],
    ),
  );
  const el = h("div", { class: "tabs", role: "tablist", "aria-label": vm.name }, ...buttons);
  el.addEventListener("keydown", (e) => {
    const i = tabs.findIndex((x) => x.id === tab);
    const step = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
    if (step !== 0) {
      e.preventDefault();
      tab = tabs[(i + step + tabs.length) % tabs.length].id;
      draw();
      (document.querySelector(`[data-key="vmtab:${tab}"]`) as HTMLElement | null)?.focus();
    }
  });
  return el;
}

const stat = (name: IconName, label: string, ...value: Child[]): HTMLElement =>
  h("div", { class: "stat" }, h("div", { class: "stat-k" }, icon(name, "sm"), label), h("div", { class: "stat-v" }, ...value));

function overview(vm: VM): Child[] {
  const exit = data.exits?.find((e) => e.name === vm.exit);
  const exitName = vm.exit === "direct" ? t.common.direct : vm.exit === "noexit" ? t.common.noexit : vm.exit;
  return [
    vm.state === "failed" && vm.hint !== "" && callout("danger", "alert", h("span", { lang: "en" }, vm.hint)),
    h(
      "div",
      { class: "stat-grid" },
      stat("power", t.vm.state, t.vms.state[vm.state]),
      stat("cpu", t.vm.cpuMemory, t.vms.cpus(vm.cpus), " · ", memory(vm.mem_mb)),
      stat("drive", t.vm.disk, vm.disk_gb + " GB"),
      stat("clock", t.vm.snapshot, detail.snapshot?.exists ? (detail.snapshot.consumed ? t.vm.snapUsed : t.vm.snapReady) : t.vm.snapNone),
    ),
    h(
      "section",
      { class: "panel" },
      h(
        "dl",
        { class: "kv kv--wide" },
        h("dt", null, t.vm.exit),
        h(
          "dd",
          null,
          h("span", { lang: "en" }, exitName),
          !vm.exit_own && badge(t.vm.followsDefault),
          button(t.vm.change, () => exitDialog(vm), { size: "sm", kind: "ghost", key: "vmpage:exit" }),
        ),
        exit && h("dt", null, t.vm.tzLocale),
        exit && h("dd", { lang: "en" }, [exit.tz.replace("(auto)", ""), exit.locale].filter(Boolean).join(" · ") || "-"),
        h("dt", null, t.vm.image),
        h("dd", null, mono(vm.image)),
        h("dt", { lang: "en" }, "QEMU"),
        h(
          "dd",
          null,
          vm.qemu === "" ? h("span", null, t.vm.qemuDefault(data.state?.qemu.default_label ?? "")) : mono(vm.qemu),
          vm.avx && badge("AVX", "outline"),
          h("button", { type: "button", class: "linkbtn", "data-key": "vmpage:to-adv", onclick: () => ((tab = "advanced"), draw()) }, t.vm.changeUnder),
        ),
      ),
    ),
  ];
}

function snapshotTab(vm: VM): Child[] {
  const s = detail.snapshot;
  // QEMU cannot migrate a WHPX VM, so `pvm snapshot create` refuses there
  const whpx = data.state?.accel === "whpx";
  const working = busy.has("vm:" + vm.name);
  const save = (): void =>
    void dialog({
      title: [t.vm.saveTitle(vm.name)],
      content: [h("p", null, t.vm.saveText), s?.exists && callout("warn", "note", t.vm.saveReplaces)],
      submit: t.vm.saveSubmit,
      submitIcon: "camera",
      narrow: true,
      onSubmit: () => run(["vm:" + vm.name], () => backend().SaveSnapshot(vm.name, true)),
    });
  const remove = (): void =>
    void dialog({
      title: [t.vm.removeSnapTitle(vm.name)],
      content: [h("p", null, t.vm.removeSnapText)],
      submit: t.vm.removeSnap,
      submitIcon: "trash",
      danger: true,
      narrow: true,
      onSubmit: () => run(["vm:" + vm.name], () => backend().RemoveSnapshot(vm.name, true)),
    });
  return [
    h(
      "div",
      { class: "block-head" },
      h("p", { class: "hint" }, t.vm.snapText),
      button(t.vm.saveSnap, save, { kind: "primary", size: "sm", icon: "camera", disabled: working || vm.state !== "ready" || whpx, key: "vmpage:snap" }),
    ),
    whpx && callout("info", "note", t.vm.snapWHPX),
    !whpx && vm.state !== "ready" && h("p", { class: "hint" }, t.vm.snapNeedsRunning),
    detail.errors.snapshot && banner(t.vm.readError, detail.errors.snapshot),
    !s && !detail.errors.snapshot && loading(),
    s &&
      (s.exists
        ? h(
            "div",
            { class: "list" },
            h(
              "div",
              { class: "li" },
              icon("camera"),
              h(
                "div",
                { class: "grow" },
                h("div", { class: "li-name" }, t.vm.snapName, badge(s.consumed ? t.vm.snapUsed : t.vm.snapReady, s.consumed ? "" : "ok")),
                h("div", { class: "li-sub" }, t.vm.snapMeta(new Date(s.created_at).toLocaleString(), t.vms.cpus(s.cpus), memory(s.mem_mb), s.build)),
                s.build !== "" && vm.qemu !== "" && s.build !== vm.qemu && h("div", { class: "li-sub li-sub--warn" }, t.vm.snapOtherBuild(s.build)),
              ),
              button(t.vm.removeSnap, remove, { size: "sm", kind: "ghost", icon: "trash", disabled: working, key: "vmpage:snaprm" }),
            ),
          )
        : h("div", { class: "empty-inline" }, icon("camera", "lg"), h("p", null, t.vm.snapEmpty))),
  ];
}

// The add form keeps what is typed across redraws.
const hostPort = input({ class: "input input--mono", inputmode: "numeric", placeholder: "8080", id: "vm-port-host", "data-key": "vmpage:port-host" });
const guestPort = input({ class: "input input--mono", inputmode: "numeric", placeholder: "80", id: "vm-port-guest", "data-key": "vmpage:port-guest" });
const udp = checkbox(["UDP"], false, { "data-key": "vmpage:port-udp" });

function portNumber(el: HTMLInputElement): number | null {
  const n = Number(el.value.trim());
  if (!/^\d+$/.test(el.value.trim()) || n < 1 || n > 65535) {
    setFieldError(el, t.vm.portRange);
    return null;
  }
  setFieldError(el, "");
  return n;
}

function portsTab(vm: VM): Child[] {
  const working = busy.has("vm:" + vm.name);
  const add = (): void => {
    const hp = portNumber(hostPort);
    const gp = portNumber(guestPort);
    if (hp === null || gp === null) {
      return;
    }
    const isUdp = udp.box.checked;
    run(["vm:" + vm.name], () => backend().MapPort(vm.name, hp, gp, isUdp));
    hostPort.value = guestPort.value = "";
  };
  const ports = detail.ports;
  return [
    h("p", { class: "hint" }, t.vm.portsText, " ", mono("pvm map " + vm.name + " 8080:80")),
    detail.errors.ports && banner(t.vm.readError, detail.errors.ports),
    !ports && !detail.errors.ports && loading(),
    ports &&
      (ports.length > 0
        ? h(
            "div",
            { class: "list" },
            ...ports.map((p) =>
              h(
                "div",
                { class: "li" },
                icon("ports"),
                h(
                  "div",
                  { class: "grow" },
                  h("div", { class: "li-name" }, mono("127.0.0.1:" + p.host_port), " → ", mono(vm.name + ":" + p.guest_port)),
                  h("div", { class: "li-sub" }, p.proto.toUpperCase()),
                ),
                button(t.vm.remove, () => run(["vm:" + vm.name], () => backend().UnmapPort(p.host_port, p.proto === "udp")), {
                  size: "sm",
                  kind: "ghost",
                  disabled: working,
                  label: t.vm.removePort(p.host_port),
                  key: "vmpage:unmap:" + p.host_port + p.proto,
                }),
              ),
            ),
          )
        : h("p", { class: "hint" }, t.vm.noPorts)),
    h(
      "section",
      { class: "panel panel--pad" },
      h("h3", { class: "block-title" }, t.vm.addPort),
      h(
        "div",
        { class: "inline-form" },
        field(t.vm.hostPort, hostPort),
        h("span", { class: "inline-arrow", "aria-hidden": "true" }, "→"),
        field(t.vm.guestPort, guestPort),
        udp.el,
        button(t.vm.add, add, { kind: "primary", disabled: working, key: "vmpage:map" }),
      ),
    ),
  ];
}

function mountDialog(vm: VM): void {
  const host = input({ class: "input input--mono", readonly: true, placeholder: t.vm.noFolder });
  const guest = input({ class: "input input--mono", placeholder: "/mnt/work", value: "/mnt/work" });
  const ro = checkbox([t.vm.readOnly], false);
  dialog({
    title: [t.vm.mountTitle(vm.name)],
    text: [t.vm.mountText],
    content: [
      field(
        t.vm.hostFolder,
        h(
          "div",
          { class: "input-row" },
          host,
          button(t.vm.choose, () => void backend().PickFolder().then((p) => p !== "" && (host.value = p)), { size: "sm" }),
        ),
      ),
      field(t.vm.guestPath, guest),
      ro.el,
    ],
    submit: t.vm.mount,
    submitIcon: "folder",
    validate: () => {
      if (host.value === "") {
        setFieldError(host, t.vm.noFolder);
        return false;
      }
      if (!guest.value.startsWith("/")) {
        setFieldError(guest, t.vm.absolute);
        return false;
      }
      return true;
    },
    onSubmit: () => run(["vm:" + vm.name], () => backend().AddMount(vm.name, host.value, guest.value.trim(), ro.box.checked)),
  });
}

function mountsTab(vm: VM): Child[] {
  const working = busy.has("vm:" + vm.name);
  const mounts = detail.mounts;
  const spaces = (data.workspaces ?? []).filter((w) => w.vm === vm.name);
  // `pvm mount` needs virtio-9p, which no QEMU for Windows has
  const build = data.qemuBuilds?.find((b) => (vm.qemu !== "" ? b.id === vm.qemu : b.default));
  const no9p = build !== undefined && !build.virtio_9p;
  return [
    h("div", { class: "block-head" }, h("p", { class: "hint" }, t.vm.mountsText), button(t.vm.mountFolder, () => mountDialog(vm), { size: "sm", icon: "plus", disabled: working || no9p, key: "vmpage:mount" })),
    no9p && callout("info", "note", t.vm.no9p),
    detail.errors.mounts && banner(t.vm.readError, detail.errors.mounts),
    !mounts && !detail.errors.mounts && loading(),
    mounts &&
      (mounts.length > 0
        ? h(
            "div",
            { class: "list" },
            ...mounts.map((m) =>
              h(
                "div",
                { class: "li" },
                icon("link"),
                h(
                  "div",
                  { class: "grow" },
                  h("div", { class: "li-name" }, mono(m.host), " → ", mono(m.guest)),
                  h("div", { class: "li-sub" }, m.read_only ? t.vm.readOnly : t.vm.readWrite),
                ),
                button(t.vm.unmount, () => run(["vm:" + vm.name], () => backend().RemoveMount(vm.name, m.guest)), {
                  size: "sm",
                  kind: "ghost",
                  disabled: working,
                  label: t.vm.unmountNamed(m.guest),
                  key: "vmpage:unmount:" + m.guest,
                }),
              ),
            ),
          )
        : h("p", { class: "hint" }, t.vm.noMounts)),
    h("h3", { class: "block-title" }, t.vm.workspaces),
    spaces.length > 0
      ? h(
          "div",
          { class: "list" },
          ...spaces.map((w) =>
            h(
              "div",
              { class: "li" },
              icon("folder"),
              h("div", { class: "grow" }, h("div", { class: "li-name", lang: "en" }, w.id, " ", badge(w.mode, "outline")), h("div", { class: "li-sub" }, mono(w.host_path), " → ", mono(w.guest_path))),
            ),
          ),
          h("div", { class: "li li--foot" }, button(t.vm.toWorkspaces, () => nav.go("workspaces"), { size: "sm", kind: "ghost", key: "vmpage:ws" })),
        )
      : h("p", { class: "hint" }, t.vm.noWorkspaces),
  ];
}

function appsTab(vm: VM): Child[] {
  const apps = detail.apps;
  const working = busy.has("vm:" + vm.name);
  return [
    h(
      "div",
      { class: "block-head" },
      h("h3", { class: "block-title" }, t.vm.installed),
      h(
        "div",
        { class: "row-gap" },
        button(t.vms.appSettings, () => settingsDialog(vm), { size: "sm", icon: "sliders", key: "vmpage:appset" }),
        button(t.vm.install, () => installDialog(vm), { size: "sm", icon: "download", disabled: vm.state !== "ready", key: "vmpage:install" }),
      ),
    ),
    detail.errors.apps && banner(t.vm.readError, detail.errors.apps),
    !apps && !detail.errors.apps && loading(),
    apps &&
      (apps.length > 0
        ? h(
            "div",
            { class: "list" },
            ...apps.map((app) =>
              h(
                "div",
                { class: "li" },
                icon(app.window ? "window" : "terminal"),
                h("div", { class: "grow" }, h("div", { class: "li-name", lang: "en" }, app.name), h("div", { class: "li-sub" }, app.window ? t.vm.graphical : t.vm.inTerminal(app.start))),
                app.window &&
                  button(t.vm.open, () => launch({ key: vm.name + "/" + app.id, vm: vm.name, kind: "catalog", id: app.id, name: app.name, program: programOf(app.start) }), {
                    size: "sm",
                    disabled: working,
                    key: "vmpage:open:" + app.id,
                  }),
              ),
            ),
          )
        : h("p", { class: "hint" }, t.vms.noneInstalled)),
  ];
}

function advancedTab(vm: VM): Child[] {
  const { waiting } = status(vm);
  const working = busy.has("vm:" + vm.name);
  const row = (title: string, hint: Child, control: Child): HTMLElement =>
    h("div", { class: "setting" }, h("div", { class: "setting-main" }, h("span", { class: "setting-title" }, title), h("p", { class: "hint" }, hint)), control);
  return [
    h(
      "section",
      { class: "panel" },
      row(t.vm.qemuTitle, t.vm.qemuHint, button(t.vm.change, () => qemuDialog(vm), { size: "sm", disabled: waiting, key: "vmpage:qemu" })),
      row(t.vm.resourcesTitle, h("span", null, t.vms.cpus(vm.cpus), " · ", memory(vm.mem_mb), " · ", vm.disk_gb + " GB"), button(t.vms.resize, () => resizeDialog(vm), { size: "sm", disabled: waiting, key: "vmpage:resize" })),
      row(
        t.vm.defaultTitle,
        t.vm.defaultHint,
        vm.default
          ? h(
              "div",
              { class: "row-gap" },
              badge(t.common.isDefault, "accent"),
              button(t.vm.clearDefault, () => run(["vm:" + vm.name], () => backend().ClearDefaultVM()), { size: "sm", kind: "ghost", disabled: working, key: "vmpage:undefault" }),
            )
          : button(t.vms.setDefault, () => run(["vm:" + vm.name], () => backend().SetDefaultVM(vm.name)), { size: "sm", disabled: working, key: "vmpage:default" }),
      ),
      row(t.vm.deleteTitle, t.vm.deleteHint, button(t.vm.deleteNamed(vm.name), () => deleteDialog(vm), { size: "sm", kind: "danger", key: "vmpage:delete" })),
    ),
    h("p", { class: "hint" }, t.vm.cli, " ", command("pvm ssh " + vm.name)),
  ];
}

const panels: Record<Tab, (vm: VM) => Child[]> = {
  overview,
  snapshot: snapshotTab,
  ports: portsTab,
  mounts: mountsTab,
  apps: appsTab,
  advanced: advancedTab,
};

const page = h("div", { class: "page" });
const panel = h("div", { class: "page-body", id: "vm-panel", role: "tabpanel" });
let redrawn = "";

function draw(): void {
  const vm = current();
  if (!vm) {
    return;
  }
  // a redraw keeps the form fields of the ports tab
  const signature = JSON.stringify([t.vm.tabs.overview, vm, tab, detail, data.exits, data.workspaces, busy.entries(), data.state?.qemu.default_label]);
  if (signature === redrawn && page.isConnected) {
    return;
  }
  redrawn = signature;
  panel.setAttribute("aria-labelledby", "vmtab-" + tab);
  const top = h("div", { class: "vm-top" }, head(vm), tabList(vm));
  panel.replaceChildren(...(panels[tab](vm).filter(Boolean) as (Node | string)[]));
  page.replaceChildren(top, panel);
}

export function render(): HTMLElement {
  const vm = current();
  if (!vm) {
    if (data.vms !== null) {
      // the VM was deleted, here or elsewhere
      redrawn = "";
      return h(
        "div",
        { class: "page" },
        h(
          "div",
          { class: "page-body" },
          h("p", { class: "hint" }, t.vm.gone(nav.vm)),
          button(t.nav.vms, () => nav.go("vms"), { icon: "arrowLeft", key: "vmpage:gone" }),
        ),
      );
    }
    return h("div", { class: "page" }, h("div", { class: "page-body" }, data.errors.vms ? banner(t.vms.readError, data.errors.vms) : loading()));
  }
  draw();
  return page;
}
