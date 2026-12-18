// The guide of the Create form's App settings: what may pass between this
// computer and the windows of the new VM. It offers ways to work, which
// set the six settings together; then each of the six with what its
// choices mean and which one suits daily use; and under them the settings
// of display and performance. The form of App settings holds the values:
// the guide only shows them another way and sets them through it.

import type { AppConfig, CatalogApp } from "./api";
import { badge, button, callout, fold, h, redraw } from "./dom";
import { t } from "./i18n";
import { icon, type IconName } from "./icons";
import { newAppConfig, recommendList, type AppSettingsForm, type Recommendation, type Setting } from "./vms";

// The settings the guide shows one by one.
const guided = ["clipboard", "drop", "notifications", "audio", "keyring", "passkeys"] as const;
type Guided = (typeof guided)[number];
type Values = Record<Guided, string>;
// the settings the hint about the programs ticked may suggest
type Missed = "keyring" | "clipboard" | "passkeys";

// The ways to work. pvm is what `pvm create` leaves while `pvm app config`
// has not run, which plays the VM's sound; strict turns that off too.
const presets = {
  desktop: { clipboard: "both", drop: "on", notifications: "on", audio: "out", keyring: "host", passkeys: "host" },
  pvm: {
    clipboard: newAppConfig.clipboard,
    drop: newAppConfig.drop,
    notifications: newAppConfig.notifications,
    audio: newAppConfig.audio,
    keyring: newAppConfig.keyring,
    passkeys: newAppConfig.passkeys,
  },
  strict: { clipboard: "off", drop: "off", notifications: "off", audio: "off", keyring: "off", passkeys: "off" },
} satisfies Record<string, Values>;
type Preset = keyof typeof presets;
type Mode = Preset | "custom";
const modes: { mode: Mode; glyph: IconName }[] = [
  { mode: "desktop", glyph: "monitor" },
  { mode: "pvm", glyph: "terminal" },
  { mode: "strict", glyph: "shield" },
  { mode: "custom", glyph: "sliders" },
];
// what each setting is marked as recommended at: the everyday desktop
const suggested: Values = presets.desktop;

// startConfig is what the Create form starts from, and goes back to on a
// reset: the everyday desktop. A change is still measured against what a
// VM gets without `pvm app config`, so the commands show these flags.
export const startConfig: AppConfig = { ...newAppConfig, ...presets.desktop };

// The catalog's web browsers: sites ask for passkeys there.
const browsers = new Set(["firefox"]);

// The settings of display and performance, folded under the four.
export const folded: Setting[] = ["scale", "motion", "gpu", "render_cpus", "audio_silence"];

const same = (a: Values, b: Values): boolean => guided.every((k) => a[k] === b[k]);
const presetOf = (v: Values): Mode => (Object.keys(presets) as Preset[]).find((p) => same(presets[p], v)) ?? "custom";

export interface Guide {
  el: HTMLElement;
  // label writes the guide in the current language.
  label(): void;
  // sync shows what the form holds after it was loaded, as by a reset or
  // from a VM's settings: the way to work is the one they amount to.
  sync(): void;
  // picked gives the graphical programs ticked for the new VM.
  picked(apps: CatalogApp[]): void;
  // recommend gives what the plugins of the programs ticked recommend.
  recommend(list: Recommendation[]): void;
  // more opens or shuts the settings of display and performance.
  more(open: boolean): void;
}

// settingsGuide draws the guide over form. key starts the keys of its
// controls. A choice made here reaches the page as an input event on el,
// as one made in a field of the form does.
export function settingsGuide(form: AppSettingsForm, key: string): Guide {
  let mode: Mode = "pvm";
  // what Custom last held, to come back to from another way to work
  let own: Values | null = null;
  // the names of the graphical programs ticked, and of the browsers among them
  let programs: string[] = [];
  let browsing: string[] = [];
  // what the plugins of the programs ticked recommend
  let recs: Recommendation[] = [];
  // the settings whose hint the user chose to leave as they are
  const kept = new Set<Setting>();
  let radios: { setting: Guided; value: string; el: HTMLInputElement }[] = [];
  let ways: { mode: Mode; el: HTMLButtonElement }[] = [];

  const lede = h("p", { class: "hint" });
  const presetBox = h("div", { class: "guide-presets", role: "group" });
  const hintBox = h("div", { class: "guide-hint", role: "status" });
  const featureBox = h("div", { class: "guide-features" });
  const micNote = h("div", { class: "feature-note", role: "status" });
  const moreBox = h("div", { class: "slot" });
  let moreFold: HTMLDetailsElement | null = null;
  let moreOpen = false;
  const el = h("div", { class: "guide" }, lede, presetBox, hintBox, featureBox, moreBox);

  const values = (): Values => Object.fromEntries(guided.map((k) => [k, form.value(k)])) as Values;
  const put = (v: Values): void => guided.forEach((k) => form.set(k, v[k]));
  // the page follows a choice made here as it follows its fields
  const tell = (): void => void el.dispatchEvent(new Event("input", { bubbles: true }));
  // A button of the hint goes with its line once it is pressed. The focus
  // moves to what is left of the hint, or to the way to work, right above.
  const fromHint = (): void => (hintBox.querySelector<HTMLElement>("button") ?? ways.find((w) => w.mode === mode)?.el)?.focus({ preventScroll: true });

  function choose(next: Mode): void {
    if (next !== "custom") {
      put(presets[next]);
    } else if (own) {
      put(own);
    }
    mode = next;
    kept.clear();
    draw();
    tell();
  }

  // adopt takes one suggestion of the hint: a choice made by hand.
  function adopt(setting: Missed): void {
    form.set(setting, suggested[setting]);
    byHand();
    draw();
    fromHint();
    tell();
  }

  function byHand(): void {
    mode = "custom";
    own = values();
  }

  // takeAll takes what the plugins recommend; the choices may amount to a
  // way to work, or else are the user's own.
  function takeAll(list: Recommendation[]): void {
    list.forEach((r) => form.set(r.setting, r.value));
    const v = values();
    mode = presetOf(v);
    if (mode === "custom") {
      own = v;
    }
    draw();
    fromHint();
    tell();
  }

  function drawHint(v: Values): void {
    const g = t.create.guide;
    // a graphical program wants the keyring to stay signed in and the
    // clipboard to be of use; a browser, passkeys for the sites that ask
    const wanted: Missed[] = [...(programs.length === 0 ? [] : (["keyring", "clipboard"] as const)), ...(browsing.length === 0 ? [] : (["passkeys"] as const))];
    // a plugin's word on a setting stands in for the guide's guess
    const missed = wanted.filter((k) => v[k] === "off" && !kept.has(k) && !recs.some((r) => r.setting === k));
    const open = recs.filter((r) => form.value(r.setting) !== r.value && !kept.has(r.setting));
    redraw(hintBox, [programs, browsing, missed, open], () => {
      if (missed.length === 0 && open.length === 0) {
        return [];
      }
      const words: Record<Missed, [string, string]> = {
        keyring: [g.keyringOff, g.keyringUse],
        clipboard: [g.clipboardOff, g.clipboardUse],
        passkeys: [g.passkeysOff(browsing), g.passkeysUse],
      };
      const line = (setting: Missed) =>
        h(
          "li",
          null,
          h(
            "div",
            { class: "guide-hint-line" },
            h("span", null, words[setting][0]),
            button(words[setting][1], () => adopt(setting), { size: "sm", key: key + ":adopt:" + setting }),
          ),
        );
      return [
        callout(
          "info",
          "note",
          open.length > 0 && h("p", null, t.recommend.lead([...new Set(open.flatMap((r) => r.apps))].join(t.exits.listSep))),
          open.length > 0 && recommendList(open),
          open.length > 0 && h("div", { class: "row-gap" }, button(t.recommend.apply, () => takeAll(open), { size: "sm", key: key + ":recommend" })),
          missed.length > 0 && h("p", null, g.picked(programs)),
          missed.length > 0 && h("ul", null, ...missed.map(line)),
          button(
            g.keep,
            () => {
              [...missed, ...open.map((r) => r.setting)].forEach((k) => kept.add(k));
              draw();
              fromHint();
            },
            { size: "sm", kind: "ghost", key: key + ":adopt:keep" },
          ),
        ),
      ];
    });
    hintBox.hidden = missed.length === 0 && open.length === 0;
  }

  function draw(): void {
    const v = values();
    for (const r of radios) {
      r.el.checked = v[r.setting] === r.value;
    }
    for (const w of ways) {
      w.el.setAttribute("aria-pressed", String(w.mode === mode));
    }
    drawHint(v);
    redraw(micNote, v.audio === "both", () => (v.audio === "both" ? [callout("warn", "note", t.create.guide.audio.bothWarn)] : []));
    micNote.hidden = v.audio !== "both";
  }

  // feature is one setting: what it is, and each choice with what it means.
  function feature(setting: Guided, glyph: IconName, title: string, text: string, options: { value: string; name: string; text: string }[], note?: HTMLElement): HTMLElement {
    const id = key + "-guide-" + setting;
    return h(
      "section",
      { class: "feature", role: "radiogroup", "aria-labelledby": id, "aria-describedby": id + "-text", "data-setting": setting },
      h(
        "div",
        { class: "feature-head" },
        h("span", { class: "feature-icon", "aria-hidden": "true" }, icon(glyph)),
        h("div", null, h("h3", { class: "feature-title", id }, title), h("p", { class: "hint", id: id + "-text" }, text)),
      ),
      h(
        "div",
        { class: "feature-options", "data-count": options.length },
        ...options.map((o) => {
          const radio = h("input", {
            type: "radio",
            name: key + "-" + setting,
            value: o.value,
            "data-key": key + ":" + setting + ":" + o.value,
            onchange: () => {
              form.set(setting, o.value);
              kept.delete(setting);
              byHand();
              draw();
            },
          });
          radios.push({ setting, value: o.value, el: radio });
          return h(
            "label",
            { class: "radio-card feature-option" },
            radio,
            h(
              "span",
              null,
              h("span", { class: "feature-option-name" }, o.name, suggested[setting] === o.value && badge(t.create.guide.recommended, "accent")),
              h("span", { class: "hint" }, o.text),
            ),
          );
        }),
      ),
      note,
    );
  }

  function label(): void {
    const g = t.create.guide;
    const c = t.appConfig;
    lede.textContent = g.lede;
    presetBox.setAttribute("aria-label", g.presets);
    ways = modes.map(({ mode: m, glyph }) => ({
      mode: m,
      el: h(
        "button",
        { type: "button", class: "preset", "aria-pressed": "false", "data-key": key + ":preset:" + m, onclick: () => choose(m) },
        h("span", { class: "preset-icon", "aria-hidden": "true" }, icon(glyph)),
        h(
          "span",
          { class: "preset-words" },
          h("span", { class: "preset-name" }, g.preset[m].name, m === "desktop" && badge(g.recommended, "accent"), h("span", { class: "preset-check", "aria-hidden": "true" }, icon("check", "sm"))),
          h("span", { class: "preset-text" }, g.preset[m].text),
        ),
      ),
    }));
    presetBox.replaceChildren(...ways.map((w) => w.el));
    radios = [];
    featureBox.replaceChildren(
      feature("clipboard", "copy", c.clipboard, g.clipboard.text, [
        { value: "off", name: c.off, text: g.clipboard.off },
        { value: "to-guest", name: c.toGuest, text: g.clipboard.toGuest },
        { value: "to-host", name: c.toHost, text: g.clipboard.toHost },
        { value: "both", name: c.both, text: g.clipboard.both },
      ]),
      feature("drop", "upload", c.drop, g.drop.text, [
        { value: "off", name: c.off, text: g.drop.off },
        { value: "on", name: c.on, text: g.drop.on },
      ]),
      feature("notifications", "bell", c.notifications, g.notifications.text, [
        { value: "off", name: c.off, text: g.notifications.off },
        { value: "on", name: c.on, text: g.notifications.on },
      ]),
      feature(
        "audio",
        "volume",
        g.audio.title,
        g.audio.text,
        [
          { value: "out", name: g.audio.outName, text: g.audio.out },
          { value: "both", name: g.audio.bothName, text: g.audio.both },
          { value: "off", name: c.off, text: g.audio.off },
        ],
        micNote,
      ),
      feature("keyring", "key", g.keyring.title, g.keyring.text, [
        { value: "off", name: c.keyringOff, text: g.keyring.off },
        { value: "host", name: c.keyringHost, text: g.keyring.host },
      ]),
      feature("passkeys", "fingerprint", c.passkeys, g.passkeys.text, [
        { value: "off", name: c.off, text: g.passkeys.off },
        { value: "host", name: c.passkeysHost, text: g.passkeys.host },
      ]),
    );
    moreFold = fold(key + ":more", g.more, g.moreHint, [h("div", { class: "setrows" }, ...folded.map((k) => form.rows[k]))], { flat: true });
    if (moreOpen) {
      moreFold.open = true;
    }
    moreBox.replaceChildren(moreFold);
    // the hint and the note are written in the language of the page
    delete hintBox.dataset.shows;
    delete micNote.dataset.shows;
    draw();
  }

  label();
  return {
    el,
    label,
    sync() {
      const v = values();
      mode = presetOf(v);
      own = mode === "custom" ? v : null;
      kept.clear();
      draw();
    },
    picked(apps) {
      programs = apps.map((app) => app.name);
      browsing = apps.filter((app) => browsers.has(app.id)).map((app) => app.name);
      draw();
    },
    recommend(list) {
      recs = list;
      draw();
    },
    more(open) {
      moreOpen = open;
      if (moreFold) {
        moreFold.open = open;
      }
    },
  };
}
