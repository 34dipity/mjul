package main

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
)

func checkGofmt(env environment, paths []string) outcome {
	var o outcome
	for _, p := range paths {
		source, formatted, err := gofmt(env.root, p)
		if err != nil {
			return outcome{failure: err}
		}
		if !bytes.Equal(source, formatted) {
			o.findings = append(o.findings, finding{rule: "gofmt", path: p, message: "gofmt rewrites this file; run mise run format"})
		}
	}
	return o
}

func gofmt(root, p string) (source, formatted []byte, err error) {
	source, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if err != nil {
		return nil, nil, err
	}
	formatted, err = format.Source(source)
	if err != nil {
		return nil, nil, fmt.Errorf("%s does not parse: %w", p, err)
	}
	return source, formatted, nil
}

func runFormat(env environment, c console) int {
	files, err := listFiles(env.root)
	if err != nil {
		c.err.printf("%v\n", err)
		return statusFailure
	}
	for _, g := range allGates() {
		if g.name != "gofmt" {
			continue
		}
		for _, p := range selectTargets(g, files) {
			source, formatted, err := gofmt(env.root, p)
			if err != nil {
				c.err.printf("%v\n", err)
				return statusFailure
			}
			if bytes.Equal(source, formatted) {
				continue
			}
			if err := os.WriteFile(filepath.Join(env.root, filepath.FromSlash(p)), formatted, 0o644); err != nil {
				c.err.printf("%v\n", err)
				return statusFailure
			}
			c.out.printf("formatted %s\n", p)
		}
	}
	return statusClean
}
