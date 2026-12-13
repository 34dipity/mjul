package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	modzip "golang.org/x/mod/zip"
)

type checkoutFile string

func (f checkoutFile) Path() string                 { return string(f) }
func (f checkoutFile) Lstat() (os.FileInfo, error)  { return os.Lstat(string(f)) }
func (f checkoutFile) Open() (io.ReadCloser, error) { return os.Open(string(f)) }

func directory(proxy string, m module.Version) (string, error) {
	path, err := module.EscapePath(m.Path)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(proxy, filepath.FromSlash(path), "@v")
	return dir, os.MkdirAll(dir, 0o755)
}

func writeModule(proxy, version string) (string, error) {
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		return "", err
	}
	m := module.Version{Path: modfile.ModulePath(mod), Version: version}
	if err := module.Check(m.Path, m.Version); err != nil {
		return "", err
	}
	names, err := exec.Command("git", "ls-files", "--cached", "--others", "--exclude-standard", "-z").Output()
	if err != nil {
		return "", err
	}
	var files []modzip.File
	for name := range strings.SplitSeq(strings.TrimSuffix(string(names), "\x00"), "\x00") {
		if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", err
		}
		files = append(files, checkoutFile(name))
	}
	dir, err := directory(proxy, m)
	if err != nil {
		return "", err
	}
	escaped, err := module.EscapeVersion(version)
	if err != nil {
		return "", err
	}
	base := filepath.Join(dir, escaped)
	file, err := os.Create(base + ".zip")
	if err != nil {
		return "", err
	}
	if err := errors.Join(modzip.Create(file, m, files), file.Close()); err != nil {
		return "", err
	}
	if err := os.WriteFile(base+".mod", mod, 0o644); err != nil {
		return "", err
	}
	info, err := json.Marshal(struct {
		Version string
		Time    time.Time
	}{version, time.Now().UTC()})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(base+".info", info, 0o644); err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "list"), []byte(version+"\n"), 0o644)
}

func copyFile(src, dst string) error {
	input, err := os.Open(src)
	if err != nil {
		return err
	}
	output, err := os.Create(dst)
	if err != nil {
		return errors.Join(err, input.Close())
	}
	_, err = io.Copy(output, input)
	return errors.Join(err, input.Close(), output.Close())
}

func download(root string) (data []byte, err error) {
	tmp, err := os.MkdirTemp("", "mjul-candidate-mod-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	mod := filepath.Join(tmp, "go.mod")
	if err := copyFile(filepath.Join(root, "go.mod"), mod); err != nil {
		return nil, err
	}
	if err := copyFile(filepath.Join(root, "go.sum"), filepath.Join(tmp, "go.sum")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	cmd := exec.Command("go", "mod", "download", "-modfile="+mod, "-json", "all")
	cmd.Dir, cmd.Stderr = root, os.Stderr
	cmd.Env = append(cmd.Environ(), "GOWORK=off")
	return cmd.Output()
}

func dependencies(proxy string, roots []string, versions map[string][]string) error {
	for _, root := range roots {
		data, err := download(root)
		if err != nil {
			return fmt.Errorf("download modules for %s: %w: %s", root, err, data)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		for {
			var dep struct{ Path, Version, Info, GoMod, Zip string }
			if err := decoder.Decode(&dep); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return err
			}
			dir, err := directory(proxy, module.Version{Path: dep.Path, Version: dep.Version})
			if err != nil {
				return err
			}
			if slices.Contains(versions[dir], dep.Version) {
				continue
			}
			versions[dir] = append(versions[dir], dep.Version)
			for _, source := range []string{dep.Info, dep.GoMod, dep.Zip} {
				if err := copyFile(source, filepath.Join(dir, filepath.Base(source))); err != nil {
					return err
				}
			}
		}
	}
	for dir, v := range versions {
		slices.Sort(v)
		if err := os.WriteFile(filepath.Join(dir, "list"), []byte(strings.Join(v, "\n")+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func prepare(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: candidate <new proxy directory> <candidate version> [additional module directory ...]")
	}
	dest, err := filepath.Abs(args[0])
	if err != nil {
		return err
	}
	if err := os.Mkdir(dest, 0o755); err != nil {
		return err
	}
	dir, err := writeModule(dest, args[1])
	if err != nil {
		return err
	}
	return dependencies(dest, append([]string{"."}, args[2:]...), map[string][]string{dir: {args[1]}})
}

func main() {
	if err := prepare(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
