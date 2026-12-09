package check

import "testing"

func TestRuleAppleClangDeclared(t *testing.T) {
	const dev = "# Ingredients\n\n## Conformance deviations\n\n- apple-clang:build/x.sh: clang22 lacks the SDK; shared fix pending\n"
	for name, c := range map[string]struct{ path, body string }{
		"usr bin":         {"build/x.sh", "CC=/usr/bin/clang\n"},
		"usr bin pp":      {"build/x.sh", "/usr/bin/clang++ -c a.cc\n"},
		"xcrun":           {"build/x.sh", "xcrun clang -v\n"},
		"cmake":           {"CMakeLists.txt", "set(RequireAppleClang ON)\n"},
		"export cxx":      {"build/x.sh", "export CXX=clang++\n"},
		"export cc":       {"build/x.sh", "CC=clang make\n"},
		"workflow":        {".github/workflows/ci.yml", "on: push\njobs:\n  t:\n    runs-on: macos-latest\n    steps:\n      - run: CC=clang make\n"},
		"cmake file":      {"cmake/t.cmake", "set(CMAKE_C_COMPILER /usr/bin/clang)\n"},
		"presets":         {"CMakePresets.json", "{\"CC\": \"/usr/bin/clang\"}\n"},
		"clang++ eol":     {"x.sh", "CXX=clang++\n"},
		"clang quoted":    {"x.sh", "env \"CC=clang\" make\n"},
		"clang dot cmake": {"x.sh", "/usr/bin/clang.cmake\n"},
		"include":         {"Mavericks.cmake", "include(RequireAppleClang)\n"},
		"workflow run":    {".github/workflows/ci.yml", "on: push\njobs:\n  t:\n    runs-on: macos-latest\n    steps:\n      - run: CC=/usr/bin/clang make\n"},
		"other path":      {"build/y.sh", "CC=clang\n"},
		"xcrun -f":        {"build/x.sh", "printf '%s' \"$(xcrun -f clang)\"\n"},
		"xcrun -find":     {"build/x.sh", "CXX=\"$(xcrun -find clang++)\"\n"},
		"xcrun --find":    {"build/x.sh", "CC=\"$(xcrun --find clang)\"\n"},
	} {
		files := map[string]string{c.path: c.body}
		if name == "other path" {
			files["INGREDIENTS.md"] = dev
			files["build/x.sh"] = "true\n"
		}
		fs := appleClangDeclared(repo(t, files))
		wantFinding(t, name, fs, "apple-clang-declared", "clang22")
		if len(fs) != 1 || fs[0].Warn || fs[0].Path != c.path {
			t.Errorf("%s: want one error at %s, got %v", name, c.path, fs)
		}
	}
	fs := appleClangDeclared(repo(t, map[string]string{"a.sh": "true\ntrue\nCC=clang\n"}))
	if len(fs) != 1 || fs[0].Line != 3 {
		t.Errorf("want a.sh:3, got %v", fs)
	}
	fs = appleClangDeclared(repo(t, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    runs-on: macos-latest\n    steps:\n      - name: x\n        run: |\n          true\n          CC=/usr/bin/clang make\n"}))
	if len(fs) != 1 || fs[0].Line != 9 {
		t.Errorf("block scalar: want line 9, got %v", fs)
	}
	for name, files := range map[string]map[string]string{
		"declared":    {"INGREDIENTS.md": dev, "build/x.sh": "CC=/usr/bin/clang\n"},
		"tests":       {"tests/x-test.sh": "CC=/usr/bin/clang\n"},
		"test":        {"test/x-test.sh": "CC=/usr/bin/clang\n"},
		"clang-22":    {"x.sh": "CC=clang-22 make\n"},
		"clang++-22":  {"x.sh": "CXX=clang++-22 make\n"},
		"clang++22":   {"x.sh": "CXX=clang++22\n"},
		"filename":    {"CMakeLists.txt": "set(FILES RequireAppleClang.cmake)\n"},
		"step name":   {".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    runs-on: macos-latest\n    steps:\n      - name: no /usr/bin/clang\n        run: true\n"},
		"clang22":     {"x.sh": "CC=clang22\nxcrun clang22\nxcrun -f clang22\nxcrun --find clang-22\n"},
		"env path":    {"x.sh": "$CLANG22/bin/clang -c a.c\n"},
		"shipyard":    {"x.sh": "shipyard-clang -c a.c\n"},
		"comment":     {"x.sh": "# CC=/usr/bin/clang\n"},
		"yml comment": {".github/workflows/ci.yml": "on: push\n# xcrun clang -v\njobs: {}\n"},
		"other ext":   {"README.md": "CC=/usr/bin/clang\n"},
	} {
		wantNone(t, name, appleClangDeclared(repo(t, files)))
	}
	gf := repo(t, map[string]string{"build/x.sh": "CC=clang\n"})
	gf.Name, gf.Grandfathered = "widget", []string{"apple-clang widget build/x.sh"}
	fs = appleClangDeclared(gf)
	if len(fs) != 1 || !fs[0].Warn {
		t.Errorf("grandfathered: want one warning, got %v", fs)
	}
}
