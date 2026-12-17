package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestValidateCreateAppConfig(t *testing.T) {
	if err := validateCreateAppConfig("both", "on", "on", "out", "host"); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if err := validateCreateAppConfig("", "", "", "", ""); err != nil {
		t.Fatalf("empty config rejected: %v", err)
	}
	for _, tc := range []struct {
		name                                            string
		clipboard, drop, notifications, audio, keyring string
	}{
		{"bad clipboard", "all", "", "", "", ""},
		{"bad drop", "", "yes", "", "", ""},
		{"bad notifications", "", "", "yes", "", ""},
		{"bad audio", "", "", "", "in", ""},
		{"bad keyring", "", "", "", "", "guest"},
	} {
		if err := validateCreateAppConfig(tc.clipboard, tc.drop, tc.notifications, tc.audio, tc.keyring); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestPromptCreateAppSettings(t *testing.T) {
	t.Run("preset recommended", func(t *testing.T) {
		var out bytes.Buffer
		c, d, n, a, k := promptCreateAppSettings(strings.NewReader("1\n"), &out)
		if c != "both" || d != "on" || n != "on" || a != "out" || k != "host" {
			t.Fatalf("got (%q,%q,%q,%q,%q)", c, d, n, a, k)
		}
	})
	t.Run("preset strict default", func(t *testing.T) {
		var out bytes.Buffer
		c, d, n, a, k := promptCreateAppSettings(strings.NewReader("\n"), &out)
		if c != "" || d != "" || n != "" || a != "" || k != "" {
			t.Fatalf("got (%q,%q,%q,%q,%q), want empty defaults", c, d, n, a, k)
		}
	})
	t.Run("custom interactive", func(t *testing.T) {
		var out bytes.Buffer
		c, d, n, a, k := promptCreateAppSettings(strings.NewReader("3\nto-guest\noff\non\nboth\nhost\n"), &out)
		if c != "to-guest" || d != "off" || n != "on" || a != "both" || k != "host" {
			t.Fatalf("got (%q,%q,%q,%q,%q)", c, d, n, a, k)
		}
		if !strings.Contains(out.String(), "Clipboard") || !strings.Contains(out.String(), "Notifications") || !strings.Contains(out.String(), "Keyring") {
			t.Fatalf("expected explanations in output: %s", out.String())
		}
	})
}

func TestFormatCreateRetryCmdIncludesAppConfig(t *testing.T) {
	got := formatCreateRetryCmd("dev1", "ubuntu:26.04", "dev", 2, 4096, 20, false, false, false, "", "", "", "", "private", false, "", false, "both", "on", "on", "out", "host")
	for _, want := range []string{"--clipboard both", "--drop on", "--notifications on", "--audio out", "--keyring host"} {
		if !strings.Contains(got, want) {
			t.Errorf("retry cmd %q missing %q", got, want)
		}
	}
}
