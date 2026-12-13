package cli

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/P4suta/mjul/internal/adapter/storage"
)

const (
	projectionList = ".mjul-formats"
	reportLock     = ".mjul-lock"
	reportIgnore   = ".gitignore"
)

func publishReports(dir string, files map[string][]byte, extend bool) error {
	return withReportLock(dir, func(path string) error {
		return replaceReports(path, files, extend, os.Rename)
	})
}

func withReportLock(dir string, publish func(string) error) (err error) {
	path, err := reportDirectory(dir)
	if err != nil {
		return err
	}
	lock, err := storage.Lock(filepath.Join(path, reportLock))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	return publish(path)
}

func regularReportFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("report path is not a regular file: %s", path)
	}
	return true, nil
}

func readOptionalReport(path string) ([]byte, error) {
	if ok, err := regularReportFile(path); !ok || err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func replaceReports(path string, files map[string][]byte, extend bool, rename func(string, string) error) (err error) {
	native := formatFiles["native"]
	if extend {
		data, err := readOptionalReport(filepath.Join(path, native))
		if err != nil {
			return err
		}
		extend = bytes.Equal(data, files[native])
	}
	prior, err := readOptionalReport(filepath.Join(path, projectionList))
	if err != nil {
		return err
	}
	owned := strings.Fields(string(prior))
	var projections, replace []string
	order := []string{projectionList}
	for _, name := range slices.Sorted(maps.Values(formatFiles)) {
		if name == native {
			continue
		}
		_, requested := files[name]
		managed := slices.Contains(owned, name)
		if requested || extend && managed {
			projections = append(projections, name)
		}
		if requested {
			order = append(order, name)
		}
		if requested || !extend && managed {
			replace = append(replace, name)
		}
	}
	files = maps.Clone(files)
	files[projectionList] = []byte(strings.Join(projections, "\n") + "\n")
	if !extend {
		replace = append(replace, native)
		order = append(order, native)
	}
	stage, err := os.MkdirTemp(path, ".mjul-set-")
	if err != nil {
		return err
	}
	var moved, published []string
	defer func() {
		if err != nil {
			var recovery error
			for _, name := range slices.Backward(published) {
				file := filepath.Join(path, name)
				if name == projectionList && prior != nil {
					recovery = errors.Join(recovery, storage.Write(file, prior, 0o644))
				} else {
					recovery = errors.Join(recovery, os.Remove(file))
				}
			}
			for _, name := range moved {
				recovery = errors.Join(recovery, os.Rename(filepath.Join(stage, "prior-"+name), filepath.Join(path, name)))
			}
			if recovery != nil {
				err = errors.Join(err, fmt.Errorf("recover previous reports from %s: %w", stage, recovery))
				return
			}
		}
		err = errors.Join(err, os.RemoveAll(stage))
	}()
	for _, name := range order {
		if err := os.WriteFile(filepath.Join(stage, name), files[name], 0o644); err != nil {
			return err
		}
	}
	for _, name := range replace {
		source := filepath.Join(path, name)
		if exists, err := regularReportFile(source); err != nil {
			return err
		} else if !exists {
			continue
		}
		if err := rename(source, filepath.Join(stage, "prior-"+name)); err != nil {
			return err
		}
		moved = append(moved, name)
	}
	for _, name := range order {
		if err := rename(filepath.Join(stage, name), filepath.Join(path, name)); err != nil {
			return err
		}
		published = append(published, name)
	}
	return nil
}
