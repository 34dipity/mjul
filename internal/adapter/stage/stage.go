package stage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/P4suta/mjul/internal/core/cache"
)

type Stage struct {
	Dir, Tree, WorkDir, WorkFile string
	Modules                      []string
	session, relative            string
	lock                         *os.File
	files                        snapshot
}

type Worker struct {
	Dir, Tree string
	files     snapshot
}

func Open(dir, goWork, copyRoot, cache string) (*Stage, error) {
	l, err := inspect(dir, goWork, copyRoot)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(cache) {
		return nil, fmt.Errorf("cache directory %q must be absolute", cache)
	}
	key := sha256.Sum256([]byte(l.dir))
	work, err := resolveNewPath(filepath.Join(cache, "mjul", fmt.Sprintf("%x", key[:8])))
	if err != nil {
		return nil, err
	}
	for _, name := range l.inputs {
		if contains(name, work) || contains(work, name) {
			return nil, fmt.Errorf("work directory %q overlaps project input %q", work, name)
		}
	}
	if err := os.MkdirAll(work, 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(work, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := tryLock(lock); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", work, err), lock.Close())
	}
	s := &Stage{Tree: filepath.Join(work, "tree"), WorkDir: work, lock: lock}
	if err := s.prepare(l); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func resolveNewPath(path string) (string, error) {
	if _, err := os.Lstat(path); err == nil {
		return filepath.EvalSymlinks(path)
	} else if !errors.Is(err, os.ErrNotExist) || filepath.Dir(path) == path {
		return "", err
	}
	parent, err := resolveNewPath(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

func (s *Stage) prepare(l layout) error {
	entries, err := os.ReadDir(s.WorkDir)
	if err != nil {
		return err
	}
	var abandoned []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "run-") {
			abandoned = append(abandoned, e.Name())
		}
	}
	if len(abandoned) != 0 {
		s.Tree = filepath.Join(s.WorkDir, "recovered-"+cache.Key(abandoned...)[:16], "tree")
	}
	session, err := os.MkdirTemp(s.WorkDir, "run-")
	if err != nil {
		return err
	}
	s.session = session
	relative, err := filepath.Rel(l.base, l.dir)
	if err != nil {
		return err
	}
	s.relative, s.Dir = relative, filepath.Join(s.Tree, relative)
	s.WorkFile = "off"
	if l.workFile != "" {
		rel, err := filepath.Rel(l.base, l.workFile)
		if err != nil {
			return err
		}
		s.WorkFile = filepath.Join(s.Tree, rel)
	}
	for _, name := range l.modules {
		rel, err := filepath.Rel(l.base, name)
		if err != nil {
			return err
		}
		s.Modules = append(s.Modules, filepath.Join(s.Tree, rel))
	}
	s.files, err = capture(l, filepath.Join(session, "inputs"))
	if err != nil {
		return err
	}
	return s.files.restore(s.Tree)
}

func (s *Stage) Worker(index int) (*Worker, error) {
	if index < 0 {
		return nil, fmt.Errorf("negative worker index %d", index)
	}
	tree := filepath.Join(filepath.Dir(s.Tree), "workers", strconv.Itoa(index))
	w := &Worker{Dir: filepath.Join(tree, s.relative), Tree: tree, files: s.files}
	return w, w.Restore()
}

func (w *Worker) Restore() error {
	return w.files.restore(w.Tree)
}

func (s *Stage) Fingerprint(withTimes bool) string {
	var fields []string
	for _, path := range slices.Sorted(maps.Keys(s.files)) {
		e := s.files[path]
		fields = append(fields, filepath.ToSlash(path), e.mode.String(), string(e.sum[:]))
		if e.mode.Type() == os.ModeSymlink {
			fields = append(fields, e.path)
		}
		if withTimes {
			fields = append(fields, strconv.FormatInt(e.mtime.UnixNano(), 10))
		}
	}
	return cache.Key(fields...)
}

func (s *Stage) Close() error {
	var err error
	if s.session != "" {
		err = removeTree(s.session)
	}
	return errors.Join(err, s.lock.Close())
}
