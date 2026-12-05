// Package hostexec resolves host tools outside a data-only product checkout.
package hostexec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func Within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func WithinAny(roots []string, path string) bool {
	for _, root := range roots {
		if Within(root, path) {
			return true
		}
	}
	return false
}

func physicalRoots(roots []string) ([]string, error) {
	var result []string
	for _, root := range roots {
		absolute, err := filepath.Abs(root)
		if err != nil {
			return nil, err
		}
		physical, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return nil, err
		}
		result = append(result, physical)
	}
	return result, nil
}

func SearchPath(roots ...string) string {
	physical, err := physicalRoots(roots)
	if err != nil {
		return ""
	}
	return searchPath(physical)
}

func searchPath(roots []string) string {
	var dirs []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		physical, err := filepath.EvalSymlinks(dir)
		if err != nil || WithinAny(roots, physical) {
			continue
		}
		info, err := os.Stat(physical)
		if err == nil && info.IsDir() {
			dirs = append(dirs, physical)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

func Tool(name string, excludedRoots ...string) (string, string, error) {
	if name == "" || filepath.Base(name) != name {
		return "", "", fmt.Errorf("host tool name is invalid")
	}
	roots, err := physicalRoots(excludedRoots)
	if err != nil {
		return "", "", err
	}
	path := searchPath(roots)
	for _, dir := range filepath.SplitList(path) {
		candidate, err := filepath.EvalSymlinks(filepath.Join(dir, name))
		if err != nil || WithinAny(roots, candidate) {
			continue
		}
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
			return candidate, path, nil
		}
	}
	return "", "", fmt.Errorf("trusted host tool %s unavailable outside product checkout", name)
}
