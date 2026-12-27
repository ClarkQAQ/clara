package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func imagePNG(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 9, 7))); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

// Insert a private ancillary chunk before IEND so exact byte boundaries use valid PNGs.
func sizedPNG(png []byte, size int) []byte {
	if size == len(png) {
		return png
	}
	data := make([]byte, size)
	start := copy(data, png[:len(png)-12])
	chunk := data[start : size-12]
	binary.BigEndian.PutUint32(chunk, uint32(len(chunk)-12))
	copy(chunk[4:], "npAd")
	binary.BigEndian.PutUint32(chunk[len(chunk)-4:], crc32.ChecksumIEEE(chunk[4:len(chunk)-4]))
	copy(data[size-12:], png[len(png)-12:])
	return data
}

func TestACPImageReachesModelEndpoint(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if !strings.Contains(fmt.Sprint(body), "data:image/png;base64,") {
			t.Error("ACP image missing on model wire")
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"id":"image","choices":[{"index":0,"delta":{"content":"Image verified."},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	const maxSource = 13 << 20
	cmd := exec.CommandContext(ctx, os.Args[0], "acp", "-c", fmt.Sprintf("images.max_source_bytes=%d", maxSource))
	cmd.Env = append(os.Environ(), childEnv+"=1", "CLARA_CODE_HOME="+t.TempDir(), "CLARA_CODE_ENDPOINT="+server.URL+"/v1", "CLARA_CODE_PROTOCOL=completions", "CLARA_CODE_MODEL=vision", "CLARA_CODE_API_KEY=fixture")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { input.Close(); cancel(); cmd.Wait() }()
	scanner := bufio.NewScanner(output)
	rpc := func(id int, method string, params any, wantError string) map[string]any {
		t.Helper()
		if err := json.NewEncoder(input).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
		for scanner.Scan() {
			var response map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response["id"] == float64(id) {
				if wantError != "" {
					failure, ok := response["error"].(map[string]any)
					if !ok || failure["code"] != float64(-32602) || !strings.Contains(fmt.Sprint(failure), wantError) {
						t.Fatalf("request %d: expected invalid params containing %q, got %v", id, wantError, failure)
					}
					return nil
				}
				if response["error"] != nil {
					t.Fatal(response["error"])
				}
				result, _ := response["result"].(map[string]any)
				return result
			}
		}
		t.Fatal("ACP response missing", scanner.Err())
		return nil
	}
	rpc(1, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}, "")
	result := rpc(2, "session/new", map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}}, "")
	png := imagePNG(t)
	for i, tc := range []struct {
		sizes     []int
		wantError string
	}{
		{[]int{len(png)}, ""},
		{[]int{8 << 20}, ""},
		{[]int{4 << 20, 4 << 20}, ""},
		{[]int{maxSource}, ""},
		{[]int{maxSource + 1}, "image is larger"},
		{[]int{8 << 20, -1}, "base64"},
		{[]int{len(png)}, ""},
	} {
		var blocks []any
		for _, size := range tc.sizes {
			raw := "!"
			if size > 0 {
				raw = base64.StdEncoding.EncodeToString(sizedPNG(png, size))
			}
			blocks = append(blocks, map[string]any{"type": "image", "mimeType": "image/png", "data": raw})
		}
		before := calls.Load()
		rpc(i+3, "session/prompt", map[string]any{"sessionId": result["sessionId"], "prompt": blocks}, tc.wantError)
		if got := calls.Load() - before; tc.wantError == "" && got != 1 || tc.wantError != "" && got != 0 {
			t.Fatalf("request %d: %d model calls", i+3, got)
		}
	}
}
