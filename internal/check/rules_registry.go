package check

import (
	"sort"
	"strconv"
	"strings"
)

// retiringCross is every *-cross product still registered when the names retired (2026-11-24). It only shrinks.
var retiringCross = map[string]bool{"go126-cross": true, "go127-cross": true, "clang22-cross": true,
	"swift-toolchain-cross": true, "rust-cross": true, "zig-cross": true}

type registryRow struct {
	line         int
	short, ident string
}

func registryRows(text string) []registryRow {
	var rows []registryRow
	for i, l := range strings.Split(text, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		row := registryRow{line: i + 1, short: f[0]}
		if len(f) > 1 {
			row.ident = f[1]
		}
		rows = append(rows, row)
	}
	return rows
}

// registryUnique: every short name and every package identifier in scripts/product-names is registered once.
func registryUnique(r *Repo) []Finding {
	const reg = "scripts/product-names"
	if !r.isTracked(reg) {
		return nil
	}
	var out []Finding
	short, ident := map[string]int{}, map[string]int{}
	for _, row := range registryRows(string(r.read(reg))) {
		if l, ok := short[row.short]; ok {
			out = append(out, Finding{Rule: "registry-unique", Path: reg, Line: row.line,
				Msg: "registers the short name " + row.short + " again (first on line " + strconv.Itoa(l) + "); a short name names one product's directory, so it is registered once, family-wide"})
		} else {
			short[row.short] = row.line
		}
		if row.ident == "" {
			continue
		}
		if l, ok := ident[row.ident]; ok {
			out = append(out, Finding{Rule: "registry-unique", Path: reg, Line: row.line,
				Msg: "registers the package identifier " + row.ident + " again (first on line " + strconv.Itoa(l) + "); each product installs under its own identifier"})
		} else {
			ident[row.ident] = row.line
		}
	}
	return out
}

// registryNoNewCross: no product is newly named *-cross. The retiring list holds only pairs registered when
// the names retired, and only while they are still registered.
func registryNoNewCross(r *Repo) []Finding {
	const reg, ret = "scripts/product-names", "scripts/retiring-cross-names"
	if !r.isTracked(reg) {
		return nil
	}
	known := func() []string {
		var ns []string
		for n := range retiringCross {
			ns = append(ns, n)
		}
		sort.Strings(ns)
		return ns
	}
	registered, listed := map[string]bool{}, map[string]bool{}
	for _, row := range registryRows(string(r.read(reg))) {
		registered[row.short] = true
	}
	var out []Finding
	for _, row := range registryRows(string(r.read(ret))) {
		listed[row.short] = true
		if !retiringCross[row.short] {
			out = append(out, Finding{Rule: "registry-no-new-cross", Path: ret, Line: row.line,
				Msg: "lists " + row.short + ", which was not a registered *-cross product when the names retired (" + strings.Join(known(), ", ") + "); the list only shrinks -- one toolchain targets every arch, so name the product without -cross"})
		} else if !registered[row.short] {
			out = append(out, Finding{Rule: "registry-no-new-cross", Path: ret, Line: row.line,
				Msg: "lists " + row.short + ", which " + reg + " no longer registers; a family's merge removes its line from both files together"})
		}
	}
	for _, row := range registryRows(string(r.read(reg))) {
		if strings.HasSuffix(row.short, "-cross") && (!retiringCross[row.short] || !listed[row.short]) {
			out = append(out, Finding{Rule: "registry-no-new-cross", Path: reg, Line: row.line,
				Msg: "registers " + row.short + "; a product is never named *-cross -- one toolchain targets every arch; only the pairs in " + ret + " await their family's merge"})
		}
	}
	return out
}
