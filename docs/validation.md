# MVP verification record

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
