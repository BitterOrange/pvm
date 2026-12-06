// The window's own look, kept by prefs like the language: light, dark, or
// "system", which follows Windows.

import * as prefs from "./prefs";

export type Theme = "system" | "light" | "dark";

function stored(): Theme {
  const value = prefs.load("theme");
  return value === "light" || value === "dark" ? value : "system";
}

let chosen = stored();

export const theme = (): Theme => chosen;

function apply(): void {
  if (chosen === "system") {
    delete document.documentElement.dataset.theme;
  } else {
    document.documentElement.dataset.theme = chosen;
  }
}

export function chooseTheme(next: Theme): void {
  chosen = next;
  prefs.save("theme", next === "system" ? null : next);
  apply();
}

apply();

// What a click on an app of a stopped VM does: start the VM and open the
// app, or ask first.
export type WhenStopped = "start" | "ask";

export const whenStopped = (): WhenStopped => (prefs.load("when-stopped") === "ask" ? "ask" : "start");

export const chooseWhenStopped = (next: WhenStopped): void => prefs.save("when-stopped", next === "start" ? null : next);
