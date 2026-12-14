---
applyTo: "**/*.go,**/go.mod,**/go.sum"
---

Follow the reviewed upstream [Go development instructions](https://github.com/github/awesome-copilot/blob/1db13942ffcb54ad2ebe87ce36d0683a898050e1/instructions/go.instructions.md).
Prefer standard-library HTTP, explicit context and error propagation, early
returns, typed configuration, single-purpose packages, and table-driven tests.
Format with gofmt and validate with go vet and go test.
