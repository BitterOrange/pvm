import { backend, type AppPlugin, type CatalogApp, type CreateRequest, errorText, type Image, type QEMUBuild, type Task } from "./api";
import { banner, button, callout, command, field, focusKey, fold, h, input, mono, optionNodes, redraw, select, type Child, type OptionGroup } from "./dom";
import { folded, settingsGuide, startConfig } from "./guide";
import { onLanguage, t } from "./i18n";
import { icon } from "./icons";
import { cpuControl, sizeControl } from "./resources";
import * as jobs from "./jobs";
import { stepTree, type Tree } from "./progress";
import { actStart, busy, createForm, data, nav, onChange, refresh, toast } from "./store";
import * as tasks from "./tasks";
import { appSettingsForm, choicesIn, configFlags, newAppConfig, qemuControls, recommendations, routeChoices, stageBars } from "./vms";

// The CLI's rules: vm.ValidateName and the user rule of vm.ValidateSpec.
const nameRule = /^[a-zA-Z][a-zA-Z0-9_-]{0,31}$/;
const userRule = /^[a-z_][a-z0-9_-]{0,31}$/;

// The controls live as long as the page: the words around them are laid
// out again when the language changes, and what was typed stays.
const name = input({ class: "input input--mono", spellcheck: "false", autocomplete: "off", "data-key": "create:name" });
const image = select([], "");
const user = input({ class: "input input--mono", spellcheck: "false", autocomplete: "off" });
const cpus = cpuControl("create:cpus", true);
const mem = sizeControl("create:mem", () => t.create.memory, 1, 1);
const disk = sizeControl("create:disk", () => t.create.disk, 10, 1);
// the disk slider ends here; the CLI takes more
const diskMost = 500;
const exit = select([], "");
const qemu = qemuControls();
// The App settings as the dialog holds them. The form starts from the
// recommended way to work; the guide shows what passes between this
// computer and the VM's windows, and sets it through this form.
const settings = appSettingsForm("create", { live: false });
settings.load(startConfig);
const guide = settingsGuide(settings, "create");
guide.sync();
const renderCpus = settings.render;
// kept holds the last request made under each name until it succeeds or
// the form is reset: a failed create whose VM does not exist runs again
// with it. task is the id it ran as, once known.
const kept = new Map<string, { request: CreateRequest; task: number }>();
// filled is the request the form was filled in with, from a VM that was
// deleted to be created again, and fromFilled the last request made of
// that form: once it succeeds, also as a retry, the form is its own again.
let filled: CreateRequest | null = null;
let fromFilled: CreateRequest | null = null;
// A select the form was filled in for takes that value once its list has
// it. One the list does not have stays without a choice, for the user to
// make: another exit or image is not picked for them.
const asked = new Map<HTMLSelectElement, string>();
// the programs to tick once the catalog is read
let askedApps: string[] | null = null;
const settingKeys = ["clipboard", "drop", "notifications", "audio", "audio_silence", "render_cpus", "scale", "keyring", "passkeys", "gpu", "motion"] as const;

// the renderer CPUs an untouched slider stands for: pvm's default, or
// those of the VM the form was filled in from
const renderBase = (): string => filled?.app_config.render_cpus || newAppConfig.render_cpus;
// the renderer slider ends at the vCPUs chosen above
function fitRender(): void {
  renderCpus.setMost(cpus.value());
  if (!renderCpus.touched()) {
    renderCpus.load(renderBase());
  }
}
cpus.range.addEventListener("input", fitRender);
fitRender();
const imageNote = h("div", { class: "slot" });
const exitWarning = h("div", { class: "slot" });
const programs = h("div", { class: "form-grid form-grid--3", role: "group" });
const problem = h("div", { class: "slot" });
const filledNote = h("div", { class: "slot" });
// the commands the form will run, as it is filled in
const preview = h("div", { class: "cmd-list" });

let images: Image[] = [];
let catalog: CatalogApp[] | null = null;
// plugins say which App settings their apps want
let plugins: AppPlugin[] = [];
let programBoxes: HTMLInputElement[] = [];
// the default exit when it names an exit that was removed
let goneExit = "";
// failure is what could not be read, or why the backend refused
let failure: { what: "imagesError" | "defaultsError" | "catalogError" | ""; detail: string } | null = null;
// a value the user typed is not replaced by a default read later
const typed = new Set<HTMLElement>();
const fields = [name, user, cpus.range, mem.range, disk.range, exit, image, qemu.build];
for (const el of fields) {
  el.addEventListener("input", () => {
    typed.add(el);
    if (el instanceof HTMLSelectElement) {
      asked.delete(el);
    }
  });
}

const checks: [HTMLElement, () => string][] = [
  [
    name,
    () => {
      if (!nameRule.test(name.value)) {
        return t.create.nameBad;
      }
      return data.vms?.some((vm) => vm.name === name.value) ? t.create.nameTaken(name.value) : "";
    },
  ],
  [image, () => (image.value === "" ? t.create.imageMissing : "")],
  [user, () => (userRule.test(user.value) ? "" : t.create.userBad)],
  [exit, () => (exit.value === "" ? t.create.exitMissing : "")],
  [renderCpus.num, () => (renderCpus.bad() ? t.appConfig.renderCpusRange(cpus.value()) : "")],
];

function complain(el: HTMLElement, message: string, slot: Element | null | undefined): void {
  slot?.replaceChildren(...(message === "" ? [] : [icon("alert", "sm"), h("span", null, message)]));
  if (message === "") {
    el.removeAttribute("aria-invalid");
  } else {
    el.setAttribute("aria-invalid", "true");
  }
}

function validate(only?: HTMLElement): boolean {
  let ok = true;
  for (const [el, check] of checks) {
    if (only && el !== only) {
      continue;
    }
    const message = check();
    complain(el, message, el.closest(".field")?.querySelector(".field-error"));
    ok = ok && message === "";
  }
  return ok;
}

for (const el of checks.map(([control]) => control)) {
  el.addEventListener("change", () => validate(el));
  // an error goes away as it is fixed, not at the click that leaves the
  // field: the form would move under that click
  el.addEventListener("input", () => {
    if (el.hasAttribute("aria-invalid")) {
      validate(el);
    }
  });
}

function showImageNote(): void {
  const chosen = images.find((i) => i.spec === image.value);
  redraw(imageNote, chosen && !chosen.golden ? chosen.spec : "", () => [
    chosen && !chosen.golden && callout("info", "note", ...t.create.imageRaw(h("strong", { lang: "en" }, chosen.spec))),
  ]);
}
image.addEventListener("change", showImageNote);

function setOptions(el: HTMLSelectElement, groups: OptionGroup[], fallback: string): void {
  const before = el.value;
  const options = choicesIn(groups);
  el.replaceChildren(...optionNodes(groups));
  const want = asked.get(el);
  if (want !== undefined) {
    el.value = want;
    if (!options.some((o) => o.value === want)) {
      el.selectedIndex = -1;
    }
    return;
  }
  const wanted = typed.has(el) && options.some((o) => o.value === before) ? before : fallback;
  el.value = options.some((o) => o.value === wanted) ? wanted : (options[0]?.value ?? "");
}

function fillImages(): void {
  setOptions(
    image,
    [{ label: "", options: images.map((i) => ({ value: i.spec, label: i.golden ? i.spec : t.create.notPrepared(i.spec) })) }],
    image.value !== "" ? image.value : (images.find((i) => i.golden)?.spec ?? ""),
  );
  showImageNote();
}

// freeName is the first devN no VM has.
function freeName(): string {
  let n = 1;
  while (data.vms?.some((vm) => vm.name === "dev" + n)) {
    n++;
  }
  return "dev" + n;
}

function fillPrograms(): void {
  if (!catalog) {
    return;
  }
  const checked = askedApps ?? programBoxes.filter((b) => b.checked).map((b) => b.value);
  askedApps = null;
  // graphical programs first, as the VM's Apps tab lists them
  const boxes = [...catalog].sort((a, b) => Number(b.window) - Number(a.window)).map((app) => {
    const box = h("input", { type: "checkbox", value: app.id });
    box.checked = checked.includes(app.id);
    return { box, el: h("label", { class: "check check--two" }, box, h("span", null, h("span", { lang: "en" }, app.name), h("small", null, app.window ? t.vm.graphical : t.create.commandLine))) };
  });
  programBoxes = boxes.map((c) => c.box);
  programs.replaceChildren(...boxes.map((c) => c.el));
  if (catalog.length === 0) {
    programs.replaceChildren(h("p", { class: "hint" }, t.create.catalogEmpty));
  }
  tellPicked();
}

// tellPicked tells the guide which graphical programs are ticked: they
// are what its hint about the keyring, the clipboard and, for a browser,
// passkeys is for. What the plugins of the programs recommend comes first.
function tellPicked(): void {
  const ticked = new Set(programBoxes.filter((b) => b.checked).map((b) => b.value));
  guide.picked((catalog ?? []).filter((app) => app.window && ticked.has(app.id)));
  guide.recommend(recommendations(plugins.filter((p) => ticked.has(p.id))));
}
programs.addEventListener("change", tellPicked);

function showProblem(): void {
  redraw(problem, failure, () => [failure && banner(failure.what === "" ? "" : t.create[failure.what], failure.detail)]);
}

function showFilled(): void {
  redraw(filledNote, filled?.name ?? "", () => [filled && callout("info", "note", ...t.create.filledFrom(h("strong", { lang: "en" }, filled.name)))]);
}

function showExitWarning(): void {
  redraw(exitWarning, goneExit, () => [goneExit !== "" && callout("warn", "alert", t.create.exitGone(goneExit))]);
}

function failed(what: "imagesError" | "defaultsError" | "catalogError"): (e: unknown) => void {
  return (e) => {
    failure = { what, detail: errorText(e) };
    showProblem();
  };
}

// enter fills the choices each time the screen opens: exits and
// prepared images change while the app runs.
export function enter(): void {
  if (current) {
    current.toEnd();
    return;
  }
  failure = null;
  showProblem();
  // the range ends at the host's processors, known by now
  cpus.set(cpus.value());
  fitRender();
  if (!typed.has(name)) {
    name.value = freeName();
  }
  const b = backend();
  b.Images().then((list) => {
    images = list;
    fillImages();
  }, failed("imagesError"));
  Promise.all([b.CreateDefaults(), refresh()]).then(([d]) => {
    if (!typed.has(user)) {
      user.value = d.user;
    }
    if (!typed.has(name)) {
      name.value = freeName();
    }
    const hostGB = Math.max(1, Math.floor((data.state?.host_mem_mb ?? 0) / 1024));
    mem.set(typed.has(mem.range) ? mem.value() : Math.max(1, Math.round(d.mem_mb / 1024)), hostGB);
    disk.set(typed.has(disk.range) ? disk.value() : d.disk_gb, diskMost);
    cpus.set(typed.has(cpus.range) ? cpus.value() : d.cpus);
    fitRender();
    const choices = routeChoices({ follow: true });
    // a new VM follows the default exit unless another is picked
    setOptions(exit, choices, "default");
    goneExit = d.exit === "" || choicesIn(choices).some((c) => c.value === d.exit) ? "" : d.exit;
    showExitWarning();
    showPreview();
  }, failed("defaultsError"));
  b.Catalog().then((list) => {
    catalog = list;
    fillPrograms();
  }, failed("catalogError"));
  // without them the guide only guesses
  b.AppPlugins().then(
    (list) => {
      plugins = list;
      tellPicked();
    },
    () => {},
  );
  // without the list the VM follows the default build, as pvm create does
  b.QEMUBuilds().then(
    (list) => {
      qemu.load(list, typed.has(qemu.build) ? qemu.build.value : "default");
      showPreview();
    },
    () => qemu.load([], "default"),
  );
}

const changed = (key: "clipboard" | "drop" | "notifications" | "audio" | "audio_silence" | "keyring" | "passkeys" | "gpu" | "motion" | "scale"): string =>
  settings.value(key) === newAppConfig[key] ? "" : settings.value(key);

// commands are the steps CreateVM runs for r, as the task shows them.
function commands(r: CreateRequest): string[] {
  const list = [
    ["pvm create --name", r.name || "...", "--image", r.image, "--user", r.user, "--cpus", r.cpus, "--mem", r.mem_mb, "--disk", r.disk_gb, "--no-start"]
      .concat(r.qemu !== "" ? ["--qemu", r.qemu] : [])
      .concat(r.virgl ? ["--virgl"] : [])
      .join(" "),
  ];
  if (r.exit !== "" && r.exit !== "default") {
    list.push("pvm route " + r.name + " --via " + r.exit);
  }
  const flags = configFlags(r.app_config);
  if (flags.length > 0) {
    list.push("pvm app config " + r.name + " " + flags.join(" "));
  }
  list.push("pvm start " + r.name);
  if (r.apps.length > 0) {
    list.push("pvm app install " + r.name + " " + r.apps.join(" "));
  }
  return list;
}

function showPreview(): void {
  const r = request();
  const lines = commands(r);
  redraw(preview, lines, () => lines.map((line) => command(line)));
  submit.replaceChildren(icon("plus"), t.create.submitNamed(r.name || t.create.vm));
  // as the VM list names the build
  advancedHint.replaceChildren("QEMU " + (r.qemu || data.state?.qemu.default || "-"), qemu.perfvm() ? h("span", null, " · ", h("span", { class: "perf-text", lang: "en" }, "PerfVM")) : "");
  resourcesHint.textContent = data.state ? t.create.hostHas(data.state.host_cpus, Math.round(data.state.host_mem_mb / 1024)) : "";
}

// reset puts every field back to where the form starts, and lets go of
// the requests kept for a retry.
function reset(): void {
  typed.clear();
  asked.clear();
  askedApps = null;
  filled = fromFilled = null;
  showFilled();
  kept.clear();
  tasks.offersChanged();
  programBoxes.forEach((b) => (b.checked = false));
  tellPicked();
  settings.load(startConfig);
  renderCpus.load(newAppConfig.render_cpus);
  guide.sync();
  guide.more(false);
  qemu.build.value = "default";
  for (const el of checks.map(([control]) => control)) {
    complain(el, "", el.closest(".field")?.querySelector(".field-error"));
  }
  image.value = images.find((i) => i.golden)?.spec ?? images[0]?.spec ?? "";
  enter();
}

// prefill fills the form in with the settings of a VM that was deleted
// to be created again; the user checks them and submits.
function prefill(r: CreateRequest): void {
  if (current) {
    current.stop();
    current = null;
    runBody.replaceChildren();
    showRun(false);
  }
  filled = r;
  fromFilled = null;
  name.value = r.name;
  user.value = r.user;
  cpus.set(r.cpus);
  mem.set(Math.max(1, Math.round(r.mem_mb / 1024)), Math.max(1, Math.floor((data.state?.host_mem_mb ?? 0) / 1024)));
  disk.set(r.disk_gb, diskMost);
  asked.set(image, r.image);
  asked.set(exit, r.exit === "" ? "default" : r.exit);
  setOptions(exit, routeChoices({ follow: true }), "default");
  qemu.load(data.qemuBuilds ?? [], r.qemu === "" ? "default" : r.qemu);
  fields.forEach((el) => typed.add(el));
  // the VM's settings, with pvm's default where it has none
  const config = { ...newAppConfig };
  for (const key of settingKeys) {
    config[key] = r.app_config[key] || newAppConfig[key];
  }
  settings.load(config);
  fitRender();
  guide.sync();
  // a setting of display or performance that is not the default shows
  // without being asked for
  guide.more(folded.some((key) => config[key] !== newAppConfig[key]));
  askedApps = [...r.apps];
  label();
}

function request(): CreateRequest {
  // an untouched slider stands for its base, which a filled-in form has
  const render = renderCpus.touched() ? renderCpus.value() : renderBase();
  return {
    name: name.value,
    image: image.value,
    user: user.value,
    cpus: cpus.value(),
    mem_mb: mem.value() * 1024,
    disk_gb: disk.value(),
    exit: exit.value,
    // a new VM has pvm's defaults: only a change needs a step of its own
    app_config: {
      clipboard: changed("clipboard"),
      drop: changed("drop"),
      notifications: changed("notifications"),
      audio: changed("audio"),
      audio_silence: changed("audio_silence"),
      keyring: changed("keyring"),
      passkeys: changed("passkeys"),
      gpu: changed("gpu"),
      motion: changed("motion"),
      motion_mode: "",
      virgl: false,
      virgl_next: false,
      virgl_ok: false,
      render_cpus: render === newAppConfig.render_cpus ? "" : render,
      scale: changed("scale"),
    },
    apps: programBoxes.filter((b) => b.checked).map((b) => b.value),
    qemu: qemu.build.value === "default" ? "" : qemu.build.value,
    // GPU drawing on the VM's GPU needs the virgl GPU: a new VM gets one
    // when its build has it, and draws in software otherwise. A form
    // filled in from a VM that had one keeps it.
    virgl: (changed("gpu") === "gl" || filled?.virgl === true) && chosenBuild()?.virgl === true,
  };
}

// chosenBuild is the build the new VM will run on.
function chosenBuild(): QEMUBuild | undefined {
  const id = qemu.build.value;
  return (data.qemuBuilds ?? []).find((b) => (id === "default" ? b.default : b.id === id));
}

const head = h("header", { class: "page-head" });
const submit = h("button", { type: "submit", class: "btn btn--primary", "data-key": "create:submit" });
const advancedHint = h("span", { class: "hint" });
const resourcesHint = h("span", { class: "hint" });
const form = h("form", {
  class: "form form--create",
  id: "create-form",
  novalidate: true,
  onsubmit: (e) => {
    e.preventDefault();
    failure = null;
    showProblem();
    if (!validate()) {
      const bad = form.querySelector<HTMLElement>("[aria-invalid]");
      // a field in a part that is folded shut shows first
      for (let part = bad?.closest("details"); part; part = part.parentElement?.closest("details")) {
        part.open = true;
      }
      bad?.focus();
      return;
    }
    const r = request();
    fromFilled = filled ? r : null;
    void create(r);
  },
});
form.addEventListener("input", showPreview);
form.addEventListener("change", showPreview);
const formBody = h("div", { class: "page-body" }, problem, form);
const runBody = h("div", { class: "page-body", hidden: true });
const page = h("div", { class: "page page--create" }, head, formBody, runBody);

const block = (title: string, hint: string, ...content: Child[]): HTMLElement =>
  h(
    "section",
    { class: "panel panel--pad" },
    title !== "" && h("div", { class: "block-head" }, h("h2", { class: "block-title" }, title), hint !== "" && h("span", { class: "hint" }, hint)),
    ...content,
  );

// label lays the form out in the current language around the controls.
function label(): void {
  const c = t.create;
  head.replaceChildren(h("div", null, h("h1", { class: "page-title" }, c.title), h("p", { class: "page-sub" }, c.lede)));
  const advanced = fold("create:qemu", c.advanced, "", [h("div", { class: "form-grid form-grid--2" }, qemu.el)]);
  advanced.querySelector("summary")?.append(advancedHint);
  form.replaceChildren(
    filledNote,
    block("", "", h("div", { class: "form-grid form-grid--3" }, field(c.name, name), field(c.image, image), field(c.userName, user)), imageNote),
    h("section", { class: "panel panel--pad" }, h("div", { class: "block-head" }, h("h2", { class: "block-title" }, c.resources), resourcesHint), cpus.field, mem.field, disk.field),
    block("", "", exitWarning, field(c.exit, exit, c.exitHint)),
    block(c.programs, c.programsHint, programs),
    block(c.windows, c.settingsHint, guide.el),
    advanced,
    h("section", { class: "panel panel--pad panel--sunken" }, h("div", { class: "block-head" }, h("h2", { class: "block-title" }, c.willRun)), preview),
    h("div", { class: "row-gap" }, submit, button(c.reset, reset, { kind: "ghost", key: "create:reset" })),
  );
  // the rows first: the guide lays those of display and performance out
  settings.label();
  guide.label();
  cpus.label();
  mem.label();
  disk.label();
  qemu.label();
  fillImages();
  const chosen = exit.value;
  exit.replaceChildren(...optionNodes(routeChoices({ follow: true })));
  exit.value = chosen;
  fillPrograms();
  showProblem();
  showFilled();
  showExitWarning();
  showPreview();
  // the complaints were written in the other language
  for (const el of checks.map(([control]) => control)) {
    if (el.hasAttribute("aria-invalid")) {
      validate(el);
    }
  }
}

const two = (n: number): string => String(n).padStart(2, "0");

// stepName says what a step of CreateVM does; its command shows with its
// output.
function stepName(command: string): string {
  const c = t.create;
  const [, verb, sub] = command.split(" ");
  if (verb === "app") {
    return sub === "config" ? c.stepConfig : sub === "install" ? c.stepInstall : command;
  }
  return verb === "create" ? c.stepCreate : verb === "route" ? c.stepRoute : verb === "start" ? c.stepStart : command;
}

interface Run {
  observer: tasks.Observer;
  // unwatch ends the watch of the task, once there is one.
  unwatch: () => void;
  // finish takes the task as the action returned it.
  finish(task: Task | undefined): void;
  // draw brings every part up to date; sync only what follows the VM list.
  draw(): void;
  sync(): void;
  toEnd(): void;
  stop(): void;
}

// listed is true while the VM list has vm, which may have been deleted
// since its create failed. Until the list is read it is taken to be there.
const listed = (vm: string): boolean => data.vms?.some((v) => v.name === vm) ?? true;

// resumable is true while the daemon keeps vm's create, stopped.
const resumable = (vm: string): boolean => (data.createJobs ?? []).some((j) => j.name === vm && j.status !== "running");

// pvm bakes the prepared image in a build VM and keeps it when a step in
// there fails, so the next create goes on from it. Its steps are under
// the image step of `pvm create`; the desktop backend's tests name them
// bake.<step>.
const inBake = (failed: string): boolean => failed.startsWith("image/") || failed.startsWith("bake.");

// newRun is the view of one create: the steps, the output of the one in
// view, and how it ended. It follows the task through its observer.
function newRun(r: CreateRequest, firstUse: boolean): Run {
  const started = Date.now();
  let ended = 0;
  let task: Task | null = null;
  // the step whose output shows; null follows the one at work
  let selected: number | null = null;
  const outputs: string[][] = [];
  let lines: HTMLElement | null = null;
  let scroller: HTMLElement | null = null;
  let placeholder: HTMLElement | null = null;
  let shownStep = -1;

  // the output of the steps shows on request, and when a step fails
  let outputOpen = false;
  const clock = h("span");
  // the time pvm expects is left; empty while it does not say
  const eta = h("span", { class: "run-eta", hidden: true });
  // The state of each step in words and the steps its command reports
  // stay as the list around them is drawn again.
  const states: HTMLElement[] = [];
  const trees: Tree[] = [];
  const headSlot = h("div", { class: "slot" });
  const bar = h("div", { class: "run-bar", role: "progressbar", "aria-valuemin": 0 });
  const card = h("div", { class: "run-steps" });
  const stageSlot = h("div", { class: "slot" });
  const actions = h("div", { class: "slot" });
  const termHead = h("div", { class: "term-head" });
  const termBody = h("div", { class: "slot" });
  const term = h("section", { class: "term", lang: "en", hidden: true }, termHead, termBody);
  runBody.replaceChildren(h("section", { class: "panel panel--pad run" }, headSlot, bar, card, stageSlot, actions, term));

  const seconds = () => Math.floor(((ended || Date.now()) - started) / 1000);
  const tick = () => (clock.textContent = two(Math.floor(seconds() / 60)) + ":" + two(seconds() % 60));
  const timer = window.setInterval(tick, 1000);
  tick();

  const steps = () => task?.steps ?? [];
  // the step at work, else the one that failed, else the last
  function current(): number {
    const all = steps();
    const running = all.findIndex((s) => s.state === "running");
    const failed = all.findIndex((s) => s.state === "failed");
    return running >= 0 ? running : failed >= 0 ? failed : all.length - 1;
  }
  const viewed = () => Math.min(selected ?? current(), steps().length - 1);
  const phase = () => (ended === 0 ? (task ? "running" : "starting") : task?.ok ? "success" : "failed");
  // What a failed create can do, by what the backend says of the VM: run
  // again while it does not exist, or go to its page while it is there.
  // a create the daemon kept goes on from where it failed; otherwise one
  // that made no VM runs again, and one that did leads to the VM
  const after = (): "resume" | "retry" | "exists" | "" =>
    phase() !== "failed" ? "" : resumable(r.name) ? "resume" : task?.can_retry_create ? "retry" : task?.vm_created && listed(r.name) ? "exists" : "";
  const strong = () => h("strong", { lang: "en" }, r.name);

  const showOutput = (on: boolean) => {
    outputOpen = on;
    term.hidden = !on;
  };

  function drawHead(): void {
    const c = t.create;
    const all = steps();
    const p = phase();
    redraw(headSlot, [p, current(), all.length], () => {
      const via =
        r.exit === "direct" ? c.viaHost : r.exit === "noexit" ? c.viaNone : r.exit === "default" ? c.viaDefault(data.defaultExit ?? "") : c.viaExit(r.exit);
      const working = p === "running" || p === "starting";
      return [
        h(
          "div",
          { class: "block-head", role: p === "failed" ? "alert" : p === "success" ? "status" : undefined },
          h("h2", { class: "block-title" }, ...(p === "success" ? c.ready(mono(r.name)) : p === "failed" ? c.failed(mono(r.name)) : c.creating(mono(r.name)))),
          h(
            "span",
            { class: "hint run-hint" },
            working ? c.leave : p === "success" ? c.took(Math.floor(seconds() / 60), seconds() % 60, via) : "",
            working && h("span", { class: "run-clock", role: "timer" }, icon("clock", "sm"), h("span", { class: "sr-only" }, c.elapsed), clock),
            working && eta,
          ),
        ),
        working && firstUse && all.length > 0 && h("p", { class: "hint" }, c.firstUse(r.image)),
      ];
    });
    tasks.showTime(eta, task);
    const where = p === "failed" && task ? tasks.failedStep(task) : "";
    const next = after();
    const rest = task?.remaining ?? [];
    const working = p === "running" || p === "starting";
    const cancelling = busy.has("job:" + r.name);
    const made = task?.vm_created === true && listed(r.name);
    redraw(actions, [p, outputOpen, task?.error, where, next, task?.failed_step, rest, cancelling, made], () => [
      // why it failed, what that leaves to do, and the commands that did not run
      p === "failed" &&
        h(
          "div",
          { class: "run-note" },
          callout(
            "danger",
            "note",
            h(
              "div",
              { class: "note-stack" },
              where !== "" && h("p", null, ...t.progress.failedIn(h("strong", { lang: "en" }, where))),
              h("span", { class: "mono", lang: "en" }, task?.error ?? ""),
            ),
          ),
          next === "resume" && h("p", { class: "hint" }, ...t.jobs.resumeNote(strong())),
          next === "retry" && h("p", { class: "hint" }, ...c.retryNote(strong()), inBake(task?.failed_step ?? "") && t.common.gap + c.retryResumes),
          next === "exists" && h("p", { class: "hint" }, ...c.existsNote(strong())),
          // a create that was stopped before pvm said whether the VM exists
          next === "" && !task?.vm_created && h("p", { class: "hint" }, ...c.notUndone(strong())),
          // a retry runs them, so they are not for the user to run
          rest.length > 0 && h("p", { class: "hint" }, next === "resume" ? t.jobs.resumeSteps : next === "retry" ? c.retrySteps : t.common.notRunSteps),
          rest.length > 0 && h("div", { class: "cmd-list" }, ...rest.map(command)),
        ),
      h(
        "div",
        { class: "row-gap" },
        p === "success" && button(c.openVM(r.name), () => nav.go("vm", r.name), { kind: "primary" }),
        p === "success" && button(c.toApps, () => nav.go("apps")),
        p === "success" && button(c.another, () => back(true), { kind: "ghost" }),
        next === "resume" && button(t.jobs.resume, () => void create(r, false, true), { kind: "primary", icon: "play", label: t.jobs.resumeOf(r.name), key: "create:resume" }),
        next === "resume" && made && button(c.openVM(r.name), () => nav.go("vm", r.name), { icon: "server", key: "create:open" }),
        next === "retry" && button(t.common.retry, () => void create(r), { kind: "primary", icon: "refresh", label: c.retryOf(r.name), key: "create:retry" }),
        next === "exists" && button(c.openVM(r.name), () => nav.go("vm", r.name), { kind: "primary", icon: "server", key: "create:open" }),
        p === "failed" && button(c.back, () => back(false), { kind: next === "" ? "primary" : undefined, key: "create:back" }),
        working && button(t.jobs.cancel, () => jobs.cancelRunning(r.name), { kind: "ghost", disabled: cancelling, label: t.jobs.cancelOf(r.name), key: "create:cancel" }),
        button(
          outputOpen ? c.hideOutput : c.showOutputs,
          () => {
            showOutput(!outputOpen);
            draw();
            focusKey("create:output");
          },
          { kind: "ghost", key: "create:output" },
        ),
      ),
    ]);
  }

  function drawSteps(): void {
    const c = t.create;
    const all = steps();
    const done = all.filter((s) => s.state === "done").length;
    bar.setAttribute("aria-label", c.progress(r.name, done, all.length));
    bar.setAttribute("aria-valuemax", String(all.length));
    bar.setAttribute("aria-valuenow", String(done));
    redraw(bar, all.map((s) => s.state), () => all.map((s) => h("span", { class: "run-seg", "data-state": s.state })));
    card.setAttribute("aria-label", c.steps);
    all.forEach((_, i) => {
      states[i] ??= h("span", { class: "step-state" });
      trees[i] ??= stepTree();
    });
    // the steps are drawn again around the one that has the focus
    const focused = document.activeElement instanceof HTMLElement && card.contains(document.activeElement) ? document.activeElement.dataset.key : undefined;
    redraw(card, [all.map((s) => [s.command, s.state]), viewed()], () => [
      h(
        "ol",
        { class: "steps" },
        ...all.map((s, i) =>
          h(
            "li",
            { class: "step", "data-state": s.state },
            tasks.stepMark(s.state),
            h(
              "button",
              {
                type: "button",
                class: "step-pick",
                "aria-pressed": String(i === viewed()),
                "aria-label": c.showOutput(s.command),
                "data-key": "create:step:" + i,
                onclick: () => {
                  // the step at work is followed again when it is picked
                  selected = i === current() && phase() === "running" ? null : i;
                  showOutput(true);
                  draw();
                },
              },
              h("span", { class: "step-line" }, h("span", { class: "step-name" }, stepName(s.command)), states[i]),
            ),
            trees[i].el,
          ),
        ),
      ),
    ]);
    all.forEach((s, i) => {
      states[i].textContent = tasks.stepState(s);
      if (task) {
        trees[i].update(s, task);
      }
    });
    if (document.activeElement === document.body) {
      focusKey(focused);
    }
  }

  function drawTerminal(): void {
    const c = t.create;
    const at = viewed();
    const step = steps()[at];
    term.setAttribute("aria-label", c.output);
    const kept = outputs[at] ?? [];
    const live = step?.state === "running";
    redraw(termHead, [at, step, live ? 0 : kept.length], () => [
      h("span", { "aria-hidden": "true" }, ">"),
      h("strong", null, step?.command ?? ""),
      live && h("span", { class: "term-live", lang: document.documentElement.lang }, h("span", { class: "dot dot--pulse", "aria-hidden": "true" }), c.live),
      step &&
        !live &&
        h(
          "span",
          { class: "term-live term-live--idle", lang: document.documentElement.lang },
          step.state === "pending" ? c.notRun : c.lines(t.common.stepState[step.state], kept.length),
        ),
    ]);
    redraw(termBody, [at, step?.state], () => {
      shownStep = at;
      lines = h("div");
      lines.append(...kept.map(tasks.logLine));
      placeholder =
        kept.length > 0 || live || !step
          ? null
          : h("span", { class: "log-line", "data-kind": "dim", lang: document.documentElement.lang }, step.state === "pending" ? c.noOutput : c.silent);
      scroller = h(
        "div",
        { class: "term-body", role: "log", tabindex: 0, "aria-label": step ? c.outputOf(step.command) : c.output },
        lines,
        placeholder,
        live && h("span", { class: "caret", "aria-hidden": "true" }),
      );
      return [scroller];
    });
  }

  // The stages come from the VM list, which says where the VM is; the
  // output only tells it in words.
  function sync(): void {
    const vm = data.vms?.find((v) => v.name === r.name);
    // a start that reports its steps shows them in the list instead
    const following = ended === 0 && task !== null && viewed() === current() && (steps()[current()]?.substeps.length ?? 0) === 0;
    redraw(stageSlot, [following, vm?.state, vm?.stage], () => {
      const bars = following && vm?.state === "starting" ? stageBars(vm.stage, true) : null;
      return [bars && h("div", { class: "run-stages" }, bars)];
    });
  }

  function toEnd(): void {
    // the page is put back after this call
    requestAnimationFrame(() => {
      if (scroller && selected === null) {
        scroller.scrollTop = scroller.scrollHeight;
      }
    });
  }

  function draw(): void {
    drawHead();
    drawSteps();
    const before = scroller;
    drawTerminal();
    sync();
    if (scroller && scroller !== before) {
      scroller.scrollTop = scroller.scrollHeight;
    }
  }

  const observer: tasks.Observer = {
    update(next) {
      task = next;
      next.steps.forEach((_, i) => (outputs[i] ??= []));
      draw();
    },
    append(step, line) {
      const kept = (outputs[step] ??= []);
      kept.push(line);
      if (kept.length > tasks.keptLines) {
        kept.shift();
      }
      if (step === shownStep && lines && scroller) {
        placeholder?.remove();
        placeholder = null;
        tasks.appendLine(lines, line, scroller);
      }
    },
  };

  draw();
  const run: Run = {
    observer,
    unwatch: () => {},
    finish(result) {
      ended = Date.now();
      window.clearInterval(timer);
      if (result) {
        task = result;
      }
      if (!task?.ok) {
        showOutput(true);
      }
      draw();
    },
    draw,
    sync,
    toEnd,
    stop() {
      window.clearInterval(timer);
      run.unwatch();
    },
  };
  return run;
}

let current: Run | null = null;

function showRun(on: boolean): void {
  formBody.hidden = on;
  runBody.hidden = !on;
}

// back returns from the run to the form; reset clears it for another VM.
function back(reset: boolean): void {
  current?.stop();
  current = null;
  runBody.replaceChildren();
  if (reset) {
    typed.delete(name);
    programBoxes.forEach((b) => (b.checked = false));
  }
  showRun(false);
  enter();
  name.focus();
}

// create runs r and shows it. reveal opens the task drawer at the new
// task, as when it was asked for from there. resuming goes on with the
// create the daemon kept, from where it failed.
async function create(r: CreateRequest, reveal = false, resuming = false): Promise<void> {
  current?.stop();
  const mine = { request: r, task: 0 };
  kept.set(r.name, mine);
  // an earlier failure of this name cannot be run again beside this one
  tasks.offersChanged();
  const view = newRun(r, !resuming && images.some((i) => i.spec === r.image && !i.golden));
  current = view;
  showRun(true);
  // An action learns its task only when it ends; the steps show while
  // they run, from the first snapshot on.
  const cancel = tasks.whenStarted("Create " + r.name, (id) => {
    mine.task = id;
    view.unwatch = tasks.watch(id, view.observer);
    if (reveal) {
      tasks.reveal(id);
    }
  });

  const { task, error } = await actStart(r.name, () => (resuming ? backend().ResumeCreateVM(r.name) : backend().CreateVM(r)), true);
  cancel();
  // the request is done with once the VM is there, or when nothing ran
  if ((task?.ok || error !== undefined) && kept.get(r.name) === mine) {
    kept.delete(r.name);
  }
  if (task?.ok && filled && r === fromFilled) {
    filled = fromFilled = null;
    showFilled();
    // an untouched renderer slider stands for pvm's default again
    fitRender();
  }
  tasks.offersChanged();
  const shown = current === view && nav.current === "create";
  if (error !== undefined) {
    if (current === view) {
      // refused before anything ran: back to the form with the reason
      back(false);
      failure = { what: "", detail: error };
      showProblem();
    }
    if (!shown) {
      toast(t.common.notRun, error);
    }
    return;
  }
  if (current === view) {
    view.finish(task);
  }
  if (!task?.ok && !shown) {
    toast(t.common.failed("Create " + r.name), task?.error ?? "");
  }
}

// offer is what the task drawer shows on a failed create.
function offer(task: Task): tasks.CreateOffer | null {
  if (!task.done || task.ok || (!task.can_retry_create && !task.vm_created)) {
    return null;
  }
  const mine = [...kept.values()].find((k) => k.task === task.id);
  const vm = mine?.request.name ?? tasks.createName(task);
  if (vm === "") {
    return null;
  }
  return {
    vm,
    resume: resumable(vm) ? () => jobs.resume(vm) : undefined,
    retry: task.can_retry_create && mine ? () => void create(mine.request, true) : undefined,
    resumes: inBake(task.failed_step),
    open: task.vm_created && listed(vm)
      ? () => {
          tasks.setOpen(false);
          nav.go("vm", vm);
        }
      : undefined,
  };
}
tasks.failedCreate.offer = offer;
createForm.prefill = prefill;

// A failed create leads to its VM only while the VM is there, and goes
// on only while the daemon keeps it.
let names = "";
onChange(() => {
  const now = (data.vms ?? []).map((v) => v.name).join(" ") + "|" + (data.createJobs ?? []).map((j) => j.name + ":" + j.status).join(" ");
  if (now !== names) {
    names = now;
    tasks.offersChanged();
    current?.draw();
  }
});

onLanguage(() => {
  label();
  current?.draw();
});
label();

export function render(): HTMLElement {
  current?.sync();
  return page;
}
