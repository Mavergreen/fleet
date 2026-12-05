## Select the optional package inspector worker

On an operator-controlled modern Mac with Node and an existing Chrome
session, use the absolute path to the trusted checkout's executable worker:

    mavergreen-fleet configure --repo OWNER/REPO --root PRODUCT \
      --preview-package-access /trusted/fleet/browser/observe-package-access.mjs --json

The worker accepts a single Fleet protocol request, opens only the named VM
package settings surface, and validates its exact origin and logged-in account
before reporting layout availability. The broker independently binds the
expected organization, repository, package, actor, and source before it
launches the worker. The current page inspection does not identify a complete
grant list or its numeric repository IDs and roles. A same-page inspection
therefore reports layout-unknown, and an unavailable browser or unexpected
page reports capability-unavailable. An observed GitHub login redirect is
reported for operator interaction. The worker returns no grant observations
and submits no settings, including when asked to apply.

## Scope and separate inspection command

The portable broker is `internal/configuration/browser`: a typed request/reply
protocol and a single-attempt local/SSH executor. It is not yet connected to
configuration apply, and no live settings adapter or runtime probe is delivered.
A started write with a lost or invalid reply requires readback before retry.
Credential values and arbitrary URLs or commands are absent from the protocol.

`inspect-ui.sh` is a read-only bootstrap for sourcing the actual GitHub page
locators before implementing the adapters. It uses an existing, running macOS
Chrome or Chromium profile and opens background tabs for the named Mavergreen
package and App-installation settings. It records headings, safe control
attributes and the expected account identity. Input values, hidden/password
fields, cookies and URL queries are excluded. It creates no browser profile and
changes no GitHub grants. The report is diagnostic layout evidence, never grant or
runtime-access proof.

`sh browser/inspect-ui.sh --browser Chromium --actor-login LOGIN --actor-id ID
--out NEW.jsonl` selects Chromium and binds the expected operator account;
the default is Google Chrome. Browser/OS automation denial, login, a wrong account
or an unexpected page remains an explicit incomplete report with a nonzero exit. The operator handles
authentication and browser consent in their existing session.

`node --test browser/test/*.test.mjs` verifies the inspector's data
boundaries without a browser or external JavaScript dependencies. The Go broker
suite uses fake local workers. Its package preview uses an actor-, package- and
source-bound observation. Readback requires a fresh observation of the scoped
write grant and preservation of the previously observed unrelated roles.
Real GitHub locators and a named authorized live
repair/readback pilot remain prerequisites for a production settings adapter.
