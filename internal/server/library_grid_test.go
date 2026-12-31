package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"testing"

	"clara/internal/config"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
)

func TestLibraryGridPreviewHTTP(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 2 << 20}, db)
		s := f.app.Blobs
		t.Cleanup(s.Close)
		require := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		const grid = "/api/library/grid-previews"
		const thumb = "/api/library/thumbnail?id="
		f.request(t, "", http.MethodPost, grid, []byte("{}"), 401)
		f.request(t, "one", http.MethodPost, grid, []byte("invalid"), 400)
		f.request(t, "one", http.MethodGet, thumb+"gone", nil, 404)
		snapshots := map[string]string{}
		var original [][]byte
		for i := range 3 {
			var buf bytes.Buffer
			img := image.NewNRGBA(image.Rect(0, 0, 75, 150))
			img.Set(0, 0, color.NRGBA{R: uint8(100 + i), A: 255})
			require(png.Encode(&buf, img))
			body := append(buf.Bytes(), make([]byte, (1<<20)-1+i-buf.Len())...)
			require(s.Write(ctx, "one", "/pic.png", body, 0644, false, false))
			row, err := s.Stat(ctx, "one", "/pic.png")
			require(err)
			res := f.request(t, "one", http.MethodGet, thumb+row.ID, nil, 200)
			if res.Header().Get("Content-Type") != "image/png" || res.Body.Len() >= len(body) {
				t.Fatal("expected small PNG preview")
			}
			original = append(original, res.Body.Bytes())
			f.request(t, "two", http.MethodGet, thumb+row.ID, nil, 404)
			if i < 2 {
				require(s.Remove(ctx, "one", "/pic.png", false))
				items, err := s.ListTrash(ctx, "one", "", 10)
				require(err)
				snapshots[items[0].ID] = row.ID
			}
		}
		items, err := s.ListTrash(ctx, "one", "", 10)
		require(err)
		if len(items) != 2 || len(snapshots) != 2 {
			t.Fatal(items)
		}
		request, err := json.Marshal(map[string][]string{"trashIds": {items[0].ID, items[1].ID}})
		require(err)
		var result map[string]blob.GridPreview
		require(json.Unmarshal(f.request(t, "one", http.MethodPost, grid, request, 200).Body.Bytes(), &result))
		if len(result) != 2 {
			t.Fatal(result)
		}
		for i, item := range items {
			file := result[item.ID]
			if file.ID != snapshots[item.ID] || file.ImageRevision == "" || file.BlurHash == "" || file.ImageWidth != 75 || file.ImageHeight != 150 {
				t.Fatal(file)
			}
			url := thumb + file.ID + "&trashId=" + item.ID
			res := f.request(t, "one", http.MethodGet, url, nil, 200)
			if !bytes.Equal(res.Body.Bytes(), original[1-i]) || bytes.Equal(res.Body.Bytes(), original[2]) {
				t.Fatal("read the wrong snapshot")
			}
			f.request(t, "two", http.MethodGet, url, nil, 404)
			f.request(t, "one", http.MethodGet, thumb+file.ID+"&trashId="+items[1-i].ID, nil, 404)
			require(s.PurgeTrash(ctx, "one", item.ID))
			f.request(t, "one", http.MethodGet, url, nil, 404)
		}
		require(s.Write(ctx, "one", "/bad.png", []byte("invalid"), 0644, false, false))
		invalid, err := s.Stat(ctx, "one", "/bad.png")
		require(err)
		f.request(t, "one", http.MethodGet, thumb+invalid.ID, nil, 400)
	})
}
