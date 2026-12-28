package main

import (
	"bytes"
	"debug/pe"
	"encoding/xml"
	"os"
	"testing"
)

func TestWindowsManifest(t *testing.T) {
	manifest, err := os.ReadFile("clara-code.exe.manifest")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		XMLName xml.Name `xml:"urn:schemas-microsoft-com:asm.v1 assembly"`
		Policy  struct {
			XMLName xml.Name
			Value   string `xml:",chardata"`
		} `xml:"application>windowsSettings>consoleAllocationPolicy"`
	}
	if err := xml.Unmarshal(manifest, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Policy.XMLName.Space != "http://schemas.microsoft.com/SMI/2024/WindowsSettings" || doc.Policy.Value != "detached" {
		t.Fatalf("unexpected console policy: %+v", doc.Policy)
	}

	lf := func(data []byte) []byte { return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")) }
	for arch, machine := range map[string]uint16{"amd64": pe.IMAGE_FILE_MACHINE_AMD64, "arm64": pe.IMAGE_FILE_MACHINE_ARM64} {
		name := "rsrc_windows_" + arch + ".syso"
		obj, err := pe.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer obj.Close()
		section := obj.Section(".rsrc")
		if obj.Machine != machine || section == nil {
			t.Fatalf("invalid Windows resources in %s", name)
		}
		data, err := section.Data()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(lf(data), lf(manifest)) {
			t.Fatalf("%s is stale, run go generate ./cmd/clara-code", name)
		}
	}
}
