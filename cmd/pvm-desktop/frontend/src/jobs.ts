// Creations the daemon keeps. A create goes on in the daemon when the app
// closes, and one that failed or was interrupted keeps how far it got.
// The app follows a running one again, and offers to resume or cancel
// the others, atop the VM list and in the task drawer.

import { backend, type CreateJob } from "./api";
import { button, checkbox, dialog, h, mono, redraw } from "./dom";
import { language, onLanguage, t } from "./i18n";
import { icon } from "./icons";
import { act, actStart, busy, data, onChange } from "./store";
import * as tasks from "./tasks";
import { configFlags, jobsSlot } from "./vms";
import { when } from "./workspaces";

// The steps of a create as the daemon plans them, in order.
const order = ["image", "disk", "route", "app_config", "gateway", "boot", "agent", "ready", "apps"];

// steps are the steps of job's create: the route, the App settings and
// the apps only when its request has them.
function steps(job: CreateJob): string[] {
  const r = job.request;
  return order.filter(
    (id) => (id !== "route" || (r.exit !== "" && r.exit !== "default")) && (id !== "app_config" || configFlags(r.app_config).length > 0) && (id !== "apps" || r.apps.length > 0),
  );
}

// stoppedAt is the step job stopped at: the one that failed, or the one
// at work when it was interrupted. A step pvm reports inside another,
// such as image/bake.packages, counts as the outer one.
const stoppedAt = (job: CreateJob): string => (job.failed_step || job.current_step).split("/")[0];

function summary(job: CreateJob): string {
  const r = job.request;
  return [r.image, r.exit === "" || r.exit === "default" ? t.jobs.viaDefault : t.jobs.via(r.exit), r.apps.join(", ")].filter(Boolean).join(" · ");
}

export function resume(name: string): void {
  // the drawer shows the create as it goes on
  const found = tasks.whenStarted("Create " + name, (id) => tasks.reveal(id));
  void actStart(name, () => backend().ResumeCreateVM(name)).finally(found);
}

const cancelNow = (name: string): Promise<boolean> => act(["job:" + name], () => backend().CancelCreateVM(name, false)).then((o) => o.task?.ok === true);

// cancel discards a job that does not run. It asks first when the VM was
// made: the daemon never deletes one, so the VM stays unless the app is
// asked to delete it too, once the creation is cancelled.
function cancel(job: CreateJob): void {
  if (!job.vm_created) {
    void cancelNow(job.name);
    return;
  }
  const remove = checkbox([t.jobs.deleteToo(job.name)], false, { "data-key": "job:" + job.name + ":delete" });
  dialog({
    title: t.jobs.cancelTitle(mono(job.name)),
    content: [h("p", null, t.jobs.cancelText), h("p", null, ...t.jobs.vmStays(h("strong", { lang: "en" }, job.name))), remove.el],
    submit: t.jobs.cancel,
    submitState: () => ({ disabled: false, label: remove.box.checked ? t.jobs.cancelDelete(job.name) : t.jobs.cancel }),
    danger: true,
    narrow: true,
    dismiss: t.jobs.keep,
    onSubmit: () => {
      const also = remove.box.checked;
      void cancelNow(job.name).then((ok) => {
        if (ok && also) {
          void act(["vm:" + job.name], () => backend().DeleteVM(job.name, true));
        }
      });
    },
  });
}

// cancelRunning asks before it cancels a create that runs.
export function cancelRunning(name: string): void {
  dialog({
    title: t.jobs.cancelTitle(mono(name)),
    content: [h("p", null, t.jobs.cancelRunning), h("p", null, t.jobs.madeStays)],
    submit: t.jobs.cancel,
    danger: true,
    narrow: true,
    dismiss: t.jobs.keepCreating,
    onSubmit: () => void cancelNow(name),
  });
}
tasks.createJobs.cancel = cancelRunning;

function card(job: CreateJob, place: string): HTMLElement {
  const name = job.name;
  const working = busy.has("vm:" + name) || busy.has("job:" + name);
  const at = stoppedAt(job);
  const failed = job.status === "failed";
  const k = (a: string): string => place + ":job:" + name + ":" + a;
  return h(
    "article",
    { class: "job", "data-state": job.status },
    h(
      "div",
      { class: "job-head" },
      h("span", { class: "job-icon", "aria-hidden": "true" }, icon(failed ? "alert" : "warning")),
      h(
        "div",
        { class: "job-words" },
        h("h3", { class: "job-title" }, ...(failed ? t.jobs.failed(h("span", { lang: "en" }, name)) : t.jobs.interrupted(h("span", { lang: "en" }, name)))),
        h("p", { class: "job-sub" }, summary(job), " · ", t.jobs.updated, when(job.updated_at)),
      ),
    ),
    h(
      "ol",
      { class: "job-steps", "aria-label": t.jobs.stepsOf(name) },
      ...steps(job).map((id) => {
        const done = job.completed_steps.includes(id);
        const here = !done && id === at;
        return h(
          "li",
          { class: "job-step", "data-state": done ? "done" : here ? (failed ? "failed" : "stopped") : "pending" },
          here && !failed ? h("span", { class: "step-mark", "aria-hidden": "true" }, icon("minus")) : tasks.stepMark(done ? "done" : here ? "failed" : "pending"),
          h("span", null, t.jobs.steps[id] ?? id),
          here && !failed && h("span", { class: "sr-only" }, " " + t.jobs.stoppedHere),
        );
      }),
    ),
    // the daemon's words on an interruption say no more than the hint
    failed && job.error !== "" && h("p", { class: "job-error", lang: "en" }, job.error),
    h("p", { class: "hint" }, failed ? t.jobs.failedText : t.jobs.interruptedText),
    h(
      "div",
      { class: "row-gap" },
      button(t.jobs.resume, () => resume(name), { kind: "primary", size: "sm", icon: "play", disabled: working, label: t.jobs.resumeOf(name), key: k("resume") }),
      button(t.jobs.cancel, () => cancel(job), { kind: "ghost", size: "sm", disabled: working, label: t.jobs.cancelOf(name), key: k("cancel") }),
    ),
  );
}

// Each place shows the creates that stopped, with what they can do. A
// failed create's task in the drawer offers to resume while one is kept.
let kept = "";
function draw(): void {
  const stopped = (data.createJobs ?? []).filter((j) => j.status !== "running");
  const names = stopped.map((j) => j.name).join(" ");
  if (names !== kept) {
    kept = names;
    tasks.offersChanged();
  }
  const shows = [language(), stopped, stopped.map((j) => busy.has("vm:" + j.name) || busy.has("job:" + j.name))];
  for (const [slot, place, head, style] of [
    [jobsSlot, "vms", "h2", "jobs-title"],
    [tasks.jobsSlot, "drawer", "h3", "drawer-group"],
  ] as const) {
    redraw(slot, shows, () => (stopped.length === 0 ? [] : [h(head, { class: style }, t.jobs.title), ...stopped.map((j) => card(j, place))]));
    slot.hidden = stopped.length === 0;
  }
}

// asked are the running creates the app asked to follow. The backend
// follows them by itself too, as it starts and as the daemon tells of a
// change, and joins a second ask to the first.
const asked = new Set<string>();
function follow(): void {
  for (const job of data.createJobs ?? []) {
    if (job.status === "running" && !asked.has(job.name) && !tasks.live("Create " + job.name)) {
      asked.add(job.name);
      void act([], () => backend().WatchCreateVM(job.name), true).finally(() => asked.delete(job.name));
    }
  }
}

onChange(() => {
  draw();
  follow();
});
onLanguage(draw);
