# Contributing

This is a small educational lab, not a production framework. Keep changes
focused on explicit orchestration, bounded execution, clear examples, and
repeatable offline behavior. The deferred roadmap is not an implementation
commitment. Support and review are best effort; there is no response-time SLA.

The repository is [MIT-licensed](LICENSE). Contribute only material you are
authorized to share under that license. Dependencies retain their own licenses.
Do not copy proprietary examples, real prompts/data, credentials, or internal infrastructure
details into code, issues, PRs, logs, or screenshots.

## Setup and verification

Follow the [quick start](README.md#quick-start). Use a security-patched supported
Go release, at least Go 1.26.12, and golangci-lint **v2.16.0**, matching CI.
From the repository root:

```text
golangci-lint run
go vet ./...
go test ./... -count=1
go build ./cmd/...
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
```

Check `gofmt -l cmd internal` produces no output. Run the offline smoke for each
runtime (`go`, `adk`, `maf`), setting `LAB_ORCHESTRATION_RUNTIME` as described in
the [README](README.md#compare-workflow-runtimes):

```powershell
.\scripts\demo.ps1 -Smoke
```

```bash
bash scripts/demo.sh --smoke
```

On Linux, `bash scripts/verify.sh` combines the existing local checks and
default-runtime smoke. Also run `go test -race ./... -count=1` with cgo and a
compatible C compiler. An unavailable race check is not a pass; CI runs it on
native Linux. No Azure credentials or paid calls are required for these checks.

## Change expectations

Keep commands under `cmd` and implementation under `internal`. Follow the
[repository guidance](.github/copilot-instructions.md) and
[Go instructions](.github/instructions/go.instructions.md).
Add focused tests for changed behavior and update directly related docs.
Preserve official A2A types, validated destinations, redacted structured logs,
context propagation, and the no-replay rule after ambiguous execution.

Explain the change, compatibility effects, and checks actually performed in
your PR. Do not describe a skipped check as passing. Generated application
Protobuf code is checked in; see the [regeneration instructions](docs/reference.md#orchestrator-to-agent-application-contract).
Do not hand-edit generated files. Dependency updates must preserve wire, JSON,
Go source, and behavioral compatibility, not just compile.

For suspected security problems, follow [SECURITY.md](SECURITY.md) instead of
posting details in an ordinary issue.
