# Released compatibility baseline

## Publication-preparation dependency update

The current module minimum is Go 1.26.12. The publication-preparation scan found
a reachable IDNA advisory, [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051),
in golang.org/x/net v0.62.0. The graph now selects x/net v0.64.0 and its required
x/crypto v0.60.0. The Go minimum also includes the advisory's standard-library
fix on the 1.26 release line; local verification uses patched Go 1.27.5.
No framework versions or application protocol definitions changed. This does
not assert that every future advisory or deployment risk has been addressed.

## Original runtime compatibility gate

The original Windows baseline used Go 1.27.4, ADK v2.9.2, and A2A Go v2.8.0.
The routing-runtime compatibility gate was repeated with Go 1.27.5, Google ADK
v2.9.2, Microsoft Agent Framework Go v0.4.0, and official a2a-go/v2 v2.9.0,
implementing A2A protocol 1.0. The module minimum at that gate was Go 1.26.10.
No legacy or copied A2A types are used.

MAF is the official preview SDK, pinned to release v0.4.0
(`a5618c6cf61fd3e99fb48857387d883e350926e7`), not an Azure Foundry
client substitute. The combined module graph also raises azcore to v1.24.0,
azidentity to v1.15.0, Google GenAI to v1.80.0, and OpenTelemetry to v1.48.0.
Existing ADK and both official transport bindings passed against this graph.
These are shared versions in one module, not independently isolated dependencies.

`go test ./internal/demo -run TestReleasedBaselineBothBindings -count=1`
compiled and passed an actual custom ADK orchestration agent calling a curated
ADK executor through official gRPC and JSON-RPC bindings. No model credentials.
The same test remains as a repeatable compatibility spike.

`go test ./internal/workflow/... -count=1` additionally exercises actual MAF
in-process execution and common Go/ADK/MAF conformance without inference.
The MAF runtime can return no output and no error after caller cancellation;
the adapter explicitly checks context errors. It consumes error events and
requires exactly one typed final result. Intermediate selections are not yielded
as final output. Each MAF graph/run and each ADK session is request-local.

The executor's Runner interface deliberately lacks the variadic RunOptions on
runner.Runner.Run. A tiny forwarding adapter mirrors the released upstream
defaultRunner; it does not replace either framework. Per-execution in-memory
sessions avoid retaining conversations between requests.

Client factory defaults are not adequate: upstream enables JSON-RPC and REST,
not gRPC. We register only the chosen validated interface, explicitly enable
the corresponding official binding, disable gRPC retries/service configuration,
and never replace a failed dispatch with a second transport.

All three routers invoke shared typed decision/policy and official A2A
delegation operations rather than using a generative router or remoteagent's
streaming conversion. This preserves explicit task-state and error handling
and lets REST return routing metadata without parsing model-generated prose.

The compatibility spike now also exercises the lab application contract on both
bindings: `request_id`, `agent_id` and `message` in each direction. The shared
`internal/contract` codec uses generated `contractpb` messages as binary A2A raw
parts for gRPC and tagged JSON objects as A2A data parts for JSON-RPC. ADK's
supported part converters adapt those payloads to and from agent text; A2A
envelopes and services remain the official SDK's types. Invalid input is rejected
before agent execution, and the caller checks response correlation.
