// The split routing rules, on the Exits page. The rules are edited as a
// draft and saved at once: `pvm route add` only appends, so the backend
// removes the rules from the first change on and adds the rest back.

import { backend, errorText, type RouteRule } from "./api";
import { output } from "./diag";
import { banner, button, command, h, iconButton, input, loading, select, setFieldError, type Child } from "./dom";
import { t } from "./i18n";
import { act, busy, data, touched } from "./store";

let saved: RouteRule[] | null = null;
let draft: RouteRule[] = [];
let readError = "";

const same = (a: RouteRule, b: RouteRule): boolean =>
  a.type === b.type && a.pattern === b.pattern && a.action === b.action && (a.action !== "proxy" || a.exit === b.exit) && (a.action !== "internal" || a.dns === b.dns);

async function load(): Promise<void> {
  try {
    saved = await backend().RouteRules();
    draft = saved.map((r) => ({ ...r }));
    readError = "";
  } catch (e) {
    readError = errorText(e);
  }
  touched();
}

export function enter(): void {
  void load();
}

export const count = (): number => saved?.length ?? 0;

// The target of a rule in one choice: direct, noexit, an exit or internal.
function targetOf(r: RouteRule): string {
  return r.action === "proxy" ? r.exit : r.action;
}

function setTarget(r: RouteRule, target: string): void {
  if (target === "direct" || target === "internal") {
    r.action = target;
    r.exit = "";
  } else {
    r.action = "proxy";
    r.exit = target;
  }
  if (r.action !== "internal") {
    r.dns = "";
  }
}

// commands lists what saving runs, as the backend would.
function commands(): string[] {
  if (!saved) {
    return [];
  }
  let first = 0;
  while (first < saved.length && first < draft.length && same(saved[first], draft[first])) {
    first++;
  }
  const out: string[] = [];
  for (let i = saved.length - 1; i >= first; i--) {
    out.push("pvm route rm " + i);
  }
  for (const r of draft.slice(first)) {
    let line = "pvm route add " + r.action + " --" + r.type + " " + r.pattern;
    if (r.action === "proxy") {
      line += " --via " + r.exit;
    } else if (r.action === "internal" && r.dns !== "") {
      line += " --dns " + r.dns;
    }
    out.push(line);
  }
  return out;
}

function problem(r: RouteRule): string {
  if (r.pattern.trim() === "" || /[\s,]/.test(r.pattern)) {
    return t.rules.patternBad;
  }
  if (r.type === "cidr" && !/^[0-9a-fA-F:.]+\/\d{1,3}$/.test(r.pattern)) {
    return t.rules.cidrBad;
  }
  if (r.action === "internal" && r.type === "cidr") {
    return t.rules.internalCidr;
  }
  return "";
}

const types = (): { value: string; label: string }[] =>
  (["domain-suffix", "domain-prefix", "domain-keyword", "cidr"] as const).map((v) => ({ value: v, label: t.rules.types[v] }));

function targets(current: string): { value: string; label: string }[] {
  const exits = (data.exits ?? []).map((e) => ({ value: e.name, label: t.rules.via(e.name) }));
  const list = [{ value: "direct", label: t.rules.direct }, ...exits, { value: "noexit", label: t.rules.block }, { value: "internal", label: t.rules.internal }];
  if (!list.some((o) => o.value === current)) {
    list.push({ value: current, label: t.rules.gone(current) });
  }
  return list;
}

function row(r: RouteRule, i: number): HTMLElement {
  const k = (a: string) => "rule:" + i + ":" + a;
  const type = select(types(), r.type, {
    "data-key": k("type"),
    "aria-label": t.rules.typeOf(i + 1),
    onchange: () => {
      r.type = type.value as RouteRule["type"];
      touched();
    },
  });
  const pattern = input({ class: "input input--mono", value: r.pattern, placeholder: r.type === "cidr" ? "10.0.0.0/8" : "example.com", "data-key": k("pattern"), "aria-label": t.rules.patternOf(i + 1) });
  pattern.addEventListener("input", () => {
    r.pattern = pattern.value.trim();
    drawFoot();
  });
  pattern.addEventListener("change", () => touched());
  const target = select(targets(targetOf(r)), targetOf(r), {
    "data-key": k("target"),
    "aria-label": t.rules.targetOf(i + 1),
    onchange: () => {
      setTarget(r, target.value);
      touched();
    },
  });
  const dns = input({ class: "input input--mono", value: r.dns, placeholder: t.rules.hostDNS, "data-key": k("dns"), "aria-label": t.rules.dnsOf(i + 1) });
  dns.addEventListener("input", () => {
    r.dns = dns.value.trim();
    drawFoot();
  });
  const wrong = problem(r);
  if (wrong !== "") {
    pattern.setAttribute("aria-invalid", "true");
  }
  const moveBy = (d: number) => () => {
    const [x] = draft.splice(i, 1);
    draft.splice(i + d, 0, x);
    touched();
  };
  return h(
    "li",
    { class: "rule" },
    h("span", { class: "rule-n", "aria-hidden": "true" }, String(i + 1)),
    type,
    pattern,
    target,
    r.action === "internal" && dns,
    h(
      "span",
      { class: "rule-tools" },
      iconButton("arrowUp", t.rules.up(i + 1), moveBy(-1), { small: true, disabled: i === 0, key: k("up") }),
      iconButton("arrowDown", t.rules.down(i + 1), moveBy(1), { small: true, disabled: i === draft.length - 1, key: k("down") }),
      iconButton(
        "trash",
        t.rules.remove(i + 1),
        () => {
          draft.splice(i, 1);
          touched();
        },
        { small: true, key: k("rm") },
      ),
    ),
    wrong !== "" && h("p", { class: "field-error rule-error", role: "alert" }, wrong),
  );
}

const foot = h("div", { class: "rules-foot" });

function drawFoot(): void {
  const cmds = commands();
  const invalid = draft.some((r) => problem(r) !== "");
  const working = busy.has("rules");
  foot.replaceChildren(
    ...([
      cmds.length > 0 && h("p", { class: "hint" }, t.rules.willRun),
      cmds.length > 0 && h("div", { class: "cmd-list" }, ...cmds.map((c) => command(c))),
      h(
        "div",
        { class: "row-gap" },
        button(t.rules.save, save, { kind: "primary", disabled: cmds.length === 0 || invalid || working, key: "rules:save" }),
        button(
          t.rules.discard,
          () => {
            draft = (saved ?? []).map((r) => ({ ...r }));
            touched();
          },
          { kind: "ghost", disabled: cmds.length === 0 || working, key: "rules:discard" },
        ),
        cmds.length === 0 && h("span", { class: "hint" }, t.rules.unchanged),
      ),
    ].filter(Boolean) as Node[]),
  );
}

function save(): void {
  const was = saved ?? [];
  const want = draft.map((r) => ({ ...r }));
  void act(["rules"], () => backend().SaveRouteRules(was, want)).then(load);
}

const tryOut = output();
const tryTarget = input({ class: "input input--mono", placeholder: "example.com", "data-key": "rules:try" });
let tryVM = "";

function tester(): HTMLElement | false {
  const vms = data.vms ?? [];
  if (vms.length === 0) {
    return false;
  }
  if (!vms.some((vm) => vm.name === tryVM)) {
    tryVM = vms.find((vm) => vm.default)?.name ?? vms[0].name;
  }
  const pick = select(
    vms.map((vm) => ({ value: vm.name, label: vm.name })),
    tryVM,
    { "data-key": "rules:try-vm", "aria-label": t.rules.tryVM, onchange: () => (tryVM = pick.value) },
  );
  tryTarget.setAttribute("aria-label", t.rules.tryTarget);
  const go = (): void => {
    const target = tryTarget.value.trim();
    if (target === "" || /[\s/]/.test(target)) {
      setFieldError(tryTarget, t.rules.tryBad);
      return;
    }
    setFieldError(tryTarget, "");
    tryOut.run(["rules:try"], "Where " + tryVM + " sends " + target, () => backend().ExplainRoute(tryVM, target));
  };
  tryTarget.onkeydown = (e) => e.key === "Enter" && go();
  return h(
    "section",
    { class: "panel panel--pad" },
    h("h3", { class: "block-title" }, t.rules.tryTitle),
    h("p", { class: "hint" }, t.rules.tryText),
    h("div", { class: "field" }, h("div", { class: "inline-form" }, pick, tryTarget, button(t.rules.tryRun, go, { size: "sm", disabled: busy.has("rules:try"), key: "rules:try-run" })), h("p", { class: "field-error", role: "alert" })),
    tryOut.el,
  );
}

export function render(): HTMLElement {
  const parts: Child[] = [h("p", { class: "hint" }, t.rules.text)];
  if (readError !== "") {
    parts.push(banner(t.rules.readError, readError));
  } else if (!saved) {
    parts.push(loading());
  } else {
    parts.push(
      draft.length > 0 ? h("ol", { class: "rules" }, ...draft.map(row)) : h("p", { class: "hint" }, t.rules.none),
      button(
        t.rules.add,
        () => {
          draft.push({ type: "domain-suffix", pattern: "", action: "direct", exit: "", dns: "" });
          touched();
        },
        { size: "sm", icon: "plus", key: "rules:add" },
      ),
      foot,
    );
    drawFoot();
  }
  parts.push(tester());
  return h("div", { class: "rules-page" }, ...(parts.filter(Boolean) as Node[]));
}
