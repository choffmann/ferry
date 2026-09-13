package ticket

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var testIssuedAt = time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)

func TestPDFStartsAndEndsLikeAPDF(t *testing.T) {
	out := PDF("FERRY BOARDING PASS\n", testIssuedAt)
	if !bytes.HasPrefix(out, []byte("%PDF-1.4\n")) {
		t.Errorf("the file does not start with a PDF header: %q", out[:min(16, len(out))])
	}
	if !bytes.HasSuffix(out, []byte("%%EOF\n")) {
		t.Error("the file does not end with an EOF marker")
	}
}

// A reader finds every object through the xref table. An offset that is off by
// one byte is invisible in the text of the file and fatal in a viewer.
func TestEveryXrefEntryPointsAtItsObject(t *testing.T) {
	out := PDF("FERRY BOARDING PASS\nBooking      bk-000042\n", testIssuedAt)

	start := startxref(t, out)
	table := string(out[start:])
	if !strings.HasPrefix(table, "xref\n") {
		t.Fatalf("startxref does not point at the table but at %q", table[:min(16, len(table))])
	}

	entries := regexp.MustCompile(`(?m)^(\d{10}) 00000 n $`).FindAllStringSubmatch(table, -1)
	if len(entries) == 0 {
		t.Fatal("the xref table holds no object entries")
	}
	for i, e := range entries {
		offset, err := strconv.Atoi(e[1])
		if err != nil {
			t.Fatalf("entry %d: %v", i+1, err)
		}
		want := fmt.Sprintf("%d 0 obj", i+1)
		if offset < 0 || offset+len(want) > len(out) {
			t.Fatalf("entry %d points at %d, outside a file of %d bytes", i+1, offset, len(out))
		}
		if got := string(out[offset : offset+len(want)]); got != want {
			t.Errorf("entry %d points at %q, want %q", i+1, got, want)
		}
	}
}

func TestTheStreamLengthMatchesTheStream(t *testing.T) {
	out := string(PDF("FERRY BOARDING PASS\nBooking      bk-000042\n", testIssuedAt))

	declared := regexp.MustCompile(`<< /Length (\d+) >>`).FindStringSubmatch(out)
	if declared == nil {
		t.Fatal("no stream length in the file")
	}
	want, err := strconv.Atoi(declared[1])
	if err != nil {
		t.Fatal(err)
	}

	body := out[strings.Index(out, "stream\n")+len("stream\n") : strings.Index(out, "\nendstream")]
	if len(body) != want {
		t.Errorf("/Length says %d, the stream holds %d bytes", want, len(body))
	}
}

func TestTextIsEscapedForAPDFString(t *testing.T) {
	out := string(PDF(`Route (a) \ b`, testIssuedAt))
	if !strings.Contains(out, `(Route \(a\) \\ b) Tj`) {
		t.Errorf("parentheses and backslash are not escaped:\n%s", out)
	}
}

// A checkout with core.autocrlf set turns the template's line endings into
// CRLF, so a stray \r would otherwise land in every line of the file.
func TestACarriageReturnIsEscaped(t *testing.T) {
	out := string(PDF("Route\rFlensburg", testIssuedAt))
	if !strings.Contains(out, `(Route\rFlensburg) Tj`) {
		t.Errorf("the carriage return is not escaped:\n%s", out)
	}
}

// The timetable carries Sønderborg and Glücksburg. WinAnsi puts both at a
// single byte; a raw UTF-8 sequence would show up as two wrong glyphs.
func TestLatinOneCharactersBecomeASingleByte(t *testing.T) {
	out := PDF("Route Flensburg to Sønderborg über Glücksburg", testIssuedAt)
	for _, want := range []byte{0xF8, 0xFC} {
		if !bytes.Contains(out, []byte{want}) {
			t.Errorf("the byte %#x is missing from the file", want)
		}
	}
	if bytes.Contains(out, []byte("Sønderborg")) {
		t.Error("the name is still UTF-8 encoded in the content stream")
	}
}

func TestTheSameInputGivesTheSameFile(t *testing.T) {
	a := PDF("FERRY BOARDING PASS\n", testIssuedAt)
	b := PDF("FERRY BOARDING PASS\n", testIssuedAt)
	if !bytes.Equal(a, b) {
		t.Error("two calls with the same input produced different files")
	}
}

func startxref(t *testing.T, out []byte) int {
	t.Helper()
	m := regexp.MustCompile(`startxref\n(\d+)\n`).FindSubmatch(out)
	if m == nil {
		t.Fatal("no startxref in the file")
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	return n
}
