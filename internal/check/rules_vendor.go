package check

import "path"

// noVendoredClonePinned: clone_pinned.sh is shipyard's script, called from $SHIPYARD_SCRIPTS; a
// tracked copy outside shipyard and outside declared vendored trees misses every fix to the original.
func noVendoredClonePinned(r *Repo) []Finding {
	const rule = "no-vendored-clone-pinned"
	if r.isShipyard() {
		return nil
	}
	var out []Finding
	for _, f := range r.Own() {
		if path.Base(f) != "clone_pinned.sh" {
			continue
		}
		msg := "vendors shipyard's clone_pinned.sh, which then misses every fix to it; delete it and call sh \"$SHIPYARD_SCRIPTS/clone_pinned.sh\" REPO REF DIGEST DEST"
		warn := r.grandfathered("clone-pinned", f)
		if warn {
			msg += " (grandfathered: clone-pinned " + r.Name + " " + f + ")"
		}
		out = append(out, Finding{Rule: rule, Path: f, Warn: warn, Msg: msg})
	}
	return out
}
