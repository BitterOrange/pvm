package cli

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSanitizeNotification(t *testing.T) {
	title, body, ok := sanitizeNotification("dev1", "Firefox", "<b>Download complete</b>\r\n", "File <i>report.pdf</i><br/>saved &amp; ready\x07\x1b[31m")
	if !ok {
		t.Fatal("expected valid notification")
	}
	if title != "[dev1] Firefox: Download complete" {
		t.Fatalf("title = %q", title)
	}
	if body != "File report.pdf\nsaved & ready[31m" {
		t.Fatalf("body = %q", body)
	}

	// Summary already prefixed with app name should not duplicate app name.
	title, _, ok = sanitizeNotification("dev1", "Claude", "Claude finished task", "")
	if !ok || title != "[dev1] Claude finished task" {
		t.Fatalf("dedup title = %q, ok=%v", title, ok)
	}

	// Empty summary falls back to app name when body is non-empty.
	title, body, ok = sanitizeNotification("dev1", "Terminal", "", "build ok")
	if !ok || title != "[dev1] Terminal" || body != "build ok" {
		t.Fatalf("empty summary = (%q, %q, %v)", title, body, ok)
	}

	// Both empty -> dropped.
	if _, _, ok := sanitizeNotification("dev1", "App", " \x00\t ", "\r\n"); ok {
		t.Fatal("expected empty notification to be dropped")
	}

	// Length caps enforced in runes.
	longSummary := strings.Repeat("通", 200)
	longBody := strings.Repeat("知", 400)
	title, body, ok = sanitizeNotification("dev1", "", longSummary, longBody)
	if !ok {
		t.Fatal("expected truncated notification")
	}
	if got := utf8.RuneCountInString(strings.TrimPrefix(title, "[dev1] ")); got != maxNotifyTitleRunes {
		t.Fatalf("summary runes = %d, want %d", got, maxNotifyTitleRunes)
	}
	if got := utf8.RuneCountInString(body); got != maxNotifyBodyRunes {
		t.Fatalf("body runes = %d, want %d", got, maxNotifyBodyRunes)
	}
}

func TestNotifyLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	lim := newNotifyLimiter(now)
	for i := 0; i < 5; i++ {
		if !lim.allow(now) {
			t.Fatalf("burst item %d unexpectedly rejected", i)
		}
	}
	if lim.allow(now) {
		t.Fatal("6th burst item should be rate limited")
	}
	if lim.allow(now.Add(1 * time.Second)) {
		t.Fatal("refill after 1s should still be < 1 token")
	}
	if !lim.allow(now.Add(2 * time.Second)) {
		t.Fatal("expected 1 token after 2s")
	}
}

func TestReadBoundedLine(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("short\n" + strings.Repeat("a", 200) + "\nok\n"))
	line, over, err := readBoundedLine(r, 64)
	if err != nil || over || string(line) != "short" {
		t.Fatalf("line1 = (%q, %v, %v)", line, over, err)
	}
	line, over, err = readBoundedLine(r, 64)
	if err != nil || !over || len(line) != 0 {
		t.Fatalf("line2 = (%q, %v, %v), want over=true", line, over, err)
	}
	line, over, err = readBoundedLine(r, 64)
	if err != nil || over || string(line) != "ok" {
		t.Fatalf("line3 = (%q, %v, %v)", line, over, err)
	}
}

func TestNotifyBridgeActivateAndDedup(t *testing.T) {
	b := newNotifyBridge("dev1", 1234, false)
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()
	b.setStream(pw)

	// Normal notification line decodes properly.
	n, ok := b.handleGuestLine([]byte(`{"id":7,"app":"Claude","summary":"Done","body":"All tests passed"}`))
	if !ok || n.ID != 7 || n.App != "Claude" {
		t.Fatalf("handleGuestLine(notify) = (%+v, %v)", n, ok)
	}

	// Read command written by activate() and respond with activated event.
	done := make(chan struct{})
	go func() {
		defer close(done)
		line, err := bufio.NewReader(pr).ReadBytes('\n')
		if err != nil {
			t.Errorf("read activate cmd: %v", err)
			return
		}
		var cmd struct {
			Type  string `json:"type"`
			ID    uint32 `json:"id"`
			ReqID string `json:"req_id"`
			App   string `json:"app"`
		}
		if err := json.Unmarshal(line, &cmd); err != nil {
			t.Errorf("unmarshal cmd: %v", err)
			return
		}
		if cmd.Type != "activate" || cmd.ID != 7 || cmd.ReqID == "" || cmd.App != "Claude" {
			t.Errorf("unexpected cmd: %+v", cmd)
			return
		}
		evJSON, _ := json.Marshal(map[string]any{
			"event":  "activated",
			"id":     cmd.ID,
			"req_id": cmd.ReqID,
			"xid":    0x1a00003,
			"title":  "Project chat — Claude",
			"app":    "Claude",
		})
		if _, isNotify := b.handleGuestLine(evJSON); isNotify {
			t.Errorf("activated event must not be emitted as a host notification")
		}
	}()

	ev, handled := b.activate(7, "Claude")
	<-done
	if !handled || ev.Title != "Project chat — Claude" || ev.XID != 0x1a00003 {
		t.Fatalf("activate() = (%+v, %v)", ev, handled)
	}

	// Duplicate click on the same ID within dedup window is ignored.
	if _, dupHandled := b.activate(7, "Claude"); dupHandled {
		t.Fatal("expected duplicate click within dedup window to be ignored")
	}

	// Unresponsive stream times out cleanly and still returns fallback handled=true.
	b.setStream(io.Discard)
	ev2, handled2 := b.activate(8, "Firefox")
	if !handled2 || ev2.ID != 8 || ev2.App != "Firefox" {
		t.Fatalf("activate() timeout fallback = (%+v, %v)", ev2, handled2)
	}
}
