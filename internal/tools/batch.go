package tools

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

const maxBatchEdits = 16

type textEdit struct {
	Old *string `json:"old"`
	New *string `json:"new"`
}

func prepareEdits(original []byte, edits []textEdit, creating, batch bool) ([]byte, string, error) {
	if len(edits) == 0 || len(edits) > maxBatchEdits {
		return nil, "", fmt.Errorf("expected 1 to %d edits", maxBatchEdits)
	}
	type span struct {
		start, end int
		old, new   string
	}
	spans := make([]span, 0, len(edits))
	previewBytes := 0
	for i, edit := range edits {
		if edit.Old == nil || edit.New == nil {
			return nil, "", fmt.Errorf("edit %d: old and new are required", i+1)
		}
		old, newText := *edit.Old, *edit.New
		if !utf8.ValidString(newText) {
			return nil, "", errors.New("replacement must be UTF-8")
		}
		if batch {
			previewBytes += len(old) + len(newText)
			if previewBytes > maxOutput {
				return nil, "", errors.New("batch edit text exceeds 64 KiB")
			}
		}
		if creating {
			if old != "" {
				return nil, "", errors.New("file does not exist; use empty old text to create it")
			}
			return []byte(newText), diffLines(old, newText), nil
		}
		if old == "" {
			return nil, "", errors.New("empty old text can only create a new file")
		}
		match := []byte(old)
		start := bytes.Index(original, match)
		if start < 0 || bytes.Contains(original[start+1:], match) {
			return nil, "", fmt.Errorf("edit %d: old text must occur exactly once; file was not changed", i+1)
		}
		spans = append(spans, span{start, start + len(old), old, newText})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var updated bytes.Buffer
	var diff strings.Builder
	last := 0
	for _, s := range spans {
		if s.start < last {
			return nil, "", errors.New("batch has overlapping edits; file was not changed")
		}
		updated.Write(original[last:s.start])
		updated.WriteString(s.new)
		if diff.Len() != 0 {
			diff.WriteByte('\n')
		}
		diff.WriteString(diffLines(s.old, s.new))
		last = s.end
	}
	updated.Write(original[last:])
	return updated.Bytes(), diff.String(), nil
}
