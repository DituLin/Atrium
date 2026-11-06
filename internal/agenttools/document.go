package agenttools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/DituLin/Atrium/internal/archive"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func readSource(path string) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return nil, ErrDenied
	}
	if before.Size() > maxSourceBytes {
		return nil, ErrLimit
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return nil, ErrDenied
	}
	body, err := io.ReadAll(io.LimitReader(file, maxSourceBytes+1))
	if err != nil {
		return nil, ErrUnavailable
	}
	if len(body) > maxSourceBytes {
		return nil, ErrLimit
	}
	after, err := file.Stat()
	if err != nil || after.Size() != opened.Size() || !after.ModTime().Equal(opened.ModTime()) {
		return nil, ErrDenied
	}
	return body, nil
}
func (t *Tools) document(parent context.Context, input json.RawMessage) (Output, error) {
	var request struct {
		SourceID string `json:"source_id"`
	}
	if err := decode(input, &request); err != nil {
		return Output{}, err
	}
	if !sourceID.MatchString(request.SourceID) {
		return Output{}, ErrInvalid
	}
	path, ok := t.config.Sources[request.SourceID]
	if !ok {
		return Output{}, ErrDenied
	}
	format := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	switch format {
	case "txt", "md", "csv", "docx", "xlsx", "pdf":
	default:
		return Output{}, ErrContent
	}
	body, err := readSource(path)
	if err != nil {
		return Output{}, err
	}
	hash := sha256.Sum256(body)
	digest := hex.EncodeToString(hash[:])
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	var parsed archive.ParseResult
	if format == "pdf" {
		if t.config.NativeParserPath == "" {
			return Output{}, ErrUnavailable
		}
		dir, e := os.MkdirTemp("", "atrium-agent-parse-")
		if e != nil {
			return Output{}, ErrUnavailable
		}
		defer os.RemoveAll(dir)
		private := filepath.Join(dir, "source.pdf")
		if e = os.WriteFile(private, body, 0600); e != nil {
			return Output{}, ErrUnavailable
		}
		file, e := os.Open(private)
		if e != nil {
			return Output{}, ErrUnavailable
		}
		defer file.Close()
		parsed, err = (archive.NativeParser{HelperPath: t.config.NativeParserPath, Timeout: 30 * time.Second}).Parse(ctx, archive.NativeSource{File: file, SHA256: digest})
	} else {
		hint := format
		if hint == "txt" {
			hint = "text/plain"
		}
		if hint == "md" {
			hint = "text/plain"
		}
		limits := archive.DefaultParseLimits()
		limits.SourceBytes = maxSourceBytes
		limits.TextBytes = maxOutputBytes
		limits.Segments = 256
		limits.Cells = 10000
		limits.XMLNodes = 50000
		parsed, err = archive.Parse(ctx, archive.ParseSource{Reader: bytes.NewReader(body), Size: int64(len(body)), SHA256: digest, FormatHint: hint}, limits)
	}
	if err != nil {
		if ctx.Err() != nil {
			return Output{}, ctx.Err()
		}
		return Output{}, ErrUnavailable
	}
	switch parsed.Status {
	case archive.ParseParsed, archive.ParsePartial, archive.ParseEmpty:
	case archive.ParseLimitExceeded:
		return Output{}, ErrLimit
	default:
		return Output{}, ErrContent
	}
	var text strings.Builder
	text.WriteString("# Extracted document: " + request.SourceID + "\n\n")
	text.WriteString(fmt.Sprintf("Extraction status: %s. Coverage complete: %t.\n\n", parsed.Status, parsed.Coverage.Complete))
	for _, warning := range parsed.Warnings {
		text.WriteString("Coverage warning: " + warning.Code + "\n")
	}
	for _, note := range parsed.Coverage.Notes {
		text.WriteString("Coverage note: " + note + "\n")
	}
	reviewCount := 0
	for _, segment := range parsed.Segments {
		if segment.Visual != nil && segment.Visual.RequiresReview {
			reviewCount++
			label := "Visual evidence requires review; unconfirmed text omitted.\n\n"
			if segment.Locator.Page != nil {
				label = fmt.Sprintf("Page %d visual evidence requires review; unconfirmed text omitted.\n\n", segment.Locator.Page.Page)
			}
			text.WriteString(label)
		}
		if text.Len()+len(segment.Text)+2 > maxOutputBytes {
			return Output{}, ErrLimit
		}
		text.WriteString(segment.Text)
		text.WriteString("\n\n")
	}
	data, err := json.Marshal(map[string]any{"source_id": request.SourceID, "sha256": digest, "evidence": parsed})
	if err != nil || len(data) > maxMetadataBytes {
		return Output{}, ErrLimit
	}
	summary := fmt.Sprintf("Extracted %s document (%s; %d evidence segments)", parsed.DetectedFormat, parsed.Status, len(parsed.Segments))
	if reviewCount > 0 {
		summary += fmt.Sprintf("; %d segments require review", reviewCount)
	}
	return Output{Text: text.String(), Summary: summary, Data: data}, nil
}
