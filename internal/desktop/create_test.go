package desktop

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/progress"
)

func TestCreateJobsReadsPersistedCheckpointsWhenDaemonStopped(t *testing.T) {
	f := newFixture(t)
	f.daemon.healthy = false

	if err := os.MkdirAll(f.app.p.CreateJobsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"name":"dev9","job_id":"stale","status":"running","current_step":"image","completed_steps":[],"vm_created":false,"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20}}`
	if err := os.WriteFile(filepath.Join(f.app.p.CreateJobsDir(), "dev9.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	jobs, err := f.app.CreateJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Name != "dev9" || jobs[0].Status != "interrupted" {
		t.Fatalf("CreateJobs = %+v, want dev9 interrupted", jobs)
	}
}

func TestCreateWatcherDoesNotBlockCloseAndReattaches(t *testing.T) {
	f := newFixture(t)
	f.daemon.jobEvents = map[string][]progress.Event{}
	f.daemon.set("/v1/create-jobs", `[{"name":"dev9","job_id":"job-9","status":"running","current_step":"image","completed_steps":[],"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20}}]`)
	f.daemon.set("/v1/create-jobs/dev9", `{"name":"dev9","job_id":"job-9","status":"running","current_step":"image","completed_steps":[],"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20}}`)
	f.daemon.jobEvents["job-9"] = []progress.Event{
		{Type: progress.EventProgress, Op: "create", Target: "dev9", StepID: "image", Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateRunning},
			{ID: "disk", Label: "Disk", State: progress.StatePending},
		}},
		{Type: progress.EventResult, Op: "create", Target: "dev9", Status: "completed", Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateDone},
			{ID: "disk", Label: "Disk", State: progress.StateDone},
		}},
	}

	// Detached create watchers must never appear in RunningTasks (window close must not prompt).
	tk, err := f.app.WatchCreateVM("dev9")
	if err != nil || !tk.OK || !tk.Done || !tk.VMCreated {
		t.Fatalf("WatchCreateVM = %+v, err=%v", tk, err)
	}
	if running := RunningTasks(f.app); len(running) != 0 {
		t.Fatalf("RunningTasks = %v, want empty", running)
	}

	// Simulate reopening PVM Desktop: autoAttachCreateJobs streams the active daemon job.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	f.app.autoAttachCreateJobs(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := len(f.events)
		f.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	eventCount := len(f.events)
	f.mu.Unlock()
	if eventCount < 2 {
		t.Fatalf("expected autoAttachCreateJobs to emit task events, got %d", eventCount)
	}
}

func TestResumeAndCancelCreateVMCommands(t *testing.T) {
	f := newFixture(t)
	f.daemon.jobEvents = map[string][]progress.Event{}
	f.daemon.set("/v1/create-jobs/dev9", `{"name":"dev9","status":"interrupted","current_step":"route","completed_steps":["image","disk"],"vm_created":true,"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20,"exit":"my-exit"}}`)
	f.runner.during = func(c command, line func(string)) {
		if slices.Equal(c.argv, []string{"create", "--resume", "dev9", "--detach"}) {
			line(`{"type":"result","op":"create","target":"dev9","job_id":"job-resumed","status":"accepted"}`)
		}
	}
	f.daemon.jobEvents["job-resumed"] = []progress.Event{
		{Type: progress.EventResult, Op: "create", Target: "dev9", Status: "completed"},
	}

	tk, err := f.app.ResumeCreateVM("dev9")
	if err != nil || !tk.OK {
		t.Fatalf("ResumeCreateVM = %+v, err=%v", tk, err)
	}
	ctk, err := f.app.CancelCreateVM("dev9", false)
	if err != nil || !ctk.OK {
		t.Fatalf("CancelCreateVM(false) = %+v, err=%v", ctk, err)
	}
	dtk, err := f.app.CancelCreateVM("dev9", true)
	if err != nil || !dtk.OK {
		t.Fatalf("CancelCreateVM(true) = %+v, err=%v", dtk, err)
	}
	want := []string{"create --resume dev9 --detach", "create --cancel dev9", "create --cancel dev9 --delete"}
	if got := f.runner.argvs(); !slices.Equal(got, want) {
		t.Fatalf("ran %q, want %q", got, want)
	}
}

func TestStopTaskCancelsWatchedCreateJob(t *testing.T) {
	f := newFixture(t)
	f.app.runningMu.Lock()
	f.app.createTaskVM[77] = "dev9"
	f.app.runningMu.Unlock()

	if err := f.app.StopTask(77); err != nil {
		t.Fatalf("StopTask(77): %v", err)
	}
	if got, want := f.runner.argvs(), []string{"create --cancel dev9"}; !slices.Equal(got, want) {
		t.Fatalf("StopTask ran %q, want %q", got, want)
	}
}
