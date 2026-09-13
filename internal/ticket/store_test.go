package ticket

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewWritableStoreCreatesTheDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tickets")
	s, err := NewWritableStore(dir)
	if err != nil {
		t.Fatalf("NewWritableStore: %v", err)
	}
	if s.Dir() != dir {
		t.Errorf("Dir() = %q, want %q", s.Dir(), dir)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the directory was not created: %v", err)
	}
}

// NewStore is the reader's constructor: the API has no business creating the
// directory, and a missing one already turns Open into an fs.ErrNotExist.
func TestNewStoreDoesNotCreateTheDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tickets")
	s := NewStore(dir)
	if s.Dir() != dir {
		t.Errorf("Dir() = %q, want %q", s.Dir(), dir)
	}

	_, err := s.Open("bk-000042")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open of a missing pass in a missing directory returned %v, want a not-exist error", err)
	}

	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("NewStore created %s, want it to still be absent", dir)
	}
}

func TestWriteAndOpenRoundTrip(t *testing.T) {
	s := newStore(t)
	if err := s.Write("bk-000042", []byte("%PDF-1.4\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	f, err := s.Open("bk-000042")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer f.Close()
	body, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "%PDF-1.4\n" {
		t.Errorf("read back %q", body)
	}
}

// A booking id becomes a path, so it is checked instead of trusted. The id in
// the request path is what an attacker controls.
func TestAnIdOutsideTheFormatIsRejected(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"../../etc/passwd", "bk-42", "bk-0000421", "", "bk-00004a"} {
		if err := s.Write(id, []byte("x")); err == nil {
			t.Errorf("Write accepted the id %q", id)
		}
		if _, err := s.Open(id); err == nil {
			t.Errorf("Open accepted the id %q", id)
		}
	}
}

func TestOpenReportsAMissingPassAsNotExist(t *testing.T) {
	s := newStore(t)
	_, err := s.Open("bk-000042")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open of a missing pass returned %v, want a not-exist error", err)
	}
}

// The file lands under its final name in one step. A reader that opens it
// while the worker writes must not get half a document.
func TestWriteLeavesNoTemporaryFileBehind(t *testing.T) {
	s := newStore(t)
	if err := s.Write("bk-000042", []byte("%PDF-1.4\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	entries, err := os.ReadDir(s.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("the directory holds %d entries, want 1", len(entries))
	}
	if entries[0].Name() != "bk-000042.pdf" {
		t.Errorf("the file is called %q", entries[0].Name())
	}
}

func TestWriteReportsADirectoryItCannotWriteTo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory regardless")
	}
	dir := filepath.Join(t.TempDir(), "tickets")
	s, err := NewWritableStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	err = s.Write("bk-000042", []byte("%PDF-1.4\n"))
	if err == nil {
		t.Fatal("Write into a read-only directory returned no error")
	}
	if !strings.Contains(err.Error(), dir) {
		t.Errorf("error %q does not name the directory", err)
	}
}

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewWritableStore(filepath.Join(t.TempDir(), "tickets"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}
