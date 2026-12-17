# Roadmap

Planned work for the next release of this fork. Items move to the release notes once they ship; the Roadmap sections of README.md and README.zh-CN.md list the next few in one line each and are updated in the same release.

## High priority

Next in line, each written to be picked up on its own.

- **`pvm app`: Xpra speed.** Measured on WHPX with Xpra 6.5.6 and the Windows client, the time goes to the number of pixels and to the app's own drawing. Xpra encodes at most 36 to 45 Mpx/s whatever the encoding; sending text losslessly (v1.5.2, v1.5.6) took text scrolling from about 11 to 19-24 fps. Three proposals, measured and adopted one at a time:
  1. *Scale in the guest instead of the client.* `pvm app config --scale` has the Xpra client enlarge the windows (`--desktop-scaling`), which is the slow part. For a host display scaled above 100%, set the scale in the guest (`GDK_DPI_SCALE`, `Xft.dpi`, `QT_SCALE_FACTOR`, Chromium `--force-device-scale-factor`) and keep the client at 1:1. `--scale` stays the opt-in that trades sharp text for fewer pixels.
  2. *Composited scrolling in Chromium apps.* Evaluate `--enable-prefer-compositing-to-lcd-text` and guest fontconfig so Chromium scrolls by moving layers instead of repainting them.
  3. *mmap over ivshmem (follow-up with `pvm-qemu`).* Pixels go through shared memory instead of `pvm.stream`; requires adding a Windows named shared-memory backend and `ivshmem-plain` in `pvm-qemu` first.

  Measure delivered fps as the window's `total_pixels` delta divided by its size (`xpra info`), never Chromium's own frame counter. Check GPU paths with `xpra screenshot`. Keep only proposals that gain and record numbers in [docs/design/app.md](design/app.md).

- **Named exit groups (failover + 60s failback) and named split-rule groups.**
  - Named exit groups (`pvm exit group set us-pool exit1 exit2 ...`) act as ordered failover targets usable by the cluster default, individual VMs, and split-rule entries. When the primary drops, traffic moves to the next healthy exit; once the primary passes 60 seconds of continuous health checks, traffic fails back automatically without churning running VM timezones; if every exit in the group is down, the kill-switch stays fail-closed (`noexit`).
  - Named split-rule groups (`pvm route group ...`) replace the single cluster-global flat rule list. Each rule group is a first-class route target (`pvm route dev1 --via work-rules`) evaluated strictly top-to-bottom (`domain-suffix`, `domain-prefix`, `domain-keyword`, `cidr`, and optional `any` `*`) with an immutable terminal `noexit` fallback at the bottom. Reserved names, exits, exit groups, and rule groups share one collision-free namespace, and rule groups cannot nest other rule groups.

- **Resumable VM creation pipeline.** Move multi-step VM creation (image fetch/bake, disk creation, route binding, app config, VM start/readiness, app installs) into a daemon-owned background pipeline decoupled from the PVM Desktop process:
  - Closing PVM Desktop leaves the creation pipeline running in the daemon; reopening PVM Desktop re-attaches to the live progress stream automatically.
  - Stopping `pvm create` in the CLI (`Ctrl+C`) explicitly cancels the job.
  - If the daemon or host restarts mid-create, persisted pipeline state lets CLI or PVM Desktop offer a one-click resume from the exact unfinished step without silently starting large downloads or bakes on boot.

- **Pluginized in-VM app installation.**
  - Keep `firefox`, `gedit`, and `thunar` as `builtin` catalog entries in the `pvm` binary; move vendor-specific apps (`pvm-app-claude-code`, `pvm-app-claude-desktop`, `pvm-app-codex`) into separate official plugin repositories aggregated by `BitterOrange/pvm-apps` (`index.json` + `index.json.sig`).
  - Store installed plugins under `~/.pvm/apps/` using `.pvmapp` archives embedding `manifest.json` (versioned spec in `docs/plugin-spec/v1.md`), `install.sh`, `uninstall.sh`, optional `upgrade.sh`, optional `icon.png`, and optional `files/` payload, plus per-VM install receipts under `~/.pvm/vms/<vm>/apps/<id>/`.
  - Verify remote index and package signatures in pure Go using OpenSSH `SSHSIG` (defaulting to `ecdsa-sha2-nistp384`, also accepting `ecdsa-sha2-nistp521` and `ssh-ed25519`) and SHA256; require explicit `--override` when replacing a built-in or existing ID; separate host recipe replacement from user-triggered in-VM `pvm app upgrade`.

## Planned

- **`pvm app` beyond native Windows, and input method text in programs without ibus.** WSL2 support, and the clipboard bridge on Linux hosts, which carries text only, sends guest text back to the guest and ignores password managers' markers (the macOS bridge was run end to end and fixed in v1.5.1; see [docs/design/app.md](design/app.md#clipboard)). Input method text now goes in through an ibus engine in the Xpra server; the `xdotool` fallback for programs without ibus could still lose a character from the first word. See [docs/design/app.md](design/app.md#input-methods).
- **`pvm app`: input method candidates beyond Windows.** Since v1.3.4 the candidates of a host input method open at the app's text cursor on Windows hosts. Left: the macOS and Linux clients, and a Chromium app's cursor moved without a click or a key, as by scrolling. See [docs/design/app.md](design/app.md#input-methods).

- **`pvm-exit`: after v1.5.0.**
  - A short pairing code in place of the invite string, for when there is no SSH and no safe channel for a long string: a PAKE such as SPAKE2 or CPace binds a few words read aloud to the server's fingerprint, so a guessed code allows one attempt only. Needs a vetted Go implementation.
  - Homebrew for Linux, if asked for.

- **WHPX: PerfVM, and the upstream CET fix.** Every VM on a build `pvmqemu.json` declares `whpx_avx_ok` is a PerfVM on WHPX (`perfvm: off` in `config.yaml` turns it off for all): `host,-cet-ss,-cet-ibt` with the guest kernel arg `clearcpuid=user_shstk,ibt` ([qemu-project/qemu#5031](https://gitlab.com/qemu-project/qemu/-/work_items/5031)). Left: a soak on an AMD host (phase 2c of [docs/design/qemu.md](design/qemu.md#phase-2c-v15x)); and once upstream fixes the bug, a build declaring `whpx_cpuid_cet`, on which the AVX profile needs no guest kernel args.

- **Windows CI.** The `Windows · CLI and Desktop` job runs `go vet ./...`, builds `pvm.exe` and `pvm-desktop.exe` natively, and runs the tests of every package except the Unix-only parts of `internal/cli`. Left: the rest of `cli`, which spawns itself.

- **`pvm desktop` as a host window.** `pvm desktop --modern` opens the VM's XFCE desktop in one Xpra window on the host on `:101` next to the app display, with the VM's `pvm app config` settings and host input method text; `--public` and `--open` stay with the noVNC page, which stays the default as `--legacy` ([docs/design/app.md](design/app.md#desktop-window)). Left: `--modern` as the default, PVM Desktop's desktop button, and inside a workspace, the file manager opening on the workspace folder.

- **PVM Desktop, the graphical app.** Ships on macOS, Linux, and Windows with self-update downloads, Images management, Exit protocol/speed tests, step-by-step progress/recovery views, and Windows Explorer context menu integration. Left:
  - A tray icon with VM state.
  - Screens for snapshots, port maps, mounts and logs.
  - The WSL2 backend, which today only gets an explanation page.
  - Frontend views for exit groups, drag-and-drop named split-rule groups, resumable create attachment, and app plugin sources/plugins.

## Candidates

Not yet scheduled.

- **Stefan Weil's QEMU for Windows as another official build.** qemu.org links his installers next to MSYS2. Against it today: expired signing certificate, no package manager record, custom patches, and tracking major releases rather than bugfix releases. Requires changing the two-source rule in AGENTS.md and SECURITY.md.
- **UDP port maps without the gateway VM (optional).** Move UDP maps off the gateway's QEMU user network onto `pvm.stream` datagram framing to remove the 64-socket Windows QEMU limit.
- **WHPX end-to-end tests.** Create, `pvm ssh`, workspace mount and `pvm app` on a self-hosted WHPX runner (manually dispatched only, never on pull requests).
- **`pvm app`: fewer frames while the VM's windows are in the background.** The maintainer leans against doing this unless needed.
