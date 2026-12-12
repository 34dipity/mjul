package stage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

type entry struct {
	mode  fs.FileMode
	mtime time.Time
	path  string
	sum   [sha256.Size]byte
}

type snapshot map[string]entry

func digest(name string) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	f, err := os.Open(name)
	if err != nil {
		return sum, err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	copy(sum[:], h.Sum(nil))
	return sum, errors.Join(err, f.Close())
}

func duplicate(source, destination string) error {
	if cloned, err := cloneFile(source, destination); cloned || err != nil {
		return err
	}
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	dst, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.Join(err, src.Close())
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close(), src.Close())
}

func capture(l layout, seed string) (snapshot, error) {
	if err := os.Mkdir(seed, 0o700); err != nil {
		return nil, err
	}
	files := snapshot{".": {mode: fs.ModeDir | 0o755}}
	for _, input := range l.inputs {
		err := filepath.WalkDir(input, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Name() == ".git" || name == filepath.Join(l.dir, "mjul-report") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(l.base, name)
			if err != nil {
				return err
			}
			if _, ok := files[rel]; ok && rel != "." {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			for p := filepath.Dir(rel); p != "."; p = filepath.Dir(p) {
				if _, ok := files[p]; !ok {
					files[p] = entry{mode: fs.ModeDir | 0o755}
				}
			}
			info, err := os.Lstat(name)
			if err != nil {
				return err
			}
			e := entry{mode: info.Mode(), mtime: info.ModTime()}
			switch {
			case e.mode.IsDir():
			case e.mode.IsRegular():
				e.path = filepath.Join(seed, fmt.Sprintf("%d", len(files)))
				if err := duplicate(name, e.path); err != nil {
					return err
				}
				e.sum, err = digest(e.path)
			case e.mode.Type() == fs.ModeSymlink:
				e.path, err = os.Readlink(name)
				if err != nil {
					return err
				}
				target, err := filepath.EvalSymlinks(name)
				if err != nil {
					return fmt.Errorf("resolve copied link %s: %w", name, err)
				}
				if filepath.IsAbs(e.path) || !contains(l.base, target) || !contains(l.base, filepath.Join(filepath.Dir(name), e.path)) {
					return fmt.Errorf("link %s points outside the copy: %s", name, e.path)
				}
			default:
				return fmt.Errorf("cannot stage %s with mode %s", name, e.mode)
			}
			files[rel] = e
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func removeTree(name string) error {
	err := filepath.WalkDir(name, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(p, 0o700)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return os.RemoveAll(name)
}

func (s snapshot) restore(root string) error {
	info, err := os.Lstat(root)
	if err == nil && !info.IsDir() {
		if err := os.Remove(root); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		e, ok := s[rel]
		if !ok || e.mode.Type() != d.Type() || d.Type() == fs.ModeSymlink {
			if err := removeTree(path); err != nil {
				return err
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return os.Chmod(path, 0o700)
		}
		return nil
	})
	if err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(s))
	var links []string
	for _, rel := range names {
		e, path := s[rel], filepath.Join(root, rel)
		if e.mode.IsDir() {
			if err := os.MkdirAll(path, 0o700); err != nil {
				return err
			}
		} else if e.mode.Type() == fs.ModeSymlink {
			links = append(links, rel)
		} else if err := e.restore(path); err != nil {
			return err
		}
	}
	if len(links) != 0 {
		if err := s.restoreLinks(root, links); err != nil {
			return err
		}
	}
	for _, rel := range slices.Backward(names) {
		e := s[rel]
		if e.mode.IsDir() {
			if err := e.metadata(filepath.Join(root, rel)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s snapshot) restoreLinks(dir string, links []string) (err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	for len(links) != 0 {
		pending := links[:0]
		var missing error
		for _, rel := range links {
			target := s[rel].path
			if _, err := root.Stat(filepath.Dir(rel) + string(filepath.Separator) + target); err != nil {
				pending = append(pending, rel)
				missing = fmt.Errorf("link %s to %s has no target in the copy, use --copy-root to include it: %w", rel, target, err)
				continue
			}
			if err := os.Symlink(target, filepath.Join(dir, rel)); err != nil {
				return err
			}
		}
		if len(pending) == len(links) {
			return missing
		}
		links = pending
	}
	return nil
}

func (e entry) restore(path string) error {
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info != nil {
		if info.Mode().Perm() == e.mode.Perm() && info.ModTime().Equal(e.mtime) {
			sum, err := digest(path)
			if err != nil && !errors.Is(err, os.ErrPermission) {
				return err
			}
			if err == nil && sum == e.sum && independentFile(path, info) {
				return nil
			}
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	if err := duplicate(e.path, path); err != nil {
		return err
	}
	return e.metadata(path)
}

func (e entry) metadata(path string) error {
	if !e.mtime.IsZero() {
		if err := os.Chtimes(path, e.mtime, e.mtime); err != nil {
			return err
		}
	}
	return os.Chmod(path, e.mode.Perm())
}
