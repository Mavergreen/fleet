package check

import "testing"

func TestRuleIngredientsPresent(t *testing.T) {
	wantNone(t, "an INGREDIENTS.md", ingredientsPresent(repo(t, map[string]string{"INGREDIENTS.md": "# Build ingredients\n"})))
	wantNone(t, "an empty INGREDIENTS.md", ingredientsPresent(repo(t, map[string]string{"INGREDIENTS.md": ""})))
	fs := ingredientsPresent(repo(t, map[string]string{"README.md": "x\n"}))
	wantFinding(t, "no INGREDIENTS.md", fs, "ingredients-present", "no INGREDIENTS.md")
	wantFinding(t, "the fix", fs, "ingredients-present", "list each input, where it is pinned")
}

func TestRuleIngredientRowsTracked(t *testing.T) {
	table := "| I | Pinned in | Renovate | On a bump |\n|---|---|---|---|\n"
	wantNone(t, "a tracked row", ingredientRowsTracked(repo(t, map[string]string{
		"INGREDIENTS.md": table + "| zlib | `pins/zlib` | ✅ | rebuild |\n"})))
	wantNone(t, "an untrackable row, either case", ingredientRowsTracked(repo(t, map[string]string{
		"INGREDIENTS.md": table + "| CA bundle | `vendor/cacert.pem` | ❌ **untrackable — manual refresh** | watched |\n" +
			"| SDK | `pins/sdk` | ❌ Untrackable: no feed | rebuild |\n"})))
	fs := ingredientRowsTracked(repo(t, map[string]string{
		"INGREDIENTS.md": table + "| zlib | `pins/zlib` | ✅ | rebuild |\n| CA bundle | `vendor/cacert.pem` | ❌ | watched path |\n"}))
	wantFinding(t, "a bare ❌", fs, "ingredient-rows-tracked", "marks an ingredient as not auto-updating: | CA bundle")
	wantFinding(t, "the fix", fs, "ingredient-rows-tracked", "wire a Renovate customManager")
	wantFinding(t, "❌ untracked", ingredientRowsTracked(repo(t, map[string]string{
		"INGREDIENTS.md": table + "| Swift | `build.sh` | ❌ untracked | manual |\n"})), "ingredient-rows-tracked", "customManager")
	if len(fs) != 1 || fs[0].Line != 4 {
		t.Errorf("want one finding at line 4, got %+v", fs)
	}
}

func versioning(section string) *Repo {
	return &Repo{Ingredients: "# Build ingredients\n\n## Versioning\n\n" + section + "\n## Trust\n\n- x\n"}
}

func TestRuleVersioningDeclared(t *testing.T) {
	for _, ok := range []string{
		"- port\n", "- port build/UPSTREAM_VERSION\n", "- counter VERSION\n", "- self-upstream-date\n",
		"- semver\n", "- date-semver\n", "- clang: port\n- lld: counter v\n", "- swift-runtime : semver  \n",
	} {
		wantNone(t, ok, versioningDeclared(versioning(ok)))
	}
	wantNone(t, "no INGREDIENTS.md", versioningDeclared(&Repo{}))
	wantNone(t, "no ## Versioning section (ingredients-sections reports it)", versioningDeclared(&Repo{Ingredients: "# x\n\n## Trust\n"}))
	for _, c := range []struct{ section, needle string }{
		{"Prose only.\n", `declares no versioning scheme`},
		{"- calver\n", `versioning entry "*": "calver" is not a scheme -- use port, self-upstream-date, semver, date-semver or counter`},
		{"- Clang: port\n", `versioning entry "Clang" is not a product short name (lowercase, digits, -)`},
		{"- semver VERSION\n", `versioning entry "*": only port and counter take an upstream file, and only one`},
		{"- port a b\n", `only port and counter take an upstream file, and only one`},
		{"- a: port\n- a: semver\n", `versioning entry "a" is declared twice -- one product, one scheme`},
		{"- port\n- a: semver\n", `a bare "- <scheme>" entry is the single form and cannot sit beside other entries`},
		{"- a:\n", `versioning entry "a": "" is not a scheme`},
	} {
		fs := versioningDeclared(versioning(c.section))
		wantFinding(t, c.section, fs, "versioning-declared", c.needle)
		wantFinding(t, c.section+" (fix)", fs, "versioning-declared", `"- <scheme>" or "- <short>: <scheme>"`)
	}
	two := versioningDeclared(versioning("- calver\n- b: nope\n- b: port\n"))
	if len(two) < 2 {
		t.Errorf("every malformed entry is its own finding, got %q", msgs(two))
	}
}
