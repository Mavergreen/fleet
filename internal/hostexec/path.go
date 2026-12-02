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

func SearchPath(root string) string {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	physicalRoot, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return ""
	}
	var dirs []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		physical, err := filepath.EvalSymlinks(dir)
		if err != nil || Within(physicalRoot, physical) {
			continue
		}
		info, err := os.Stat(physical)
		if err == nil && info.IsDir() {
			dirs = append(dirs, physical)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

func Tool(root, name string) (string, string, error) {
	if name == "" || filepath.Base(name) != name {
		return "", "", fmt.Errorf("host tool name is invalid")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", "", err
	}
	physicalRoot, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", "", err
	}
	path := SearchPath(physicalRoot)
	for _, dir := range filepath.SplitList(path) {
		candidate, err := filepath.EvalSymlinks(filepath.Join(dir, name))
		if err != nil || Within(physicalRoot, candidate) {
			continue
		}
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
			return candidate, path, nil
		}
	}
	return "", "", fmt.Errorf("trusted host tool %s unavailable outside product checkout", name)
}
