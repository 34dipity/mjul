package stage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

type layout struct {
	base, dir, workFile string
	modules, inputs     []string
	overrides           map[module.Version]bool
}

func contains(parent, name string) bool {
	rel, err := filepath.Rel(parent, name)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func ancestorFile(dir, name string) (string, error) {
	for {
		file := filepath.Join(dir, name)
		if _, err := os.Stat(file); err == nil {
			return file, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

func localTarget(base, path string) (string, error) {
	if filepath.IsAbs(path) {
		return "", fmt.Errorf("absolute module path %q would read outside the copy", path)
	}
	target := filepath.Join(base, filepath.FromSlash(path))
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if target != resolved {
		return "", fmt.Errorf("module directory %q traverses a symbolic link to %q", target, resolved)
	}
	return target, nil
}

func (l *layout) replacements(dir string, replacements []*modfile.Replace) error {
	for _, r := range replacements {
		if r.New.Version != "" || l.overrides[r.Old] || l.overrides[module.Version{Path: r.Old.Path}] {
			continue
		}
		name, err := localTarget(dir, r.New.Path)
		if err != nil {
			return err
		}
		l.inputs = append(l.inputs, name)
	}
	return nil
}

func (l *layout) workspace() error {
	data, err := os.ReadFile(l.workFile)
	if err != nil {
		return err
	}
	work, err := modfile.ParseWork(l.workFile, data, nil)
	if err != nil {
		return err
	}
	dir := filepath.Dir(l.workFile)
	for _, u := range work.Use {
		name, err := localTarget(dir, u.Path)
		if err != nil {
			return err
		}
		l.modules = append(l.modules, name)
	}
	l.inputs = append(l.inputs, l.workFile)
	if _, err := os.Stat(l.workFile + ".sum"); err == nil {
		l.inputs = append(l.inputs, l.workFile+".sum")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := l.replacements(dir, work.Replace); err != nil {
		return err
	}
	l.overrides = make(map[module.Version]bool, len(work.Replace))
	for _, r := range work.Replace {
		l.overrides[r.Old] = true
	}
	return nil
}

func inspect(dir, goWork, copyRoot string) (layout, error) {
	var l layout
	if !filepath.IsAbs(dir) {
		return l, fmt.Errorf("project directory %q must be absolute", dir)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return l, err
	}
	l.dir, l.base = resolved, resolved
	switch goWork {
	case "", "auto":
		l.workFile, err = ancestorFile(resolved, "go.work")
	case "off":
	default:
		if !filepath.IsAbs(goWork) {
			return l, fmt.Errorf("GOWORK path %q must be absolute", goWork)
		}
		l.workFile, err = filepath.EvalSymlinks(goWork)
	}
	if err != nil {
		return l, err
	}
	if l.workFile != "" {
		if err := l.workspace(); err != nil {
			return l, err
		}
	} else {
		file, err := ancestorFile(resolved, "go.mod")
		if err != nil {
			return l, err
		}
		if file == "" {
			return l, fmt.Errorf("no go.mod or go.work contains %s", dir)
		}
		l.modules = []string{filepath.Dir(file)}
	}
	for _, module := range l.modules {
		file := filepath.Join(module, "go.mod")
		data, err := os.ReadFile(file)
		if err != nil {
			return l, err
		}
		m, err := modfile.Parse(file, data, nil)
		if err != nil {
			return l, err
		}
		if err := l.replacements(module, m.Replace); err != nil {
			return l, err
		}
		l.inputs = append(l.inputs, module)
	}
	if copyRoot != "" {
		if !filepath.IsAbs(copyRoot) {
			copyRoot = filepath.Join(resolved, copyRoot)
		}
		wider, err := filepath.EvalSymlinks(copyRoot)
		if err != nil {
			return l, err
		}
		if !contains(wider, resolved) {
			return l, fmt.Errorf("copy root %q must contain %q", wider, dir)
		}
		l.inputs = append(l.inputs, wider)
	}
	slices.Sort(l.inputs)
	l.inputs = slices.Compact(l.inputs)
	for _, name := range l.inputs {
		for !contains(l.base, name) {
			parent := filepath.Dir(l.base)
			if parent == l.base {
				return l, fmt.Errorf("no common directory for %s and %s", resolved, name)
			}
			l.base = parent
		}
	}
	return l, nil
}
