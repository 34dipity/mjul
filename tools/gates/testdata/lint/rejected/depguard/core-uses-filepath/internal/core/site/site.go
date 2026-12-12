package site

import "path/filepath"

func File(dir, name string) string { return filepath.Join(dir, name) }
