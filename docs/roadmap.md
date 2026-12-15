# Roadmap

Planned work for the next release of this fork. Items move to the release notes once they ship; the Roadmap sections of README.md and README.zh-CN.md list the next few in one line each and are updated in the same release.

## High priority

Next in line, each written to be picked up on its own. The Xpra work starts first.

- **`pvm app`: Xpra speed, starting now.** Measured on WHPX with Xpra 6.5.6 and the Windows client, the time goes to the number of pixels and to the app's own drawing. Xpra encodes at most 36 to 45 Mpx/s whatever the encoding; sending text losslessly (v1.5.2, v1.5.6) took text scrolling from about 11 to 19-24 fps. Three proposals, measured and adopted one at a time:
  1. *Scale in the guest instead of the client.* `pvm app config --scale` has the Xpra client enlarge the windows (`--desktop-scaling`), which is the slow part. gedit drag-select at 1450x849, all rgb24, measured as the client's ack latency (`Xpra_cmd info` on the host):
     - client scale 1.25: 113 ms;
     - scale 1: 14 ms;
     - the app itself drawing at 1.25 (`GDK_DPI_SCALE`, window 1812x1061, the same visible size): 15 ms.

     For a host display scaled above 100%, set the scale in the guest instead and keep the client at 1:
     - GTK: `GDK_SCALE` or `GDK_DPI_SCALE`;
     - X resources: `Xft.dpi`;
     - Qt: `QT_SCALE_FACTOR`;
     - Chromium and Electron: `--force-device-scale-factor`.

     `--scale` stays the opt-in that trades sharp text for fewer pixels. The guest draws more pixels than with `--scale`, so measure scroll fps both ways before choosing the default.
  2. *mmap over ivshmem.* Pixels go through shared memory instead of the `pvm.stream` channel. A prototype on WSL2/KVM:
     - Firefox at 1800x1100 scrolled at 11 fps instead of 9, with 172 ms latency instead of 232;
     - the Xpra server used 55% instead of 77%, and the guest agent 8% instead of 21%.

     It needs pvm-qemu support on Windows, where builds have only `memory-backend-ram` and no `ivshmem`:
     - a shared memory backend that the Windows Xpra client can map as a named section (`mmap.mmap(0, size, name)`), plus `ivshmem-plain`;
     - a capability in `pvmqemu.json`;
     - hot-plug onto a free `pcie-root-port`;
     - the server's `--mmap` on the device's BAR2 resource.

     Scope it with pvm-qemu first.
  3. *Composited scrolling in Chromium apps.* Try `--enable-prefer-compositing-to-lcd-text`: Chromium may then scroll by moving layers instead of repainting them. The guest's fontconfig sets `rgba=rgb`, which may be what keeps Chromium off that path. Untested; measure scroll fps and text quality in Claude Desktop and Chrome.

  Measure delivered fps as the window's `total_pixels` delta divided by its size (`xpra info`), never Chromium's own frame counter. Check GPU paths with `xpra screenshot`. Done when each proposal is measured on WHPX against master, kept only if it gains, and its numbers are in [docs/design/app.md](design/app.md).

- **Progress for long operations: every step, its own progress, and the time left.** These operations show a few stage lines today (`[5/5] provision`), and a bake shows raw apt output for many minutes:
  - baking an image;
  - creating a VM;
  - `pvm app install`;
  - installing a pvm-qemu build (`pvm qemu install`).

  Wanted, in the CLI and in PVM Desktop alike:
  - The named steps of the operation, with the current one marked, and inside a step its own progress wherever it can be measured:
    - *Bake:*
      - base image download (bytes);
      - first boot and cloud-init;
      - package prefetch (packages and MiB of the parallel download, as in `[provision] 615 packages, 620 MiB`);
      - apt upgrade and install (packages set up out of the total);
      - the Firefox snap and its content snaps (download progress of snapd's change);
      - system configuration;
      - shutdown;
      - flattening the disk (qemu-img percent);
      - publishing.
    - *Create:*
      - the image: cached, downloaded or baked, with the bake's steps nested;
      - the disk;
      - boot and cloud-init;
      - the guest agent;
      - the gateway and route;
      - ready.
    - *App install:* per app, its script's steps (repository, download, install), and the Xpra app support that a window app gets first.
    - *pvm-qemu build:*
      - download (bytes);
      - attestation and checksum checks;
      - unpacking;
      - capability probe and test start.
  - Time left. Where there is a byte count, it comes from the measured rate. Otherwise it comes from how long the same step took on this host before, recorded under `~/.pvm`. Until either exists it shows as unknown, never as a guess.
  - One machine-readable event stream (the daemon's job events and `--json`), which both the CLI and PVM Desktop render, so that the app parses no human output.
  - A failure names the step it failed in and keeps the finished steps on screen.

  Where to start:
  - daemon stages: `internal/daemon/progress.go`;
  - CLI rendering: `internal/cli/progress.go`;
  - the bake: `internal/image/bake.go` and `provision.go`;
  - catalog installs: `internal/daemon/appinstall.go`;
  - pvm-qemu downloads: `internal/qemu/fetch.go`;
  - PVM Desktop tasks: `internal/desktop/task.go`.

  Status: implemented in the shared progress engine (`internal/progress`, `~/.pvm/step-times.json`), image fetch/bake (`internal/image`), QEMU install (`internal/qemu`), app install (`internal/apps`, `internal/daemon`), daemon job event stream (`GET /v1/jobs/{id}/events`), CLI renderer and `--json` NDJSON streams (`image fetch`, `image build`, `create`, `start`, `app install`, `qemu install`, `job --follow`), the PVM Desktop Go backend + `api.ts` contract (`ProgressStep`, `Step`, `Task`), and PVM Desktop's task drawer and Create page, which draw the step trees, what a step measured and the times pvm sends ([docs/design/gui.md](design/gui.md#screens)). Left: a run of these screens in WebView2 against a real daemon; they were run in Chromium with the made-up backend only.

- **Retry a failed create.** When Create fails before the VM exists, PVM Desktop's task offers Retry, which runs the same create with the form's values; the form stays filled. Such failures include:
  - the image download or bake failed;
  - a check refused the request.

  A bake that failed keeps its build VM, so Retry resumes the bake instead of starting over.

  When the VM exists and a later step failed (boot, provision), Retry is not a second create. The VM's page offers what fits its state: start again, or delete and create again.

  The CLI prints the command to run again in both cases. Decide from the daemon's answer, which says whether the VM was created, not from the error text.

  Status: implemented in image bake resume (including sealed build VMs), daemon create/stage metadata (`vm_created`, `failed_step`, `recovery`), CLI retry/recovery hints, and PVM Desktop backend + `api.ts` (`Task.vm_created`, `Task.can_retry_create`, `VM.recovery`, `RestartVM`, `CreateTemplate`). PVM Desktop's screens have Retry on a failed create, in the task drawer and on the Create page, and "Start again" and "Delete and create again" on the VM's page and in the list ([docs/design/gui.md](design/gui.md#create)). Left: a run of these in WebView2 against a real daemon; they were run in Chromium with the made-up backend only.

## Planned

- **`pvm app` beyond native Windows, and input method text in programs without ibus.** WSL2 support, and the clipboard bridge on Linux hosts, which carries text only, sends guest text back to the guest and ignores password managers' markers (the macOS bridge was run end to end and fixed in v1.5.1; see [docs/design/app.md](design/app.md#clipboard)), and `pvm app` windows on Windows again since the upstream merge. Input method text now goes in through an ibus engine in the Xpra server. The `xdotool` fallback, for programs without ibus and for text sent before the engine is registered, could lose a character from the first word and once showed stray characters; the cause was not found. Install the MSI end to end. See [docs/design/app.md](design/app.md#input-methods).
- **`pvm app`: input method candidates beyond Windows.** Since v1.3.4 the candidates of a host input method open at the app's text cursor on Windows hosts. Left: the macOS and Linux clients, which need their own way to place the input method's window, and a Chromium app's cursor moved without a click or a key, as by scrolling. See [docs/design/app.md](design/app.md#input-methods).

- **Release checks for the installers and `install.sh`.** v1.4.1 ships both without QEMU. `installers.yml` runs master's `install.sh` against a release on Linux and macOS, and installs the Windows installers silently: NSIS fresh with `pvm qemu install -y` and `pvm qemu check --default`, the MSI over the same data, and an MSI upgrade from v1.3.6, each uninstalled with data and builds kept, checking `pvm version`, `pvm skill` against SKILL.md and the bundled Xpra client's 6.5.x line. It runs weekly against Latest, on PRs that touch the installers, after every tag's release and by hand. Left: its first green runs, against v1.5.0-rc2 and then Latest. See [docs/design/qemu.md](design/qemu.md).

- **`pvm-exit`: after v1.5.0.** v1.4.1 shipped `pvm-exit` and v1.5.0 removed `pvm exit-agent`; see their release notes. Left:
  - A short pairing code in place of the invite string, for when there is no SSH and no safe channel for a long string: a PAKE such as SPAKE2 or CPace binds a few words read aloud to the server's fingerprint, so a guessed code allows one attempt only. Needs a vetted Go implementation.
  - Homebrew for Linux, if asked for.

- **WHPX: PerfVM, and the upstream CET fix.** Every VM on a build `pvmqemu.json` declares `whpx_avx_ok` is a PerfVM on WHPX, with no per-VM switch (`perfvm: off` in `config.yaml` turns it off for all): `host,-cet-ss,-cet-ibt` with the guest kernel arg `clearcpuid=user_shstk,ibt`, because QEMU's WHPX backend passes Hyper-V's CET bits through CPUID and ignores `-cet-ss,-cet-ibt` ([qemu-project/qemu#5031](https://gitlab.com/qemu-project/qemu/-/work_items/5031)). The AVX profile passed 90-minute soaks on 10 vCPUs and about 20 hours of real use (10 vCPUs, Claude Desktop) on an Intel host; AES-GCM doubles and 7-Zip gains 6 to 8%. Left: a soak on an AMD host (phase 2c of [docs/design/qemu.md](design/qemu.md#phase-2c-v15x)); and once upstream fixes the bug, a build declaring `whpx_cpuid_cet`, on which the AVX profile needs no guest kernel args.

- **Windows CI.** The `windows` job runs `go vet ./...` and the tests of every package but `cli`, plus targeted `cli` tests such as the clipboard files and default VM. Tests that need Unix permission bits, Unix sockets, shell scripts standing in for commands, virtio-9p or Linux (the pvm-exit service) skip on Windows with the reason. `TestProbeInProcessUserspace` skips there too: with the exit server in the same process on Windows, the server's userspace stack stalls sending a probe download past 64 KiB over either transport. Exit servers run on Linux only, and a Windows client probing a Linux server downloads 32 MiB over both transports. Left: the rest of `cli`, which spawns itself. The installer checks are in `installers.yml` (above). This runs on hosted runners; the QEMU work needs no self-hosted runner.

- **`pvm desktop` as a host window.** `pvm desktop --modern` opens the VM's XFCE desktop in one Xpra window on the host, from a second Xpra server in desktop mode on `:101` next to the app display, with the VM's `pvm app config` settings and host input method text; `--public` and `--open` stay with the noVNC page, which stays the default as `--legacy` ([docs/design/app.md](design/app.md#desktop-window)). Left: `--modern` as the default in 1.6.x, PVM Desktop's desktop button, and inside a workspace, the file manager opening on the workspace folder.

- **PVM Desktop, the graphical app.** A window in the spirit of Docker Desktop for native Windows (WHPX), built with Wails and shipped in the Windows installers. Implemented: the core changes it needed in the CLI (a stored default VM, `pvm app` starting in the workspace folder, readiness in the VM list, the app catalog with `pvm app install`); the app itself, with the VM list (start, stop, delete, terminal, app, file manager), a create form with exit, app settings and preinstalled programs, exits and the default exit, workspaces with one-click terminal, app and file manager in the matching folder, the default VM and starting at login; the CI build; and the installers' file, Start menu shortcut and uninstall cleanup. Left:
  - The test from the installers on a native Windows host: install, uninstall, both login options and the WSL2 page. The app itself was run on a WHPX host from a local build; the list is in [docs/design/gui.md](design/gui.md#testing).
  - "Create PVM workspace" in the Explorer context menu, on the background of an open folder and on a folder itself. It opens PVM Desktop's create form with that folder as the host folder, in the running window when there is one. The installers write the entry under `HKCU\Software\Classes` (`Directory\Background\shell` and `Directory\shell`, no administrator rights) and remove it on uninstall. On Windows 11 a classic entry shows only under "Show more options"; the top-level menu needs an `IExplorerCommand` handler in a sparse package, to be decided.
  - `pvm upgrade` updates only `pvm.exe`; the app is updated by running the installer again. See "PVM Desktop updates itself" below.
  - A tray icon with VM state.
  - A daemon event stream in place of polling.
  - Screens for snapshots, port maps, mounts and logs.
  - The WSL2 backend, which today only gets an explanation page.
  - Exit lists with failover, a candidate below.
  - macOS and Linux builds.

- **PVM Desktop updates itself.** PVM Desktop is the client and the pvm daemon the server, so they update separately. Desktop checks for a newer release, downloads the installer that matches how it was installed (the `_setup.exe` or the `_setup.msi`), verifies it the way pvm verifies its own releases (attestation and `SHA256SUMS`), and runs it. It can also run `pvm upgrade` for the local pvm, and later for a remote one (WSL2, another host). Until then `pvm upgrade` updates only `pvm.exe`, and the installer updates the app.

- **Image management, part 1: the CLI.** A golden image is 4 to 5 GB, and every bake adds a version (v1, v2, ...) that is never removed. VMs' disks use one exact version as their backing file, so removing the files by hand breaks VMs. Add:
  - `pvm image rm <distro:version> [vN]`, which refuses while a VM's disk is backed by that version and names those VMs;
  - `pvm image prune`, which removes every version that no VM uses and that is not the newest, after showing the space it frees and asking;
  - a recipe version recorded in each golden image, raised whenever the bake gains a fix (such as Firefox's content snaps in v1.5.11). `pvm image list` and `pvm create` then name images baked from an older recipe and suggest a rebake.

  Show in `pvm image list`, also with `--json`, for each image:
  - size;
  - when it was baked;
  - the QEMU build that baked it;
  - which VMs use it;
  - whether it is the default.

- **Image management, part 2: an Images page in PVM Desktop.** On top of part 1, since the app only runs `pvm.exe`. The page lists base and golden images with the same fields, and offers:
  - bake and rebake, with the step progress above;
  - set as the default;
  - remove an unused image;
  - clean up old versions.

  The Create form marks an image from an older recipe and offers the rebake.

## Candidates

Not yet scheduled.

- **Stefan Weil's QEMU for Windows as another official build.** qemu.org links his installers next to MSYS2. They install in a few clicks into `C:\Program Files\qemu` and have WHPX. pvm would only find, check and run them, as with the other official builds, under a name of their own (`pvm qemu use weil`), so that the two Windows channels never stand in for each other. Against it today: the installers and their programs are signed with a certificate that expired in 2023, so Windows rejects the signature; no package manager records them, so the install folder is the only sign of the channel; they carry his own patches; and they follow QEMU's master and major releases, not its bugfix releases (11.1.0 from 2026-08, while 11.1.3 is out). It needs the two-source rule in AGENTS.md and SECURITY.md changed.

- **UDP port maps without the gateway VM (optional).** Since the upstream merge in v1.4.1, TCP maps of a running VM go over its `pvm.stream` channel. UDP maps still use the gateway's QEMU user network, which on native Windows limits the number of maps, because Windows QEMU polls at most 64 user-network sockets. Moving them needs datagram framing in the stream protocol, a decision on where guest-initiated maps (`pvm map` inside the VM) and clone `--inherit-ports` attach, and a migration that removes existing gateway forwards.
- **WHPX end-to-end tests.** Create, `pvm ssh`, workspace mount and `pvm app` on a real WHPX host. Hosted Windows runners are not expected to offer nested virtualization (to be confirmed), and TCG is too slow and misses WHPX-specific bugs, so this needs a self-hosted runner. As the repository is public, such a runner must only take manually dispatched runs, never pull requests.
- **Exit lists with failover.** A default exit list instead of one default exit: the first reachable exit carries a VM's traffic and the next takes over when it drops. Failover must keep the kill-switch fail-closed, so a VM with every exit down has no network, never the host's.
- **`pvm app`: fewer frames while the VM's windows are in the background. The maintainer leans against doing this.** Without a virgl GPU Chromium draws in software in the VM, and on X11 that path takes its frame rate from the XRandR refresh rate of the window's monitor (`XrandrIntervalOnlyVSyncProvider`); Xpra's virtual monitor runs at 50 Hz. Measured in a 10-vCPU WHPX VM with an animated artifact preview open in Claude Desktop and nothing else happening, by switching the monitor to a mode of the same size at runtime: at 50 Hz about 21 frames a second, 2.85 cores in the VM and 4 on the host for QEMU; 30 Hz changed nothing, as the VM could not draw more than that anyway; 15 Hz gave 16 frames and 1.7 to 2.1 cores; 5 Hz gave 5 frames and about 0.6 cores. `xpra_start.py` could switch the monitor to about 5 Hz while none of the VM's windows has the host's focus, and back when one gets it. Left open: Xpra recreating the modes when the client's screen changes, and checking that GTK apps and Firefox do not redraw or lay out again on the switch.
