//go:build desktop

package main

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func decodeStringBundleSlot(t *testing.T, data []byte, targetSlot int) string {
	t.Helper()
	off := 0
	for i := 0; i < 16; i++ {
		if off+2 > len(data) {
			t.Fatalf("bundle truncated at slot %d (offset %d, len %d)", i, off, len(data))
		}
		n := int(binary.LittleEndian.Uint16(data[off : off+2]))
		off += 2
		if off+n*2 > len(data) {
			t.Fatalf("bundle string truncated at slot %d (len %d, offset %d, total %d)", i, n, off, len(data))
		}
		if i == targetSlot {
			units := make([]uint16, n)
			for j := 0; j < n; j++ {
				units[j] = binary.LittleEndian.Uint16(data[off+j*2 : off+j*2+2])
			}
			return string(utf16.Decode(units))
		}
		off += n * 2
	}
	t.Fatalf("slot %d not found", targetSlot)
	return ""
}

func TestWinresGen(t *testing.T) {
	outDir := t.TempDir()
	cmd := exec.Command("go", "run", "winres_gen.go", "-in", "winres.json", "-out", outDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("winres_gen.go failed: %v\n%s", err, out)
	}

	raw, err := os.ReadFile(filepath.Join(outDir, "winres.json"))
	if err != nil {
		t.Fatalf("read generated winres.json: %v", err)
	}
	var spec struct {
		RTString map[string]map[string]string `json:"RT_STRING"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("unmarshal generated winres.json: %v", err)
	}
	bundle := spec.RTString["#7"]
	if bundle == nil {
		t.Fatalf("missing RT_STRING.#7 in generated winres.json")
	}

	// LANG_NEUTRAL (0000) would shadow 0804 (zh-CN) in Win32 resource lookup.
	if _, exists := bundle["0000"]; exists {
		t.Errorf("RT_STRING.#7 must not contain LANG_NEUTRAL 0000")
	}

	wantFiles := map[string]string{
		"0404": "str7_0404.bin",
		"0409": "str7_0409.bin",
		"0804": "str7_0804.bin",
		"0C04": "str7_0C04.bin",
		"1004": "str7_1004.bin",
		"1404": "str7_1404.bin",
	}
	for lcid, wantFile := range wantFiles {
		if got := bundle[lcid]; got != wantFile {
			t.Errorf("RT_STRING.#7[%s] = %q, want %q", lcid, got, wantFile)
		}
	}

	wantTexts := map[string]string{
		"str7_0409.bin": "Create or Open PVM Workspace",
		"str7_0804.bin": "新建或打开 PVM 工作区",
		"str7_1004.bin": "新建或打开 PVM 工作区",
		"str7_0404.bin": "新增或開啟 PVM 工作區",
		"str7_0C04.bin": "新增或開啟 PVM 工作區",
		"str7_1404.bin": "新增或開啟 PVM 工作區",
	}
	for file, want := range wantTexts {
		data, err := os.ReadFile(filepath.Join(outDir, file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if got := decodeStringBundleSlot(t, data, 102%16); got != want {
			t.Errorf("%s slot %d = %q, want %q", file, 102%16, got, want)
		}
	}
}
