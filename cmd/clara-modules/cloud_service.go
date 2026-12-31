package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
)

const cloudProto = "cloud/v1/cloud.proto"

var rpcName = regexp.MustCompile(`^rpc\s+(\w+)\s*\(`)

// Buf needs one service declaration. Keep RPC ownership independent of a
// handler-only override and use the same logical descriptor path for all clients.
func (s *selection) cloudService() ([]byte, error) {
	cloud := s.Active["cloud"]
	if cloud == nil {
		return nil, nil
	}
	tmpl := filepath.Join(cloud.Dir, "proto", cloudProto+".tmpl")
	data, err := os.ReadFile(tmpl)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	service, err := template.New(tmpl).Parse(string(data))
	if err != nil {
		return nil, err
	}
	imports := map[string]bool{}
	owners := map[string]string{}
	var methods strings.Builder
	for _, id := range keys(s.Active) {
		file := filepath.Join(s.Active[id].Dir, "proto/cloud/v1/cloud.rpc")
		b, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(string(b)) {
			value := strings.TrimSpace(line)
			if strings.HasPrefix(value, "import ") {
				imports[value] = true
				continue
			}
			if match := rpcName.FindStringSubmatch(value); match != nil {
				name := match[1]
				if other := owners[name]; other != "" {
					return nil, conflict("CloudService."+name, other, file)
				}
				owners[name] = file
			}
			methods.WriteString(line)
		}
		if !bytes.HasSuffix(b, []byte("\n")) {
			methods.WriteByte('\n')
		}
	}
	var out bytes.Buffer
	err = service.Execute(&out, struct{ Imports, Methods string }{
		Imports: strings.Join(keys(imports), "\n") + "\n",
		Methods: strings.TrimLeft(methods.String(), "\n"),
	})
	return out.Bytes(), err
}
