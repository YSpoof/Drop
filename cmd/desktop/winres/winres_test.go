// Package winres_test looks at the resources of the Windows program.
package winres_test

import (
	"bytes"
	"debug/pe"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"

	"drop/internal/build"
)

// program is what make build-desktop builds. The test never runs it.
const program = "../../../bin/Drop-win_x64.exe"

// release is the version that the resources must have.
var release = fmt.Sprintf("2.0.0.%d", build.ClientVersion)

func TestVersionFollowsTheRelease(t *testing.T) {
	source, err := os.ReadFile("winres.json")
	if err != nil {
		t.Fatal(err)
	}
	// Twice in the fixed part and twice in the strings.
	if got := bytes.Count(source, []byte(`"`+release+`"`)); got != 4 {
		t.Errorf("winres.json names version %s %d times, want 4", release, got)
	}
}

func TestProgram(t *testing.T) {
	file, err := os.Open(program)
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("make build-desktop has not built the program")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	exe, err := pe.NewFile(file)
	if err != nil {
		t.Fatal(err)
	}
	header, ok := exe.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Errorf("not a 64-bit program of the GUI subsystem")
	}

	resources, err := winres.LoadFromEXE(file)
	if err != nil {
		t.Fatal(err)
	}
	found := map[winres.Identifier]int{}
	resources.Walk(func(kind, _ winres.Identifier, _ uint16, data []byte) bool {
		found[kind]++
		switch kind {
		case winres.RT_MANIFEST:
			checkManifest(t, string(data))
		case winres.RT_VERSION:
			checkVersion(t, data)
		}
		return true
	})
	// The icon has six sizes.
	for kind, want := range map[winres.Identifier]int{
		winres.RT_GROUP_ICON: 1, winres.RT_ICON: 6, winres.RT_MANIFEST: 1, winres.RT_VERSION: 1,
	} {
		if found[kind] != want {
			t.Errorf("%d resources of type %v, want %d", found[kind], kind, want)
		}
	}
}

func checkManifest(t *testing.T, manifest string) {
	for _, want := range []string{
		`level="asInvoker"`, `>true</longPathAware>`, `>permonitorv2,permonitor</dpiAwareness>`,
		`>UTF-8</activeCodePage>`, `name="Microsoft.Windows.Common-Controls" version="6.0.0.0"`,
	} {
		if !strings.Contains(manifest, want) {
			t.Errorf("manifest lacks %s", want)
		}
	}
}

func checkVersion(t *testing.T, data []byte) {
	info, err := version.FromBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"file_version":"` + release, `"product_version":"` + release, `"ProductName":"Drop"`,
		`"FileDescription":"Drop"`, `"FileVersion":"` + release, `"ProductVersion":"` + release,
	} {
		if !strings.Contains(string(fields), want) {
			t.Errorf("version lacks %s: %s", want, fields)
		}
	}
}
