package blob

import (
	"io/fs"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"clara/pkg/util/frontmatter"
)

// EditorDocument retains the original header byte-for-byte on body-only edits.
type EditorDocument struct {
	Fields    map[string]any
	Markdown  string
	header    string
	delimiter string
}

func ParseEditorDocument(raw string) (EditorDocument, error) {
	doc, fields := frontmatter.Parse(raw, documentFrontmatterLimit)
	if doc.Header == "" || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return EditorDocument{}, fs.ErrInvalid
	}
	return EditorDocument{Fields: fields, Markdown: doc.Body, header: doc.Header, delimiter: doc.Delimiter}, nil
}

func (doc *EditorDocument) Bytes(metadataChanged bool) ([]byte, error) {
	if !utf8.ValidString(doc.Markdown) || strings.ContainsRune(doc.Markdown, 0) {
		return nil, fs.ErrInvalid
	}
	header := doc.header
	if metadataChanged || header == "" {
		delimiter := doc.delimiter
		if delimiter == "" {
			delimiter = "---"
		}
		var err error
		header, err = frontmatter.Encode(delimiter, doc.Fields)
		if err != nil || len(header) > documentFrontmatterLimit {
			return nil, fs.ErrInvalid
		}
	}
	if doc.Markdown != "" && !strings.HasSuffix(header, "\n") {
		header += "\n"
	}
	doc.header = header
	return []byte(header + doc.Markdown), nil
}

// EditorRange translates a whole-file selection into body positions.
func (doc EditorDocument) EditorRange(from, to uint32) (uint32, uint32) {
	var header uint32
	for _, r := range doc.header {
		header += uint32(utf16.RuneLen(r))
	}
	if from < header || to < header {
		return 0, 0
	}
	return from - header, to - header
}
