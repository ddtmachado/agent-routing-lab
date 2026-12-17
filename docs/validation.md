# MVP verification record

## Publication-preparation checks

Local run on 2026-12-17, Windows amd64:

- Full tests passed on Go 1.27.5 and the new minimum Go 1.26.12. Vet, command
  builds, formatting, and CI-pinned golangci-lint v2.16.0 passed on Go 1.27.5.
- Pinned govulncheck v1.11.0 found reachable GO-2026-7051 before the dependency
  update. After updating x/net to v0.64.0, its required x/crypto to v0.60.0,
  and the Go minimum to 1.26.12, it reported no vulnerabilities on Windows
  with both tested Go toolchains and for the Linux target with Go 1.27.5.
- Both PowerShell and Git Bash offline smoke passed for each of `go`, `adk`,
  and `maf`, exercising both transports and both fallback cases. All owned
  demo listeners were released. Git Bash on Windows is not native Linux.
- actionlint v1.7.12, shell syntax, local documentation links/anchors, patch
  whitespace, and dotenv ignore boundaries were checked.
- Existing main CI [run 50073066539](https://github.com/ddtmachado/agent-routing-lab/actions/runs/50073066539)
  at revision `0f5d120` was inspected: all nine jobs succeeded, including native
  Linux verification/race and every Windows/Linux runtime smoke combination.
  That run predates these preparation changes; it is not CI evidence for this
  working tree. New native Linux and race results still require a new CI run.
- No paid Azure inference, cloud provisioning, publication, or history rewrite
  occurred. These checks do not replace ownership and disclosure clearance.

## Three-runtime verification

Local run on 2026-12-17, Windows amd64, Go 1.27.5:

- The pinned MAF v0.4.0 workflow compatibility spike and existing ADK/A2A
  compatibility tests passed with the resolved dependency graph documented in
  `baseline.md`. No specialist implementation changes were required.
- `go test ./... -count=1`, `go vet ./...`, and `go build ./cmd/...`: passed.
  Common runtime tests exercise actual Go, ADK, and MAF execution, one
  classification/at-most-one-dispatch counts, both fallback cases, classifier
  failures, deadlines, cancellation, invalid results, and ambiguous-send failures.
- REST integration coverage runs against all three runtimes with real local
  gRPC and JSON-RPC servers, concurrency, correlation, body bounds, and redacted
  request logs. Local HTTP/token fixtures exercise Azure classification through
  every runtime without credentials or paid inference.
- Both `.\scripts\demo.ps1 -Smoke` and `bash scripts/demo.sh --smoke` passed
  separately for `go`, `adk`, and `maf`, using
  `LAB_ORCHESTRATION_RUNTIME`. The shell runs used Git Bash and Python 3.15.2 on
  Windows; they are not evidence of native Linux execution. Each run checked
  both transports and both fallback cases and cleaned up its owned processes.
- `go list -deps` for the neutral routing/workflow and `purego` packages found
  no ADK, GenAI, or MAF imports. This is a package boundary, not a claim that the
  selectable binary or module excludes SDK dependencies.
- CI-pinned golangci-lint v2.16.0: passed with zero issues after formatting fixes.
- `go test -race ./... -count=1` could not run locally: cgo is disabled and no
  compatible C compiler is installed. Linux CI retains the race check and now
  has Windows/Linux smoke jobs for every runtime; those remote results have not
  been inspected.
- Live Azure inference was not enabled. No provisioning or paid calls occurred.

## Original baseline

Local run on 2026-12-14, Windows amd64, Go 1.27.4:

- `go test ./... -count=1`: passed, including real local gRPC and JSON-RPC
  servers, REST over a socket, the released ADK compatibility spike, task
  lifecycle/deadline/cancel handling and ambiguous-failure non-replay.
- `go vet ./...`, `go build ./cmd/...`: passed.
- `gofmt -l cmd internal`: empty after formatting.
- `.\scripts\demo.ps1 -Smoke`: passed using four actual native processes:
  Go/GRPC, architecture/JSONRPC, general/JSONRPC out-of-scope fallback, and
  general/JSONRPC low-confidence fallback. Owned processes were stopped.
- Ten labeled **mock** fixtures: accuracy 1.000, non-fallback coverage 0.700,
  fallback share 0.300. These are keyword-fixture results, not SLM quality.
  The measured total rounded to 0 microseconds on the local Windows clock;
  no sub-microsecond performance claim is made.
- Identical curated-work benchmark, 10 iterations each on this host:
  gRPC 2,978,460 ns/op; JSON-RPC 2,854,890 ns/op. These small runs include
  task polling and scheduling and establish no transport speed guarantee.
- Local `go test -race ./... -count=1` could not run because cgo is disabled
  and no compatible C compiler is installed. Linux CI explicitly runs
  `go test -race ./... -count=1`; inspect its actual run before treating
  that platform check as passed.
- Azure live smoke was intentionally not enabled: no paid model calls,
  provisioning or deployment. Offline HTTP tests check the choice request
  and response contract, authentication failures and contract failures.

Microsoft Decision documentation reviewed on this date:
<https://learn.microsoft.com/en-us/azure/foundry/foundry-models/how-to/use-foundry-models-microsoft-decision>
(page updated 2026-12-08). The referenced Jev/TypeSafe response schema was
reviewed at
[`023fdc925d740a6ab4a7a31488b75c90e6bd289e`](https://github.com/typesafe-ai/typesafe-sdk-python/blob/023fdc925d740a6ab4a7a31488b75c90e6bd289e/src/typesafe_sdk/_schemas/models.py).
This is supporting wire-schema evidence, not proof of a live Azure deployment.

The repository is private; there is no pull request, license selection or
public-release assertion. Later roadmap features remain unimplemented.
