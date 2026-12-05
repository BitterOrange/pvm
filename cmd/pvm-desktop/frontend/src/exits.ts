import { backend, type Exit, type ExitOptions } from "./api";
import { output } from "./diag";
import { badge, banner, button, callout, dialog, field, h, input, loading, menuButton, mono, moreButton, select, setFieldError, tag, type Child, type MenuItem } from "./dom";
import { t } from "./i18n";
import { icon, type IconName } from "./icons";
import * as rules from "./rules";
import { act, busy, data, touched } from "./store";
import { exitDialog } from "./vms";

// The CLI's rule, exit.ValidName.
const nameRule = /^[a-zA-Z][a-zA-Z0-9_-]{0,31}$/;
// What the backend takes as host:port: a name or an IPv4 address, or an
// IPv6 address in brackets.
const serverRule = /^([^\s:[\]-][^\s:[\]]*|\[[0-9a-fA-F:.]+\]):\d+$/;

// Route targets that name no exit; `pvm exit` refuses them as names.
const reserved = ["direct", "noexit", "default"];

function checkName(name: string): string {
  if (!nameRule.test(name)) {
    return t.exits.nameBad;
  }
  if (reserved.includes(name)) {
    return t.exits.nameReserved(name);
  }
  if (data.exits?.some((e) => e.name === name)) {
    return t.exits.nameTaken(name);
  }
  return "";
}

const nameInput = () => input({ class: "input input--mono", placeholder: "my-exit" });

function addDialog(): void {
  const name = nameInput();
  const server = input({ class: "input input--mono", placeholder: "vps.example.com:18443" });
  const token = input({ class: "input input--mono", type: "password" });
  dialog({
    title: [t.exits.agentTitle],
    text: t.exits.agentText(mono("pvm-exit")),
    content: [
      field(t.exits.name, name),
      field(t.exits.server, server, t.exits.serverHint),
      field(t.exits.token, token, t.exits.tokenHint),
      callout("info", "note", t.exits.probe),
    ],
    submit: t.exits.agentSubmit,
    validate: () => {
      setFieldError(name, checkName(name.value));
      setFieldError(server, serverRule.test(server.value) ? "" : t.exits.serverBad);
      setFieldError(token, /^\S+$/.test(token.value) ? "" : t.exits.tokenBad);
      return ![name, server, token].some((el) => el.hasAttribute("aria-invalid"));
    },
    onSubmit: () => void act(["exit:" + name.value], () => backend().AddExit({ name: name.value, invite: "", server: server.value, token: token.value })),
  });
}

function addInviteDialog(): void {
  const name = nameInput();
  const invite = input({ class: "input input--mono", type: "password", placeholder: "pvmx1:..." });
  dialog({
    title: [t.exits.inviteTitle],
    text: t.exits.inviteText(mono("pvm-exit invite")),
    content: [field(t.exits.name, name), field(t.exits.invite, invite, t.exits.inviteHint), callout("info", "note", t.exits.probe)],
    submit: t.exits.agentSubmit,
    validate: () => {
      setFieldError(name, checkName(name.value));
      setFieldError(invite, /^pvmx1:\S+$/.test(invite.value.trim()) ? "" : t.exits.inviteBad);
      return ![name, invite].some((el) => el.hasAttribute("aria-invalid"));
    },
    onSubmit: () =>
      void act(["exit:" + name.value], () => backend().AddExit({ name: name.value, invite: invite.value.trim(), server: "", token: "" })),
  });
}

function addWarpDialog(): void {
  const name = nameInput();
  dialog({
    title: [t.exits.warpTitle],
    text: [t.exits.warpText],
    content: [field(t.exits.name, name)],
    submit: t.exits.warpSubmit,
    validate: () => {
      setFieldError(name, checkName(name.value));
      return !name.hasAttribute("aria-invalid");
    },
    onSubmit: () => void act(["exit:" + name.value], () => backend().AddWarpExit(name.value)),
  });
}

function removeDialog(exit: Exit): void {
  const users = [
    exit.default && t.exits.usedAsDefault,
    exit.vms.length > 0 && t.exits.usedByVms(exit.vms),
    exit.rules.length > 0 && t.exits.usedByRules(exit.rules),
  ].filter((u): u is string => u !== false);
  dialog({
    title: t.exits.removeTitle(mono(exit.name)),
    content: [
      h("p", null, ...t.exits.removeText(h("strong", { lang: "en" }, exit.name))),
      users.length > 0 &&
        callout(
          "warn",
          "alert",
          h("strong", null, t.exits.stillUsed(exit.name)),
          h("ul", null, ...users.map((u) => h("li", null, u))),
          h("p", null, t.exits.notChecked),
        ),
    ],
    submit: t.exits.removeSubmit(exit.name),
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => void act(["exit:" + exit.name], () => backend().RemoveExit(exit.name, true)),
  });
}

function importDialog(): void {
  const name = nameInput();
  name.placeholder = "my-sub";
  const file = input({ class: "input input--mono", readonly: true, placeholder: t.exits.noFile });
  const node = input({ class: "input input--mono", placeholder: "HK 01" });
  dialog({
    title: [t.exits.importTitle],
    text: [t.exits.importText],
    content: [
      field(t.exits.name, name),
      field(
        t.exits.importFile,
        h(
          "div",
          { class: "input-row" },
          file,
          button(t.exits.choose, () => void backend().PickMihomoFile().then((p) => p !== "" && (file.value = p)), { size: "sm" }),
        ),
        t.exits.importFileHint,
      ),
      field(t.exits.importNode, node, t.exits.importNodeHint),
    ],
    submit: t.exits.importSubmit,
    validate: () => {
      setFieldError(name, checkName(name.value));
      setFieldError(file, file.value === "" ? t.exits.noFile : "");
      return ![name, file].some((el) => el.hasAttribute("aria-invalid"));
    },
    onSubmit: () => {
      selected = name.value;
      void act(["exit:" + name.value], () => backend().ImportMihomoExit(name.value, file.value, node.value.trim()));
    },
  });
}

function setDefault(name: string): void {
  void act(["exit:" + name], () => backend().SetDefaultExit(name));
}

// The routes that name no exit, listed after the exits.
const builtins = ["direct", "noexit"] as const;
type Builtin = (typeof builtins)[number];

const builtinVMs = (name: Builtin): string[] => (data.vms ?? []).filter((vm) => vm.exit === name).map((vm) => vm.name);

// selected is the exit the detail shows; view is the tab of the page.
let selected = "";
let view: "exits" | "rules" = "exits";

const kindIcon = { agent: "server", warp: "cloud", mihomo: "route" } as const;

function kindName(exit: Exit): string {
  return exit.kind === "warp" ? t.exits.warp : exit.kind === "mihomo" ? t.exits.mihomo : t.exits.agent;
}

function item(name: string, glyph: IconName, title: Child[], sub: string): HTMLElement {
  const working = busy.has("exit:" + name);
  return h(
    "button",
    {
      type: "button",
      class: "exit-item",
      "aria-current": selected === name ? "true" : undefined,
      "data-key": "exits:pick:" + name,
      onclick: () => {
        selected = name;
        touched();
      },
    },
    h("span", { class: "exit-glyph", "aria-hidden": "true" }, working ? h("span", { class: "spinner spinner--sm" }) : icon(glyph)),
    h("span", { class: "exit-words" }, h("span", { class: "exit-name" }, ...title), h("span", { class: "exit-sub" }, sub)),
  );
}

function usedLine(vms: string[], rules: string[]): HTMLElement {
  return h(
    "p",
    { class: "hint" },
    t.exits.usedBy,
    " ",
    vms.length > 0 ? h("span", { lang: "en" }, vms.join(", ")) : t.exits.noVMs,
    rules.length > 0 && h("span", null, " · ", t.exits.rules(rules.length)),
  );
}

// Each card of the detail runs its own command; its output shows in it.
const testOut = output();

function tzCard(exit: Exit): HTMLElement {
  const auto = exit.tz.endsWith("(auto)");
  const tz = input({ class: "input input--mono", placeholder: auto ? exit.tz.replace("(auto)", "") : "Asia/Tokyo", value: auto ? "" : exit.tz, "data-key": "exit:tz" });
  const locale = input({ class: "input input--mono", placeholder: "ja_JP.UTF-8", value: exit.locale, "data-key": "exit:locale" });
  const working = busy.has("exit:" + exit.name);
  return h(
    "section",
    { class: "panel panel--pad" },
    h("div", { class: "block-head" }, h("h3", { class: "block-title" }, t.exits.tzTitle), h("p", { class: "hint" }, exit.tz === "" ? t.exits.tzNone : auto ? t.exits.tzAuto : t.exits.tzSet)),
    h("div", { class: "form-row" }, field(t.exits.tz, tz), field(t.exits.locale, locale)),
    h(
      "div",
      { class: "row-gap" },
      button(
        t.exits.save,
        () => {
          const o: ExitOptions = { tz: tz.value.trim() === exit.tz ? "" : tz.value.trim(), locale: locale.value.trim() === exit.locale ? "" : locale.value.trim(), ip_mode: "", ip_scope: "", rebind: false };
          if (o.tz === "" && o.locale === "") {
            return;
          }
          void act(["exit:" + exit.name], () => backend().SetExitOptions(exit.name, o));
        },
        { size: "sm", disabled: working, key: "exit:tzsave" },
      ),
      h("span", { class: "hint" }, t.exits.tzWhen),
    ),
  );
}

function driftCard(exit: Exit): HTMLElement {
  const working = busy.has("exit:" + exit.name);
  const mode = select(
    [
      { value: "off", label: t.exits.driftOff },
      { value: "static", label: t.exits.driftStatic },
      { value: "dynamic", label: t.exits.driftDynamic },
    ],
    exit.ip_mode || "off",
    { "data-key": "exit:ipmode", disabled: working, "aria-label": t.exits.driftTitle },
  );
  const scope = select(
    ["city", "region", "country", "any"].map((v) => ({ value: v, label: t.exits.scope[v as "city"] })),
    exit.ip_scope || "country",
    { "data-key": "exit:ipscope", disabled: working, "aria-label": t.exits.scopeLabel },
  );
  const apply = (): void => {
    const o: ExitOptions = { tz: "", locale: "", ip_mode: mode.value, ip_scope: mode.value === "dynamic" ? scope.value : "", rebind: false };
    void act(["exit:" + exit.name], () => backend().SetExitOptions(exit.name, o));
  };
  mode.addEventListener("change", apply);
  scope.addEventListener("change", apply);
  return h(
    "section",
    { class: "panel panel--pad" },
    h(
      "div",
      { class: "block-head" },
      h("div", null, h("h3", { class: "block-title" }, t.exits.driftTitle), h("p", { class: "hint" }, t.exits.driftText)),
      exit.ip_mode !== "off" &&
        button(t.exits.rebind, () => void act(["exit:" + exit.name], () => backend().SetExitOptions(exit.name, { tz: "", locale: "", ip_mode: "", ip_scope: "", rebind: true })), {
          size: "sm",
          icon: "refresh",
          disabled: working,
          key: "exit:rebind",
        }),
    ),
    h("div", { class: "form-row" }, field(t.exits.driftTitle, mode), exit.ip_mode === "dynamic" && field(t.exits.scopeLabel, scope)),
    exit.anchor !== "" && h("p", { class: "hint" }, t.exits.anchor, " ", h("span", { lang: "en" }, exit.anchor)),
  );
}

function detail(exit: Exit): Child[] {
  const working = busy.has("exit:" + exit.name);
  const k = (a: string) => "exit:" + exit.name + ":" + a;
  const menu: MenuItem[] = [
    { label: t.exits.setDefault, icon: "star", action: () => setDefault(exit.name), disabled: exit.default },
    exit.kind === "agent" && { label: t.exits.clientConfig, icon: "download", action: () => void exportConfig(exit) },
    { label: t.exits.remove, icon: "trash", action: () => removeDialog(exit), danger: true, divided: true },
  ].filter(Boolean) as MenuItem[];
  return [
    h(
      "div",
      { class: "detail-head" },
      h("h2", { class: "detail-title", lang: "en" }, exit.name),
      tag(kindName(exit)),
      exit.default && badge(t.common.isDefault, "accent"),
      h("span", { class: "grow" }),
      moreButton(t.common.moreFor(exit.name), menu, { disabled: working, key: k("more") }),
    ),
    usedLine(exit.vms, exit.rules),
    h(
      "section",
      { class: "panel panel--pad" },
      h("h3", { class: "block-title" }, t.exits.connection),
      h(
        "dl",
        { class: "kv" },
        exit.endpoint !== "" && h("dt", null, t.exits.endpoint),
        exit.endpoint !== "" && h("dd", null, mono(exit.endpoint)),
        exit.transport !== "" && h("dt", null, t.exits.transport),
        exit.transport !== "" && h("dd", null, mono(exit.transport.toUpperCase())),
        exit.kind === "mihomo" && h("dt", null, t.exits.node),
        exit.kind === "mihomo" && h("dd", { lang: "en" }, exit.node || "-"),
        exit.chain.length > 0 && h("dt", null, t.exits.chain),
        exit.chain.length > 0 && h("dd", { lang: "en" }, exit.chain.join(" → ")),
        exit.kind === "warp" && h("dt", null, t.exits.provider),
        exit.kind === "warp" && h("dd", null, "Cloudflare WARP"),
      ),
      h(
        "div",
        { class: "row-gap" },
        button(t.exits.test, () => testOut.run(["exit:" + exit.name], "Test " + exit.name, () => backend().TestExit(exit.name, false)), { size: "sm", icon: "bolt", disabled: working, key: k("test") }),
        exit.kind === "agent" &&
          button(t.exits.speed, () => testOut.run(["exit:" + exit.name], "Test " + exit.name, () => backend().TestExit(exit.name, true)), { size: "sm", kind: "ghost", disabled: working, key: k("speed") }),
      ),
      testOut.el,
    ),
    tzCard(exit),
    driftCard(exit),
  ];
}

async function exportConfig(exit: Exit): Promise<void> {
  const path = await backend().PickSaveFile(exit.name + "-client.conf");
  if (path !== "") {
    void act(["exit:" + exit.name], () => backend().ExportClientConfig(exit.name, path));
  }
}

function builtinDetail(name: Builtin): Child[] {
  const isDefault = data.defaultExit === name;
  return [
    h("div", { class: "detail-head" }, h("h2", { class: "detail-title", lang: "en" }, name), tag(name === "direct" ? t.exits.hostNetwork : t.exits.noNetwork), isDefault && badge(t.common.isDefault, "accent")),
    h("p", null, name === "direct" ? t.exits.directText : t.exits.noexitText),
    usedLine(builtinVMs(name), []),
    !isDefault && button(t.exits.setDefault, () => setDefault(name), { size: "sm", disabled: busy.has("exit:" + name), key: "exit:" + name + ":default" }),
  ];
}

function perVM(known: (name: string) => boolean): HTMLElement | false {
  const vms = data.vms ?? [];
  if (vms.length === 0) {
    return false;
  }
  return h(
    "section",
    { class: "section", "aria-labelledby": "exits-per-vm" },
    h("div", { class: "section-head" }, h("h2", { class: "section-title", id: "exits-per-vm" }, t.exits.perVm)),
    h(
      "div",
      { class: "panel panel--wide" },
      ...vms.map((vm) =>
        h(
          "div",
          { class: "setting setting--tight" },
          h("div", { class: "setting-main" }, h("span", { class: "setting-title", lang: "en" }, vm.name)),
          h(
            "div",
            { class: "setting-value" },
            icon("route", "sm"),
            known(vm.exit) ? h("span", { lang: "en" }, vm.exit) : h("span", null, t.exits.removed(vm.exit)),
            !vm.exit_own && badge(t.common.defaultExit),
            (!known(vm.exit) || vm.exit === "noexit") && badge(t.exits.noNetwork, "danger"),
          ),
          button(t.exits.changeExit, () => exitDialog(vm), {
            kind: "ghost",
            size: "sm",
            label: t.exits.changeExitOf(vm.name),
            disabled: busy.has("vm:" + vm.name),
            key: "route:" + vm.name,
          }),
        ),
      ),
    ),
  );
}

const page = h("div", { class: "page" });

export function enter(): void {
  rules.enter();
}

export function render(): HTMLElement {
  const all = data.exits;
  const def = data.defaultExit;
  const error = data.errors.exits ?? "";
  const known = (name: string) => (builtins as readonly string[]).includes(name) || (all ?? []).some((e) => e.name === name);
  const defaultGone = all !== null && def !== null && !known(def);
  if (all && !known(selected)) {
    selected = def !== null && known(def) ? def : (all[0]?.name ?? "direct");
  }
  const defaultPick = select(
    [
      ...(all ?? []).map((e) => ({ value: e.name, label: e.name + " · " + kindName(e) })),
      { value: "direct", label: t.common.direct },
      { value: "noexit", label: t.common.noexit },
      ...(defaultGone && def ? [{ value: def, label: t.exits.removed(def) }] : []),
    ],
    def ?? "direct",
    {
      "aria-label": t.exits.defaultLabel,
      "data-key": "exits:default",
      disabled: busy.has("exit:" + (def ?? "")),
      onchange: () => setDefault(defaultPick.value),
    },
  );
  const tabButton = (id: "exits" | "rules", label: string) =>
    h(
      "button",
      {
        type: "button",
        "aria-pressed": String(view === id),
        "data-key": "exits:view:" + id,
        onclick: () => {
          view = id;
          touched();
        },
      },
      label,
    );
  const ruleCount = rules.count();
  const add = menuButton(
    t.exits.add,
    [
      { label: t.exits.addInvite, icon: "key", action: addInviteDialog },
      { label: t.exits.addAgent, icon: "server", action: addDialog },
      { label: t.exits.addWarp, icon: "cloud", action: addWarpDialog },
      { label: t.exits.addImport, icon: "route", action: importDialog },
    ],
    { kind: "primary", icon: "plus", key: "exits:add" },
  );
  let body: Child[];
  if (!all) {
    body = [error !== "" ? banner(t.exits.readError, error) : loading()];
  } else if (view === "rules") {
    body = [rules.render()];
  } else {
    const chosen = all.find((e) => e.name === selected);
    body = [
      h(
        "div",
        { class: "split" },
        h(
          "div",
          { class: "exit-list", role: "list" },
          ...all.map((e) => item(e.name, kindIcon[e.kind], [h("span", { lang: "en" }, e.name), e.default && badge(t.common.isDefault, "accent")], [kindName(e), e.tz.replace("(auto)", ""), t.exits.vmCount(e.vms.length)].filter(Boolean).join(" · "))),
          all.length === 0 && h("p", { class: "hint" }, t.exits.emptyHint),
          h("div", { class: "exit-group" }, t.exits.builtin),
          item("direct", "globe", [h("span", { lang: "en" }, "direct"), def === "direct" && badge(t.common.isDefault, "accent")], t.exits.hostNetwork),
          item("noexit", "lock", [h("span", { lang: "en" }, "noexit"), def === "noexit" && badge(t.common.isDefault, "accent")], t.exits.noNetwork),
        ),
        h("div", { class: "exit-detail" }, ...(chosen ? detail(chosen) : builtinDetail(selected as Builtin))),
      ),
      perVM(known),
    ];
  }
  page.replaceChildren(
    h(
      "header",
      { class: "page-head" },
      h("div", null, h("h1", { class: "page-title" }, t.exits.title), h("p", { class: "page-sub" }, t.exits.text)),
      h("div", { class: "page-actions" }, add),
    ),
    h(
      "div",
      { class: "page-body" },
      error !== "" && all && banner(t.exits.readError, error),
      defaultGone && callout("warn", "alert", ...t.exits.defaultGone(def ?? "", mono("pvm route default --via <exit>"))),
      all &&
        h(
          "div",
          { class: "panel panel--pad default-bar" },
          h("label", { class: "default-label" }, t.exits.defaultLabel),
          defaultPick,
          h("span", { class: "hint" }, t.exits.defaultText),
        ),
      all && h("div", { class: "seg", role: "group", "aria-label": t.exits.title }, tabButton("exits", t.exits.tabExits(all.length)), tabButton("rules", t.exits.tabRules(ruleCount))),
      ...body,
    ),
  );
  return page;
}
