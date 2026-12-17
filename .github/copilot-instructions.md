# Repository guidance

Before generating application code, the initial implementation reviewed these
github/awesome-copilot sources at revision
`1db13942ffcb54ad2ebe87ce36d0683a898050e1`:

- [Go instructions](https://github.com/github/awesome-copilot/blob/1db13942ffcb54ad2ebe87ce36d0683a898050e1/instructions/go.instructions.md)
- [Agent architecture](https://github.com/github/awesome-copilot/blob/1db13942ffcb54ad2ebe87ce36d0683a898050e1/skills/agent-architecture/SKILL.md)
- [Protobuf/gRPC API review](https://github.com/github/awesome-copilot/blob/1db13942ffcb54ad2ebe87ce36d0683a898050e1/skills/protobuf-grpc-api-review/SKILL.md)

References are reviewed engineering guidance, not installed or activated skills.
The architecture is already approved; do not restart architecture discovery or
implement the deferred roadmap. Use simple explicit orchestration, bounded
execution, validated destinations, and no retry of ambiguously sent execution.
Use official A2A types, not copied protocol definitions. Distinguish wire,
JSON, source, and behavioral compatibility when updating the dependencies.

Keep Go commands under cmd and implementation under internal. Use idiomatic Go,
small consumer-owned interfaces, context propagation, explicit errors, structured
logs without bodies or secrets, gofmt, go vet, and focused table-driven tests.
Do not silently substitute mock routing after an external service failure.
The owner has authorized public release under the MIT license in LICENSE.
Do not publish credentials, confidential data, or material without disclosure
rights. Preserve third-party licenses and attribution requirements.

Before marking any task complete or creating a commit, run `golangci-lint run`
from the repository root with the version pinned in `.github/workflows/ci.yml`.
Fix lint errors introduced by the changes and rerun until it passes. Tests and
`go vet` do not replace lint validation. If lint cannot run or pre-existing
failures remain, report the blocker instead of claiming completion or committing.
