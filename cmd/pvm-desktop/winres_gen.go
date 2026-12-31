//go:build ignore

package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf16"
)

const (
	stringBundleID = "#7"
	stringSlot     = 102 % 16 // (102/16)+1 = 7, slot 6
)

// Omit LANG_NEUTRAL (0000): Win32 matches 0000 before 0804 (zh-CN), which
// made SHLoadIndirectString return English on Simplified Chinese Windows.
var localizedVerbs = map[string]string{
	"0409": "Create or Open PVM Workspace",
	"0804": "新建或打开 PVM 工作区",
	"1004": "新建或打开 PVM 工作区",
	"0404": "新增或開啟 PVM 工作區",
	"0C04": "新增或開啟 PVM 工作區",
	"1404": "新增或開啟 PVM 工作區",
}

func main() {
	inPath := flag.String("in", "", "path to input winres.json")
	outDir := flag.String("out", "", "output directory for generated resources")
	flag.Parse()

	if *inPath == "" || *outDir == "" {
		fmt.Fprintln(os.Stderr, "usage: winres_gen.go -in <winres.json> -out <dir>")
		os.Exit(2)
	}

	raw, err := os.ReadFile(*inPath)
	if err != nil {
		fatal(err)
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		fatal(fmt.Errorf("parse %s: %w", *inPath, err))
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fatal(err)
	}

	inDir := filepath.Dir(*inPath)
	for _, name := range []string{"appicon.ico", "pvm-desktop.exe.manifest"} {
		data, err := os.ReadFile(filepath.Join(inDir, name))
		if err != nil {
			fatal(err)
		}
		if err := os.WriteFile(filepath.Join(*outDir, name), data, 0o644); err != nil {
			fatal(err)
		}
	}

	bundle := make(map[string]string, len(localizedVerbs))
	for lcid, text := range localizedVerbs {
		filename := fmt.Sprintf("str7_%s.bin", lcid)
		if err := os.WriteFile(filepath.Join(*outDir, filename), encodeStringBundle(stringSlot, text), 0o644); err != nil {
			fatal(err)
		}
		bundle[lcid] = filename
	}

	spec["RT_STRING"] = map[string]any{
		stringBundleID: bundle,
	}

	outJSON, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		fatal(err)
	}
	outJSON = append(outJSON, '\n')
	if err := os.WriteFile(filepath.Join(*outDir, "winres.json"), outJSON, 0o644); err != nil {
		fatal(err)
	}
}

func encodeStringBundle(slot int, text string) []byte {
	var buf []byte
	for i := 0; i < 16; i++ {
		if i != slot {
			buf = binary.LittleEndian.AppendUint16(buf, 0)
			continue
		}
		units := utf16.Encode([]rune(text))
		buf = binary.LittleEndian.AppendUint16(buf, uint16(len(units)))
		for _, u := range units {
			buf = binary.LittleEndian.AppendUint16(buf, u)
		}
	}
	return buf
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "winres_gen: %v\n", err)
	os.Exit(1)
}
