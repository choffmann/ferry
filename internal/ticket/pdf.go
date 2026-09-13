package ticket

import (
	"bytes"
	"fmt"
	"strings"
	"time"
)

// A4 at 72 units per inch, which is what a PDF counts in.
const (
	pageWidth   = 595
	pageHeight  = 842
	leftMargin  = 56
	topBaseline = 780
	fontSize    = 10
	lineHeight  = 14
)

// PDF sets an already rendered boarding pass on a single page. Courier is one
// of the fourteen standard fonts, so no font file has to be embedded and the
// file stays a few kilobytes.
func PDF(text string, createdAt time.Time) []byte {
	content := contentStream(text)
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] "+
			"/Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>", pageWidth, pageHeight),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		fmt.Sprintf("<< /Producer (ferry) /CreationDate (D:%s) >>",
			createdAt.UTC().Format("20060102150405Z")),
	}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, body := range objects {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}

	// A reader seeks to startxref, reads the table and jumps to each object
	// from there. Every offset counts from the first byte of the file.
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(objects)+1)
	buf.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		len(objects)+1, len(objects), xref)
	return buf.Bytes()
}

func contentStream(text string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "BT\n/F1 %d Tf\n%d TL\n%d %d Td\n", fontSize, lineHeight, leftMargin, topBaseline)
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		fmt.Fprintf(&b, "(%s) Tj T*\n", escape(line))
	}
	b.WriteString("ET")
	return b.String()
}

func escape(line string) string {
	var b strings.Builder
	for _, r := range line {
		switch r {
		case '\\', '(', ')':
			b.WriteByte('\\')
			b.WriteByte(byte(r))
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(winAnsi(r))
		}
	}
	return b.String()
}

// Above 0x9F the WinAnsi encoding agrees with Latin-1, which covers everything
// the timetable holds. A rune outside it would need a different font
// encoding, so it becomes a question mark instead of a wrong glyph.
func winAnsi(r rune) byte {
	if r >= 0xA0 && r < 0x100 || r < 0x80 {
		return byte(r)
	}
	return '?'
}
