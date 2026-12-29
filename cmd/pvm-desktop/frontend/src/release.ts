// Release Notes modal and safe DOM-only Markdown renderer.
// index.html enforces default-src 'none' and forbids innerHTML, so all
// markup is constructed with h() and document.createTextNode().

import { backend, errorText, openURL, type DesktopUpgradeInfo } from "./api";
import { badge, button, callout, dialog, h, mono, select, spinner, tag, type Child } from "./dom";
import { language, t } from "./i18n";
import { icon } from "./icons";
import { act, busy, data, toast } from "./store";

const isGitHubURL = (url: string): boolean => url.startsWith("https://github.com/");

export function windowsFormatSwitchNotice(platform: string, info: DesktopUpgradeInfo | null): Child {
  if (platform !== "windows" || info === null || (info.installer_kind !== "exe" && info.installer_kind !== "msi")) {
    return false;
  }
  const curLabel = info.installer_kind.toUpperCase();
  const altLabel = info.installer_kind === "msi" ? "EXE" : "MSI";
  const altAsset = info.installer_kind === "msi" ? "pvm_windows_amd64_setup.exe" : "pvm_windows_amd64_setup.msi";
  const altURL =
    isGitHubURL(info.download_url) && info.asset_name !== "" && info.download_url.endsWith(info.asset_name)
      ? info.download_url.slice(0, -info.asset_name.length) + altAsset
      : isGitHubURL(info.release_url)
        ? info.release_url
        : "https://github.com/BitterOrange/pvm/releases/latest";
  return h(
    "p",
    { class: "hint" },
    t.settings.windowsFormatLockedHint(curLabel, altLabel),
    " ",
    h(
      "button",
      { type: "button", class: "linkbtn", onclick: () => openURL(altURL) },
      icon("external", "sm"),
      t.settings.windowsDownloadAlt(altLabel),
    ),
  );
}

// renderInline parses **bold**, `code`, and [label](https://github.com/...)
// into safe DOM nodes. Any other URL scheme or host renders as plain text.
function renderInline(line: string): Node[] {
  const out: Node[] = [];
  const token = /\*\*([^*\n]+)\*\*|`([^`\n]+)`|\[([^\]\n]+)\]\(([^)\s]+)\)/g;
  let last = 0;
  let match: RegExpExecArray | null;
  while ((match = token.exec(line)) !== null) {
    if (match.index > last) {
      out.push(document.createTextNode(line.slice(last, match.index)));
    }
    if (match[1] !== undefined) {
      out.push(h("strong", null, match[1]));
    } else if (match[2] !== undefined) {
      out.push(h("code", { class: "mono" }, match[2]));
    } else if (match[3] !== undefined && match[4] !== undefined) {
      const label = match[3];
      const href = match[4];
      if (isGitHubURL(href)) {
        out.push(
          h(
            "button",
            {
              type: "button",
              class: "linkbtn",
              onclick: () => openURL(href),
            },
            label,
          ),
        );
      } else {
        out.push(document.createTextNode(match[0]));
      }
    }
    last = token.lastIndex;
  }
  if (last < line.length) {
    out.push(document.createTextNode(line.slice(last)));
  }
  return out;
}

interface ListItem {
  indent: number;
  text: string;
}

function buildList(items: ListItem[]): HTMLUListElement {
  const root = h("ul", { class: "release-list" });
  const stack: { indent: number; ul: HTMLUListElement; lastLi: HTMLLIElement | null }[] = [{ indent: -1, ul: root, lastLi: null }];
  for (const item of items) {
    while (stack.length > 1 && item.indent <= stack[stack.length - 1].indent) {
      stack.pop();
    }
    const top = stack[stack.length - 1];
    if (item.indent > top.indent && top.lastLi !== null) {
      const nested = h("ul", { class: "release-list release-list--nested" });
      top.lastLi.append(nested);
      stack.push({ indent: item.indent, ul: nested, lastLi: null });
    }
    const target = stack[stack.length - 1];
    const li = h("li", null, ...renderInline(item.text));
    target.ul.append(li);
    target.lastLi = li;
  }
  return root;
}

export function renderReleaseMarkdown(src: string): HTMLElement {
  const root = h("div", { class: "release-notes" });
  const lines = src.replace(/\r\n/g, "\n").split("\n");
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];
    const trimmed = line.trim();

    if (trimmed === "") {
      i++;
      continue;
    }

    if (trimmed.startsWith("```")) {
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !lines[i].trim().startsWith("```")) {
        codeLines.push(lines[i]);
        i++;
      }
      if (i < lines.length) {
        i++;
      }
      root.append(h("pre", { class: "release-code" }, h("code", { class: "mono", lang: "en" }, codeLines.join("\n"))));
      continue;
    }

    if (trimmed.startsWith("### ")) {
      root.append(h("h4", { class: "release-h4" }, ...renderInline(trimmed.slice(4).trim())));
      i++;
      continue;
    }

    if (trimmed.startsWith("## ")) {
      root.append(h("h3", { class: "release-h3" }, ...renderInline(trimmed.slice(3).trim())));
      i++;
      continue;
    }

    if (trimmed.startsWith("# ")) {
      root.append(h("h3", { class: "release-h3" }, ...renderInline(trimmed.slice(2).trim())));
      i++;
      continue;
    }

    if (/^\s*[-*]\s+/.test(line)) {
      const items: ListItem[] = [];
      while (i < lines.length) {
        const m = /^(\s*)[-*]\s+(.*)$/.exec(lines[i]);
        if (!m) {
          break;
        }
        items.push({ indent: m[1].replace(/\t/g, "  ").length, text: m[2].trim() });
        i++;
      }
      root.append(buildList(items));
      continue;
    }

    const para: string[] = [];
    while (i < lines.length) {
      const cur = lines[i];
      const curTrim = cur.trim();
      if (curTrim === "" || curTrim.startsWith("```") || curTrim.startsWith("#") || /^\s*[-*]\s+/.test(cur)) {
        break;
      }
      para.push(curTrim);
      i++;
    }
    if (para.length > 0) {
      root.append(h("p", null, ...renderInline(para.join(" "))));
    }
  }

  return root;
}

const formatDate = (iso: string): string => {
  if (iso === "") {
    return "";
  }
  const match = /^(\d{4}-\d{2}-\d{2})/.exec(iso);
  if (match) {
    return match[1];
  }
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toISOString().slice(0, 10);
};

export interface ReleaseDialogOptions {
  onGoToUpdates: () => void;
  onChanged?: () => void;
}

function confirmInstall(info: DesktopUpgradeInfo, onDone?: () => void): void {
  dialog({
    title: [t.settings.installTitle(info.latest)],
    content: [h("p", null, t.settings.installText), h("p", { class: "hint" }, t.settings.installVMs)],
    submit: t.settings.installRestart,
    submitIcon: "download",
    narrow: true,
    onSubmit: () => {
      void act(["settings:upgrade"], () => backend().ApplyDesktopUpgrade()).then(() => onDone?.());
    },
  });
}

export function openReleaseDialog(opts: ReleaseDialogOptions): void {
  const titleText = h("span", null, t.release.title(data.upgrade || data.state?.app_version || ""));
  const body = h("div", { class: "release-body" });
  const handle = dialog({
    title: [icon("sparkle"), titleText],
    content: [body],
    submit: "",
    dismiss: t.release.later,
    wide: true,
    onSubmit: () => {},
  });

  let info: DesktopUpgradeInfo | null = null;
  let notesError = "";
  let notesLoading = false;
  let switching = false;

  const paint = (): void => {
    if (!handle.isOpen()) {
      return;
    }
    const ver = info?.latest || data.upgrade || info?.current || data.state?.app_version || "";
    titleText.textContent = t.release.title(ver);

    if (!info) {
      if (notesError !== "") {
        body.replaceChildren(callout("warn", "alert", t.release.offline, " ", notesError));
      } else {
        body.replaceChildren(h("p", { class: "loading", role: "status" }, spinner(true), t.release.loading));
      }
      return;
    }

    const working = busy.has("settings:upgrade") || switching;
    const isZh = language().startsWith("zh");
    const kind = info.installer_kind.toUpperCase();
    const isAuto = info.installer_kind !== "" && info.installer_kind === info.auto_installer_kind;
    const downloaded = info.downloaded_path !== "";
    const published = formatDate(info.published_at);
    const hasReleaseURL = isGitHubURL(info.release_url);
    const hasDownloadURL = isGitHubURL(info.download_url);
    const platform = data.state?.platform ?? "";

    const metaChildren: Child[] = [
      h(
        "span",
        { class: "release-versions" },
        mono(info.current || data.state?.app_version || ""),
        info.latest !== "" && h("span", { class: "muted", "aria-hidden": "true" }, " → "),
        info.latest !== "" && mono(info.latest),
      ),
      published !== "" && h("span", { class: "muted" }, t.release.published(published)),
      kind !== "" && tag(kind),
      isAuto && badge(t.release.autoMatched, "ok", icon("check")),
      info.available && badge(downloaded ? t.release.downloaded : t.release.available, downloaded ? "ok" : "accent", icon(downloaded ? "check" : "sparkle")),
      hasReleaseURL &&
        h(
          "button",
          {
            type: "button",
            class: "linkbtn release-external",
            onclick: () => openURL(info!.release_url),
          },
          icon("external", "sm"),
          t.release.githubRelease,
        ),
    ];

    let installerSwitcher: Child = false;
    if (info.available_installers.length > 1) {
      const sel = select(
        info.available_installers.map((k) => ({ value: k, label: k.toUpperCase() })),
        info.installer_kind,
        {
          id: "release-installer-select",
          disabled: working,
          "aria-label": t.release.installerLabel,
          onchange: () => {
            const next = sel.value;
            switching = true;
            paint();
            void backend()
              .SelectDesktopInstaller(next)
              .then(
                (updated) => {
                  info = updated;
                  opts.onChanged?.();
                },
                (e) => toast(t.common.notRun, errorText(e)),
              )
              .finally(() => {
                switching = false;
                paint();
              });
          },
        },
      );
      installerSwitcher = h(
        "div",
        { class: "release-installer" },
        h("label", { class: "muted", for: sel.id }, t.release.installerLabel),
        sel,
        info.asset_name !== "" && mono(info.asset_name),
      );
    }

    const notesText = isZh ? info.notes_zh || info.notes_en : info.notes_en || info.notes_zh;
    let notesNode: Child;
    if (notesLoading) {
      notesNode = h("p", { class: "loading", role: "status" }, spinner(true), t.release.loading);
    } else if (notesText.trim() !== "") {
      notesNode = renderReleaseMarkdown(notesText);
    } else {
      notesNode = callout(
        "info",
        "note",
        notesError !== "" ? t.release.offline + " " + notesError + " " : t.release.empty,
        hasReleaseURL &&
          h(
            "button",
            {
              type: "button",
              class: "linkbtn",
              onclick: () => openURL(info!.release_url),
            },
            t.release.githubRelease,
          ),
      );
    }

    const ghNotice: Child = !downloaded && info.available && !info.can_verify_download && callout("warn", "alert", t.release.ghRequired);

    const actions: Child[] = [];
    if (info.available) {
      if (downloaded) {
        if (info.can_auto_apply) {
          actions.push(
            button(
              t.settings.installRestart,
              () => {
                const currentInfo = info!;
                handle.close();
                confirmInstall(currentInfo, opts.onChanged);
              },
              { kind: "primary", icon: "download", disabled: working, key: "release:install" },
            ),
            button(
              t.settings.showInFolder,
              () => void backend().RevealDesktopUpgrade().catch((e) => toast(t.common.notRun, errorText(e))),
              { icon: "folder", disabled: working, key: "release:reveal" },
            ),
          );
        } else if (platform === "darwin") {
          actions.push(
            button(
              t.settings.openDmg,
              () => void act(["settings:upgrade"], () => backend().ApplyDesktopUpgrade()).then(() => opts.onChanged?.()),
              { kind: "primary", icon: "download", disabled: working, key: "release:open-dmg" },
            ),
            button(
              t.settings.showInFinder,
              () => void backend().RevealDesktopUpgrade().catch((e) => toast(t.common.notRun, errorText(e))),
              { icon: "folder", disabled: working, key: "release:reveal" },
            ),
          );
        } else {
          actions.push(
            button(
              t.settings.showInFolder,
              () => void backend().RevealDesktopUpgrade().catch((e) => toast(t.common.notRun, errorText(e))),
              { kind: "primary", icon: "folder", disabled: working, key: "release:reveal" },
            ),
          );
        }
      } else if (info.can_verify_download) {
        actions.push(
          button(
            t.release.downloadInstaller(kind),
            () => {
              void act(["settings:upgrade"], () => backend().DownloadDesktopUpgrade())
                .then(() => backend().DesktopUpgrade())
                .then(
                  (updated) => {
                    info = updated;
                    opts.onChanged?.();
                  },
                  () => undefined,
                )
                .finally(paint);
              paint();
            },
            { kind: "primary", icon: "download", disabled: working, key: "release:download" },
          ),
        );
        if (hasDownloadURL) {
          actions.push(
            button(t.settings.downloadInBrowser, () => openURL(info!.download_url), { kind: "ghost", icon: "external", key: "release:browser" }),
          );
        }
      } else if (hasDownloadURL) {
        actions.push(
          button(t.release.downloadInBrowserKind(kind), () => openURL(info!.download_url), { kind: "primary", icon: "external", key: "release:browser" }),
        );
      }
    }

    actions.push(
      button(
        t.release.goToUpdates,
        () => {
          handle.close();
          opts.onGoToUpdates();
        },
        { kind: "ghost", key: "release:updates" },
      ),
    );

    const linuxDebHint: Child =
      downloaded &&
      !info.can_auto_apply &&
      platform !== "darwin" &&
      info.installer_kind === "deb" &&
      info.asset_name !== "" &&
      h("p", { class: "hint" }, t.settings.linuxDebHint(info.asset_name));

    const parts: Child[] = [
      h("div", { class: "release-meta" }, ...metaChildren),
      installerSwitcher,
      ghNotice,
      notesNode,
      linuxDebHint,
      windowsFormatSwitchNotice(platform, info),
      h("div", { class: "release-actions" }, ...actions),
    ];
    body.replaceChildren(...parts.filter((n): n is Node | string => typeof n === "string" || n instanceof Node));
  };

  paint();

  void backend()
    .DesktopUpgrade()
    .then(
      (loaded) => {
        info = loaded;
        if (loaded.available && loaded.notes_en === "" && loaded.notes_zh === "") {
          notesLoading = true;
          paint();
          return backend()
            .ReleaseNotes()
            .then(
              (withNotes) => {
                info = withNotes;
              },
              (e) => {
                notesError = errorText(e);
              },
            )
            .finally(() => {
              notesLoading = false;
              paint();
            });
        }
        paint();
      },
      (e) => {
        notesError = errorText(e);
        paint();
      },
    );
}
