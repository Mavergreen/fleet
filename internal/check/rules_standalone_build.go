package check

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Only the bullet opts a repo in. Neither a Makefile nor a section title does.
func standaloneBuild(r *Repo) []Finding {
	const rule = "standalone-build"
	regular := func(name string) bool {
		if !slices.Contains(r.Tracked, name) {
			return false
		}
		fi, err := os.Lstat(filepath.Join(r.Root, name))
		return err == nil && fi.Mode().IsRegular()
	}
	if !strings.Contains(r.Ingredients, "- standalone-build:") || !regular("INGREDIENTS.md") {
		return nil
	}
	declared, section, comment := false, false, false
	fence := ""
	for i, raw := range strings.Split(r.Ingredients, "\n") {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimLeft(line, " ")
		if comment || (fence == "" && strings.HasPrefix(trimmed, "<!--")) {
			comment = !strings.Contains(trimmed, "-->")
			continue
		}
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
			continue
		}
		if strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "# ") {
			section = line == "## Contributor build"
		}
		if !strings.HasPrefix(line, "- standalone-build:") {
			continue
		}
		if declared || !section || line != "- standalone-build: make" {
			return []Finding{{Rule: rule, Path: "INGREDIENTS.md", Line: i + 1,
				Msg: `declare "- standalone-build: make" exactly once under "## Contributor build" or omit it`}}
		}
		declared = true
	}
	if !declared {
		return nil
	}

	read := func(name string) string {
		if !regular(name) {
			return ""
		}
		return string(r.read(name))
	}
	var out []Finding
	if !makeTargets(read("Makefile")) {
		out = append(out, Finding{Rule: rule, Path: "Makefile",
			Msg: "commit a root Makefile with explicit test and clean targets"})
	}
	if !makeCommands(read("README.md")) && !makeCommands(read("DEVELOPING.md")) {
		out = append(out, Finding{Rule: rule, Path: "INGREDIENTS.md",
			Msg: "document `make`, `make test` and `make clean` in a tracked README.md or DEVELOPING.md, as inline code or separate command lines"})
	}
	return out
}

// Check literal target names only. Never ask make to evaluate product code.
func makeTargets(body string) bool {
	test, clean := false, false
	for line := range strings.SplitSeq(body, "\n") {
		left, right, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(left, "\t") || strings.ContainsAny(left, "#=") || strings.HasPrefix(strings.TrimLeft(right, ":"), "=") {
			continue
		}
		names := strings.Fields(left)
		test = test || slices.Contains(names, "test")
		clean = clean || slices.Contains(names, "clean")
	}
	return test && clean
}

func makeCommands(body string) bool {
	for _, command := range []string{"make", "make test", "make clean"} {
		if strings.Contains(body, "`"+command+"`") {
			continue
		}
		found := false
		for line := range strings.SplitSeq(body, "\n") {
			cmd, _, _ := strings.Cut(line, "#")
			if strings.TrimPrefix(strings.TrimSpace(cmd), "$ ") == command {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
