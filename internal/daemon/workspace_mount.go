package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/stream"
	"github.com/huangzheng2016/pvm/internal/vm"
	"github.com/huangzheng2016/pvm/internal/workspace"
	"github.com/huangzheng2016/pvm/internal/workspace/guest"
	"github.com/huangzheng2016/pvm/internal/workspace/p9d"
)

// Workspace mount states reported by /v1/workspaces/{id}/mount.
const (
	mountMounted    = "mounted"
	mountConnecting = "connecting"
	mountError      = "error"
	mountStopped    = "stopped"
	mountAbsent     = "absent"
)

type mountStatus struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	Since string `json:"since,omitempty"`
}

// mountSupervisor keeps one 9p-stream session per daemon-managed
// mount workspace whose VM is up, and restarts it with backoff when it drops.
type mountSupervisor struct {
	list    func() ([]*workspace.Workspace, error)
	vmUp    func(name string) bool
	session func(ctx context.Context, ws *workspace.Workspace, mounted func()) error

	backoffMin, backoffMax time.Duration

	reconcileMu sync.Mutex
	mu          sync.Mutex
	ctx         context.Context
	workers     map[string]*mountWorker
	status      map[string]mountStatus
	held        map[string]bool // stopped by DELETE until the next POST
	wg          sync.WaitGroup
}

type mountWorker struct {
	ws     workspace.Workspace
	cancel context.CancelFunc
	done   chan struct{}
}

// daemonMount reports whether the workspace is served by this supervisor.
func daemonMount(ws *workspace.Workspace) bool {
	return workspace.IsDaemonMount(ws)
}

func sameMount(a, b *workspace.Workspace) bool {
	return a.VM == b.VM && a.HostPath == b.HostPath && a.GuestPath == b.GuestPath && a.ReadOnly == b.ReadOnly
}

// run reconciles every interval until ctx is done, then stops all workers.
func (m *mountSupervisor) run(ctx context.Context, interval time.Duration) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		m.reconcile()
		select {
		case <-ctx.Done():
			m.wg.Wait()
			return
		case <-t.C:
		}
	}
}

func (m *mountSupervisor) reconcile() {
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	list, err := m.list()
	if err != nil {
		// Keep running sessions; a listing error says nothing about them.
		log.Printf("workspace mounts: %v", err)
		return
	}
	want := map[string]*workspace.Workspace{}
	up := map[string]bool{}
	for _, ws := range list {
		if !daemonMount(ws) {
			continue
		}
		want[ws.ID] = ws
		if _, ok := up[ws.VM]; !ok {
			up[ws.VM] = m.vmUp(ws.VM)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.initLocked()
	for id, w := range m.workers {
		if ws := want[id]; ws == nil || m.held[id] || !up[ws.VM] || !sameMount(ws, &w.ws) {
			m.stopLocked(id)
		}
	}
	for id := range m.status {
		if want[id] == nil {
			delete(m.status, id)
			delete(m.held, id)
		}
	}
	running := m.ctx != nil && m.ctx.Err() == nil
	for id, ws := range want {
		if m.workers[id] != nil {
			continue
		}
		if m.held[id] || !up[ws.VM] || !running {
			m.setLocked(id, mountStopped, "")
			continue
		}
		m.startLocked(ws)
	}
}

func (m *mountSupervisor) initLocked() {
	if m.status == nil {
		m.workers, m.status, m.held = map[string]*mountWorker{}, map[string]mountStatus{}, map[string]bool{}
	}
}

func (m *mountSupervisor) setLocked(id, state, msg string) {
	st := m.status[id]
	if st.State != state || st.Since == "" {
		st.Since = time.Now().UTC().Format(time.RFC3339)
	}
	st.State, st.Error = state, msg
	m.status[id] = st
}

// set ignores updates from a worker that has been replaced or stopped.
func (m *mountSupervisor) set(id string, w *mountWorker, state, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[id] == w {
		m.setLocked(id, state, msg)
	}
}

func (m *mountSupervisor) startLocked(ws *workspace.Workspace) {
	ctx, cancel := context.WithCancel(m.ctx)
	w := &mountWorker{ws: *ws, cancel: cancel, done: make(chan struct{})}
	m.workers[ws.ID] = w
	m.setLocked(ws.ID, mountConnecting, "")
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer close(w.done)
		m.work(ctx, w)
	}()
}

// stopLocked cancels the worker and returns a channel closed once it
// has exited, or nil when there was none.
func (m *mountSupervisor) stopLocked(id string) <-chan struct{} {
	w := m.workers[id]
	if w == nil {
		return nil
	}
	delete(m.workers, id)
	w.cancel()
	m.setLocked(id, mountStopped, "")
	return w.done
}

func (m *mountSupervisor) work(ctx context.Context, w *mountWorker) {
	id := w.ws.ID
	backoff := m.backoffMin
	for {
		m.set(id, w, mountConnecting, "")
		mounted := false
		err := m.session(ctx, &w.ws, func() {
			mounted = true
			m.set(id, w, mountMounted, "")
			log.Printf("workspace %s: mounted at %s:%s", id, w.ws.VM, w.ws.GuestPath)
		})
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("9p session ended")
		}
		if mounted {
			backoff = m.backoffMin
		}
		m.set(id, w, mountError, err.Error())
		log.Printf("workspace %s: mount: %v; retrying in %s", id, err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, m.backoffMax)
	}
}

func (m *mountSupervisor) get(id string) mountStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.status[id]; ok {
		return st
	}
	return mountStatus{State: mountAbsent}
}

// start lifts a DELETE hold and reconciles at once.
func (m *mountSupervisor) start(id string) mountStatus {
	m.mu.Lock()
	delete(m.held, id)
	m.mu.Unlock()
	m.reconcile()
	return m.get(id)
}

// stop holds the workspace stopped and waits for its session to exit.
func (m *mountSupervisor) stop(ctx context.Context, id string) error {
	m.reconcileMu.Lock()
	m.mu.Lock()
	m.initLocked()
	m.held[id] = true
	done := m.stopLocked(id)
	m.mu.Unlock()
	m.reconcileMu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("workspace %s: mount session did not stop: %w", id, ctx.Err())
	}
}

// workspaceMounts wires the supervisor to the daemon on first use.
func (s *Server) workspaceMounts() *mountSupervisor {
	s.wsMountOnce.Do(func() {
		s.wsMount = &mountSupervisor{
			list:       workspace.NewStore(s.P).List,
			vmUp:       s.workspaceVMUp,
			session:    s.workspaceMountSession,
			backoffMin: 2 * time.Second,
			backoffMax: time.Minute,
		}
	})
	return s.wsMount
}

// workspaceVMUp reports whether a user VM is running and past boot.
// A running VM with no recorded stages was started by an earlier daemon.
func (s *Server) workspaceVMUp(name string) bool {
	spec, err := s.getSpec(name)
	if err != nil || spec.Role == "gateway" || spec.IdentityReset {
		return false
	}
	if st, err := s.instance(spec).Running(); err != nil || st == nil {
		return false
	}
	return s.vmReady(name) || len(s.stages(name)) == 0
}

// workspaceMountSession runs one 9p-stream session over pvm.stream: the guest
// agent mounts the kernel 9p client on a socketpair (trans=fd,version=9p2000.L),
// and the host daemon serves the host folder through p9d confined by os.Root.
func (s *Server) workspaceMountSession(ctx context.Context, ws *workspace.Workspace, mounted func()) error {
	spec, err := s.getSpec(ws.VM)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(ws.HostPath); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", ws.HostPath)
	}
	if !s.canStreamMap(ctx, spec) {
		return fmt.Errorf("vm %s does not expose %s (restart the VM to enable 9p-stream mounts)", ws.VM, stream.PortName)
	}
	sess, err := s.streamSession(ctx, ws.VM)
	if err != nil {
		return fmt.Errorf("open %s for %s: %w", stream.PortName, ws.VM, err)
	}
	st, err := sess.Open(ctx, "9p")
	if err != nil && strings.Contains(err.Error(), "unknown target") {
		if sess.HasPriorityStreams() {
			return fmt.Errorf("guest agent in %s predates 9p-stream (waiting for active ssh session to finish, or restart %s)", ws.VM, ws.VM)
		}
		if uerr := s.upgradeGuestAgentBinary(ctx, spec); uerr != nil {
			return fmt.Errorf("upgrade guest agent in %s for 9p-stream: %w", ws.VM, uerr)
		}
		sess, err = s.streamSession(ctx, ws.VM)
		if err != nil {
			return fmt.Errorf("reopen %s for %s: %w", stream.PortName, ws.VM, err)
		}
		st, err = sess.Open(ctx, "9p")
	}
	if err != nil {
		return fmt.Errorf("open 9p stream on %s: %w", ws.VM, err)
	}
	st.SetPriority(false)
	defer st.Close()

	uid := uint32(spec.GuestUID)
	if uid == 0 {
		uid = 1000
	}
	req := struct {
		GuestPath string `json:"guest_path"`
		UID       int    `json:"uid"`
		GID       int    `json:"gid"`
		ReadOnly  bool   `json:"read_only"`
		MSize     int    `json:"msize"`
	}{
		GuestPath: ws.GuestPath,
		UID:       int(uid),
		GID:       int(uid),
		ReadOnly:  ws.ReadOnly,
		MSize:     p9d.MaxMSize,
	}
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if _, err := st.Write(line); err != nil {
		return fmt.Errorf("send 9p handshake: %w", err)
	}
	resp, err := readHandshakeLine(st, 4096)
	if err != nil {
		return fmt.Errorf("read 9p handshake: %w", err)
	}
	if resp != "OK" {
		return fmt.Errorf("guest 9p setup failed: %s", resp)
	}

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	mountedCmd, err := guest.MountedCommand(ws.GuestPath)
	if err != nil {
		return err
	}

	var confirmOnce sync.Once
	confirmed := make(chan struct{})
	confirm := func() {
		confirmOnce.Do(func() {
			go func() {
				defer close(confirmed)
				deadline := time.Now().Add(30 * time.Second)
				for cctx.Err() == nil {
					pctx, pcancel := context.WithTimeout(cctx, 10*time.Second)
					out, err := s.guestRunCtx(pctx, spec, mountedCmd)
					if err != nil {
						out, err = s.sshRunCtx(pctx, spec, mountedCmd)
					}
					pcancel()
					if err == nil {
						if ok, perr := guest.ParseMounted([]byte(out)); perr == nil && ok {
							s.migrateWorkspaceTransport(ws)
							mounted()
							return
						}
					}
					if time.Now().After(deadline) {
						return
					}
					select {
					case <-cctx.Done():
					case <-time.After(300 * time.Millisecond):
					}
				}
			}()
		})
	}

	err = p9d.Serve(cctx, st, ws.HostPath, p9d.Options{
		ReadOnly:   ws.ReadOnly,
		UID:        uid,
		GID:        uid,
		OnAttached: confirm,
	})
	cancel()
	confirmOnce.Do(func() { close(confirmed) })
	<-confirmed
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func readHandshakeLine(st *stream.Stream, maxLen int) (string, error) {
	// Read one byte at a time directly from st so no pipelined 9P bytes
	// following '\n' are buffered and discarded.
	var b []byte
	var one [1]byte
	for len(b) < maxLen {
		n, err := st.Read(one[:])
		if n > 0 {
			if one[0] == '\n' {
				return strings.TrimRight(string(b), "\r"), nil
			}
			b = append(b, one[0])
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("handshake response too long")
}

// migrateWorkspaceTransport upgrades legacy "sftp" workspace metadata to
// "9p-stream" once a live 9p session attaches.
func (s *Server) migrateWorkspaceTransport(ws *workspace.Workspace) {
	if ws.Transport == workspace.Transport9pStream {
		return
	}
	store := workspace.NewStore(s.P)
	lk, err := store.Lock(ws.ID)
	if err != nil {
		return
	}
	defer lk.Unlock()
	cur, err := store.Load(ws.ID)
	if err != nil || !workspace.IsDaemonMount(cur) || cur.Transport == workspace.Transport9pStream {
		return
	}
	cur.Transport = workspace.Transport9pStream
	if err := store.Save(cur); err != nil {
		log.Printf("workspace %s: migrate transport to 9p-stream: %v", ws.ID, err)
	}
}

// upgradeGuestAgentBinary hot-upgrades /usr/local/bin/pvm in an already-running
// VM whose agent predates the "9p" stream target.
func (s *Server) upgradeGuestAgentBinary(ctx context.Context, spec *vm.Spec) error {
	bin := s.P.AgentBin()
	if _, err := os.Stat(bin); err != nil {
		return err
	}
	uctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := retryTransientSSH(uctx, func() error { return s.scpToCtx(uctx, spec, bin, "/tmp/pvm-agent.new") }); err != nil {
		return fmt.Errorf("scp: %w", err)
	}
	installCmd := "sudo install -m 0755 /tmp/pvm-agent.new /usr/local/bin/pvm && rm -f /tmp/pvm-agent.new && sudo systemctl restart pvm-agent"
	if err := retryTransientSSH(uctx, func() error {
		_, err := s.sshRunCtx(uctx, spec, installCmd)
		return err
	}); err != nil {
		return fmt.Errorf("restart agent: %w", err)
	}
	s.invalidateAgent(spec.Name)
	s.dropStream(spec.Name)
	return nil
}

func (s *Server) handleWorkspaceMountGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := workspace.ValidID(id); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, s.workspaceMounts().get(id))
}

func (s *Server) handleWorkspaceMountStart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := workspace.ValidID(id); err != nil {
		writeErr(w, 400, err)
		return
	}
	if _, err := workspace.NewStore(s.P).Load(id); errors.Is(err, workspace.ErrNotFound) {
		writeErr(w, 404, err)
		return
	} else if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, s.workspaceMounts().start(id))
}

func (s *Server) handleWorkspaceMountStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := workspace.ValidID(id); err != nil {
		writeErr(w, 400, err)
		return
	}
	m := s.workspaceMounts()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := m.stop(ctx, id); err != nil {
		writeErr(w, 500, err)
		return
	}
	ws, err := workspace.NewStore(s.P).Load(id)
	if errors.Is(err, workspace.ErrNotFound) {
		writeJSON(w, 200, m.get(id))
		return
	} else if err != nil {
		writeErr(w, 500, err)
		return
	}
	if daemonMount(ws) && s.workspaceVMUp(ws.VM) {
		q := shellQuote(ws.GuestPath)
		cmd := fmt.Sprintf("if mountpoint -q %s 2>/dev/null; then sudo -n umount -l %s 2>/dev/null || fusermount3 -u -z %s 2>/dev/null || true; fi", q, q, q)
		spec, err := s.getSpec(ws.VM)
		if err == nil {
			if _, err = s.guestRunCtx(ctx, spec, cmd); err != nil {
				_, err = s.sshRunCtx(ctx, spec, cmd)
			}
		}
		if err != nil {
			writeErr(w, 500, fmt.Errorf("unmount %s in %s: %w", ws.GuestPath, ws.VM, err))
			return
		}
	}
	writeJSON(w, 200, m.get(id))
}
