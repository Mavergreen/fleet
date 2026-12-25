package check

import "testing"

const publishJob = `  publish:
    needs: [build]
    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1
    with:
      version: ${{ needs.build.outputs.version }}
`

func TestRulePublishConformance(t *testing.T) {
	wantFinding(t, "publishes with no conformance", publishConformance(ciRepo(t, ciOK+publishJob)), "publish-conformance", "check-artifact-conformance.sh")
	wantNone(t, "publishes with conformance in the workflow", publishConformance(ciRepo(t, ciOK+conformance+publishJob)))
	wantNone(t, "publishes with conformance in its own script", publishConformance(ciRepo(t, ciOK+"      - run: sh build/package.sh\n"+publishJob,
		"build/package.sh", "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/artifact-facts.sh\" dist \"$V\" | sh \"$SHIPYARD_SCRIPTS/check-artifact-conformance.sh\"\n")))
	wantNone(t, "publishes nothing", publishConformance(ciRepo(t, ciOK)))
	wantFinding(t, "a commented-out conformance call", publishConformance(ciRepo(t, ciOK+"      # - run: sh \"$SHIPYARD_SCRIPTS/check-artifact-conformance.sh\"\n"+publishJob)),
		"publish-conformance", "check-artifact-conformance.sh")
	wantFinding(t, "a call only in a test fixture", publishConformance(ciRepo(t, ciOK+publishJob,
		"tests/fake.sh", "#!/bin/sh\nsh check-artifact-conformance.sh\n")), "publish-conformance", "check-artifact-conformance.sh")
	wantFinding(t, "names the publishing workflow", publishConformance(ciRepo(t, ciOK+publishJob)), "publish-conformance", ".github/workflows/release.yml")
	declared := ciRepo(t, ciOK+publishJob, "INGREDIENTS.md", versioned+"\n## Conformance deviations\n\n- publish-conformance: a notes-only release, with no artifact\n")
	wantNone(t, "a declared publish-conformance deviation", publishConformance(declared))
}
