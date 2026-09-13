package ticket

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// The format the database hands out, see migrations/0001_schema.sql. A path is
// built from the id, so it is matched rather than trusted.
var bookingID = regexp.MustCompile(`^bk-[0-9]{6}$`)

// Store is the ticket directory. The worker writes into it, the API reads from
// it, and in a deployment both have to see the same one.
type Store struct{ dir string }

// NewStore opens the ticket directory for reading only. It does not create the
// directory: the API is a read-only consumer of it, and a missing directory
// already turns Open into a plain fs.ErrNotExist.
func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

// NewWritableStore creates the ticket directory if it does not exist yet. Only
// the writer needs to call this: it cannot do its job without a writable
// directory, so failing loudly here is the right behaviour.
func NewWritableStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("ticket directory %s: %w", dir, err)
	}
	return &Store{dir: dir}, nil
}

func (s *Store) Dir() string { return s.dir }

func (s *Store) path(id string) (string, error) {
	if !bookingID.MatchString(id) {
		return "", fmt.Errorf("%q is not a booking id", id)
	}
	return filepath.Join(s.dir, id+".pdf"), nil
}

// Write renames the finished file into place, so a reader never opens a half
// written boarding pass.
func (s *Store) Write(id string, body []byte) error {
	path, err := s.path(id)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(s.dir, id+".*.tmp")
	if err != nil {
		return fmt.Errorf("ticket directory %s: %w", s.dir, err)
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return fmt.Errorf("ticket directory %s: %w", s.dir, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("ticket directory %s: %w", s.dir, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("ticket directory %s: %w", s.dir, err)
	}
	return nil
}

func (s *Store) Open(id string) (io.ReadCloser, error) {
	path, err := s.path(id)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}
