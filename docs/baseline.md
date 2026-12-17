# Released compatibility baseline

Tested on Windows amd64 with Go 1.27.4; module minimum Go 1.26.10.
Pinned Google ADK v2.9.2 and official a2a-go/v2 v2.8.0 (ADK's own
v2 dependency), implementing A2A protocol 1.0. No legacy A2A types are used.

`go test ./internal/demo -run TestReleasedBaselineBothBindings -count=1`
compiled and passed an actual custom ADK orchestration agent calling a curated
ADK executor through official gRPC and JSON-RPC bindings. No model credentials.
The same test remains as a repeatable compatibility spike.

The executor's Runner interface deliberately lacks the variadic RunOptions on
runner.Runner.Run. A tiny forwarding adapter mirrors the released upstream
defaultRunner; it does not replace either framework. Per-execution in-memory
sessions avoid retaining conversations between requests.

Client factory defaults are not adequate: upstream enables JSON-RPC and REST,
not gRPC. We register only the chosen validated interface, explicitly enable
the corresponding official binding, disable gRPC retries/service configuration,
and never replace a failed dispatch with a second transport.

The custom ADK router invokes the typed decision adapter then the official
A2A client directly rather than using a generative router or remoteagent's
streaming conversion. This preserves explicit task-state and error handling
and lets REST return routing metadata without parsing model-generated prose.

The compatibility spike now also exercises the lab application contract on both
bindings: `request_id`, `agent_id` and `message` in each direction. The shared
`internal/contract` codec uses generated `contractpb` messages as binary A2A raw
parts for gRPC and tagged JSON objects as A2A data parts for JSON-RPC. ADK's
supported part converters adapt those payloads to and from agent text; A2A
envelopes and services remain the official SDK's types. Invalid input is rejected
before agent execution, and the caller checks response correlation.
