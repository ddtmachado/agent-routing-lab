---
applyTo: "**/*.go,**/go.mod,**/go.sum"
---

Follow the reviewed upstream [Go development instructions](https://github.com/github/awesome-copilot/blob/1db13942ffcb54ad2ebe87ce36d0683a898050e1/instructions/go.instructions.md).
Prefer standard-library HTTP, explicit context and error propagation, early
returns, typed configuration, single-purpose packages, and table-driven tests.
Format with gofmt and validate with go vet and go test.
Before marking a task complete or creating a commit, also run `golangci-lint run`
from the repository root using the CI-pinned version and require a passing result.
Rerun lint after fixes; if lint is unavailable or still failing, report the
blocker rather than claiming completion or committing.
