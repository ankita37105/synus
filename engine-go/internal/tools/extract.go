package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	maxUnzipped = 30 << 20
	maxPDFPages = 200
)

// ExtractText returns the readable text of a stored file by its name, mime
// type and content. Zip-based formats (docx, pptx, xlsx, odt/ods/odp, epub,
// zip listings) and PDFs are parsed in the sandboxed worker; text-like files
// (plain text, JSON, YAML, XML, TOML, INI, logs, source code) are returned
// as they are, capped; html, rtf and eml are converted to text. Images are
// not readable as text: ErrIsImage is returned so the caller can route the
// file to a vision model.
func ExtractText(ctx context.Context, name, mime string, data []byte) (string, error) {
	ext := fileExt(name)
	mt := strings.ToLower(mime)
	switch {
	case ext == ".docx" || strings.Contains(mt, "wordprocessingml"):
		return extractZipKind(ctx, kindDOCX, data, "docx")
	case ext == ".pptx" || strings.Contains(mt, "presentationml.presentation"):
		return extractZipKind(ctx, kindPPTX, data, "pptx")
	case ext == ".xlsx" || strings.Contains(mt, "spreadsheetml"):
		return extractXLSX(ctx, data)
	case ext == ".odt" || ext == ".ods" || ext == ".odp" || strings.Contains(mt, "opendocument"):
		return extractZipKind(ctx, kindODF, data, "OpenDocument")
	case ext == ".epub" || strings.Contains(mt, "epub"):
		return extractZipKind(ctx, kindEPUB, data, "epub")
	case ext == ".pdf" || mt == "application/pdf":
		return ExtractPDF(ctx, data)
	case ext == ".zip" || mt == "application/zip" || mt == "application/x-zip-compressed":
		return extractZipKind(ctx, kindZIP, data, "zip")
	case ext == ".rtf" || strings.Contains(mt, "rtf") || bytes.HasPrefix(data, []byte(`{\rtf`)):
		return RTFToText(data), nil
	case ext == ".eml" || mt == "message/rfc822":
		return EMLToText(data)
	case ext == ".html" || ext == ".htm" || ext == ".xhtml" || strings.HasPrefix(mt, "text/html") || strings.Contains(mt, "xhtml"):
		if len(data) > maxParseInput {
			data = data[:maxParseInput]
		}
		return HTMLToText(bytes.NewReader(data)), nil
	case isImage(ext, mt, data):
		return "", ErrIsImage
	case textMime(mt) || textExts[ext] || looksLikeText(data):
		if len(data) == 0 {
			return "", nil
		}
		return textContent(data), nil
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return extractZipKind(ctx, kindZIP, data, "zip")
	}
	return "", fmt.Errorf("cannot read %q: unsupported file type (supported: %s)", name, ReadableFormats)
}

// ReadableFormats lists what read_file understands.
const ReadableFormats = "txt, md, csv, json, yaml, toml, ini, xml, log, source code, html, rtf, eml, docx, xlsx, pptx, odt, ods, odp, epub, pdf, zip (listing)"

// ExtractDOCX pulls the paragraphs out of word/document.xml.
func ExtractDOCX(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("not a valid docx file")
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", errors.New("could not open the document")
		}
		defer rc.Close()
		return docxText(io.LimitReader(rc, maxUnzipped)), nil
	}
	return "", errors.New("not a valid docx file (no document.xml)")
}

func docxText(r io.Reader) string {
	dec := xml.NewDecoder(r)
	var sb strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				sb.WriteByte('\t')
			case "br", "cr":
				sb.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				sb.WriteByte('\n')
			case "tc":
				sb.WriteString(" | ")
			}
		case xml.CharData:
			if inText {
				sb.Write(t)
			}
		}
	}
	return strings.TrimSpace(sb.String())
}

// ExtractPDF returns the text of a PDF (text-based PDFs only). The PDF is
// parsed in a sandboxed worker process (see sandbox.go): a hostile file can
// at worst get the worker killed, never crash or exhaust the hub.
func ExtractPDF(ctx context.Context, data []byte) (string, error) {
	txt, err := runExtract(ctx, kindPDF, data)
	return txt, friendlyExtractErr(err, "not a readable PDF", "could not read the PDF")
}

// extractXLSX returns the sheets of a workbook as tab-separated text, parsed
// in the sandboxed worker with small unzip limits.
func extractXLSX(ctx context.Context, data []byte) (string, error) {
	if err := checkZip(data, xlsxUnzipLimit, xlsxMaxEntries); err != nil {
		return "", errors.New("not a valid xlsx file (or it is too large when unpacked)")
	}
	txt, err := runExtract(ctx, kindXLSX, data)
	return txt, friendlyExtractErr(err, "not a valid xlsx file", "could not read the xlsx file")
}

func friendlyExtractErr(err error, unreadable, failed string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, errExtractUnreadable):
		return errors.New(unreadable)
	case errors.Is(err, errExtractTimeout), errors.Is(err, errExtractLimit), errors.Is(err, errExtractUnavailable):
		return fmt.Errorf("%s: %w", failed, err)
	case errors.Is(err, errExtractFailed):
		return errors.New(failed)
	}
	return err // e.g. the input size limit message
}

// checkZip refuses archives whose declared unpacked size or entry count is
// over the limits (archive/zip enforces that entries do not inflate past
// their declared size).
func checkZip(data []byte, maxTotal uint64, maxEntries int) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	if len(zr.File) > maxEntries {
		return errors.New("too many zip entries")
	}
	var total uint64
	for _, f := range zr.File {
		total += f.UncompressedSize64
		if f.UncompressedSize64 > maxTotal || total > maxTotal {
			return errors.New("zip unpacks too large")
		}
	}
	return nil
}
