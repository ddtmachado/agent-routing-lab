# Usage and protocol reference

Start with the [learning overview and quick start](../README.md). All commands
below run from the repository root.

Private, local-first Go learning MVP: **REST -> explicit workflow -> typed
decision -> one A2A agent -> final text**. No autonomous planner, second model
rerouting, cloud provisioning, or paid inference by default.

The orchestrator defaults to a custom Go workflow, with Google ADK and Microsoft
Agent Framework for Go (MAF) selectable as real workflow runtimes. Shared Go
policy and delegation enforce the same single decision and single dispatch in
each runtime. All three specialist sample services still run curated responses
through real ADK executors. The offline router is an explicitly labeled keyword mock, **not an
optimized SLM**. Azure Microsoft Decision is the configurable real classifier;
it never generates specialist answers. The sample answers are fixed educational
text, not reasoning or arbitrary question answering.

## Workflow runtime selection

Workflow scheduling and classification are independent:

| Setting | Values | Default |
|---|---|---|
| `orchestration.runtime` / `LAB_ORCHESTRATION_RUNTIME` | `go`, `adk`, `maf` | `go` |
| `routing.backend` / `LAB_ROUTING_BACKEND` | `mock`, `azure` | `mock` |

Existing configuration without an orchestration section now selects **Go**.
Set the runtime to `adk` to retain the previous execution mechanism. `go` means
framework-free orchestration, not a new rules-based classifier. No runtime adds
model calls or changes the specialist agent implementation. Unknown values fail
startup; execution failures never select another runtime or classifier.

```powershell
$env:LAB_ORCHESTRATION_RUNTIME = "adk" # or "go", "maf"
.\scripts\demo.ps1 -Smoke
Remove-Item Env:\LAB_ORCHESTRATION_RUNTIME
```

On Linux, use `LAB_ORCHESTRATION_RUNTIME=maf bash scripts/demo.sh --smoke`.
Both smoke commands remain offline regardless of the runtime.

The neutral operations live in `internal\workflow`; `purego`, `adk`, and `maf`
subpackages implement scheduling. REST consumes a small runner interface.
`internal\routing` owns classifier contracts/policy, with separate `mock` and
`azure` adapters; `internal\delegation` owns the shared official A2A execution.
SDK types do not appear in the application interfaces.

MAF uses the official [Go SDK v0.4.0](https://github.com/microsoft/agent-framework-go/releases/tag/v0.4.0),
which is **public preview**. Its fixed two-node workflow runs locally with no
checkpointing, retries, or model-driven tools. ADK uses a custom agent and
ephemeral per-request session. All runtime state is request-local.

These are packages in **one Go module**, not independently versioned plugins.
The custom Go core does not import either workflow SDK, but the selectable
orchestrator binary includes both, and ADK remains in the sample services.
Selecting Go does not remove SDK downloads or isolate dependency versions.

## Windows PowerShell quick start

Install Go **1.26.12 or newer** and Git. The tested local toolchain is Go 1.27.5.
Go downloads pinned dependencies on first build; no Google or Azure credentials
are needed for the offline profile.

```powershell
git clone https://github.com/ddtmachado/agent-routing-lab.git
Set-Location .\agent-routing-lab
go mod download
.\scripts\demo.ps1
```

The script builds and starts exactly four local processes, checks readiness,
and keeps them running until Ctrl+C. It stops only the process IDs it owns.
Ports 8080..8083 and 9081 must be free. Logs stream directly to the current
terminal; stdout and stderr are inherited, not split into files.
If script execution is disallowed by your policy, use the manual commands below;
do not bypass an organization policy.

In another PowerShell terminal:

```powershell
$body = @{ message = "Go error handling" } | ConvertTo-Json
Invoke-RestMethod http://127.0.0.1:8080/v1/messages -Method Post `
  -ContentType application/json -Body $body | ConvertTo-Json -Depth 8
```

Try `"Explain architecture"` (JSON-RPC), `"Tell me a recipe"` (out-of-scope
fallback), and `"ambiguous Go request"` (low-confidence fallback).
The Go agent advertises JSON-RPC first and gRPC second; client policy still
selects gRPC. The architecture and general agents advertise JSON-RPC only.

For four independent terminals, instead of the script:

```powershell
go run .\cmd\sample-agent -role go -http 127.0.0.1:8081 -grpc 127.0.0.1:9081
go run .\cmd\sample-agent -role architecture -http 127.0.0.1:8082
go run .\cmd\sample-agent -role general -http 127.0.0.1:8083
go run .\cmd\orchestrator -config .\configs\offline.yaml
```

Run each command in its own terminal, starting the agents before the orchestrator.
An unreachable or invalid card prevents startup; configuration is not partially
accepted. `GET /healthz` returns 204 once initialization completed; it is not a
continuous downstream health check.

## Linux quick start

Install Go **1.26.12 or newer**, Git, Bash, curl, and Python 3 (used for port
checks and JSON smoke assertions). From the repository root:

```bash
go mod download
bash scripts/demo.sh
```

Like the PowerShell script, this builds and starts four local processes,
checks readiness, streams logs to the current terminal, and stops only its own children on
Ctrl+C, SIGTERM, or failure. Ports 8080..8083 and 9081 must be free.
Both Go commands handle SIGINT and SIGTERM for shutdown.

```bash
curl --fail-with-body http://127.0.0.1:8080/v1/messages \
  -H 'Content-Type: application/json' -d '{"message":"Go error handling"}'
bash scripts/demo.sh --smoke
```

The smoke command exits after checking both transports and both fallback cases,
and requires the offline profile and mock backend; it makes no paid calls.
To explicitly select an Azure profile after configuring credentials and
deployment settings below, use `bash scripts/demo.sh --config configs/azure.yaml`.
Configuration paths with spaces are supported.

## REST and failure contract

`POST /v1/messages`, `Content-Type: application/json`, body:

```json
{"message":"Go error handling"}
```

Successful responses contain `request_id`, `agent_id`, `transport`, `answer`,
and `routing`. Routing contains `backend`, the original classifier `label`,
actual `probabilities`, the backend `model`, optional actual `confidence`,
and `fallback_reason` only when policy applied fallback. Mock scores are
deterministic fixtures, never claimed to be measured confidence. The
`X-Request-ID` header matches the generated response ID.

Errors have `{"request_id":"...","error":{"code":"..."}}`; they never include
upstream bodies, prompts, credentials, or hidden reasoning.

| HTTP | Meaning |
|---|---|
| 400 / 413 / 415 | Invalid JSON, empty/unknown fields, oversized body, unsupported media type |
| 408 | Caller cancellation observed |
| 503 | Ingress concurrency bound reached; no classifier or dispatch started |
| 502 | Classifier auth/contract/infrastructure failure, agent failure, unsupported output or invalid task |
| 504 | Deadline exceeded or bounded task polling exhausted |
| 500 | Unexpected internal workflow construction/execution failure |

Failed, canceled, rejected, input-required and auth-required tasks have distinct
`agent_*` codes. They are **not successful answers**. Direct final agent messages,
completed task artifacts, or a completed task's final status message are
accepted when they contain one valid application response object (see below).
Missing, empty, malformed or incorrectly correlated output is rejected; history
is not mistaken for a final answer. No streaming or conversation continuation is
exposed.

Only a valid out-of-scope decision or a top probability below the threshold
dispatches to the configured general fallback, once. Unknown labels, malformed
scores, classifier auth/timeouts, and specialist failures are errors, never
fallback triggers. Fallback failure is an error, not recursive rerouting.

## Orchestrator-to-agent application contract

The public REST input above stays unchanged. After routing, the orchestrator
creates a **request with exactly two correlation fields plus the message**:

```json
{"request_id":"generated-rest-request-id","agent_id":"go","message":"Go error handling"}
```

The agent returns a **response object with the same three fields**:

```json
{"request_id":"generated-rest-request-id","agent_id":"go","message":"Curated Go help: ..."}
```

`request_id` is the same ID returned by REST and its `X-Request-ID` header;
`agent_id` is the selected agent, including `general` when fallback applies.
Both fields must be nonblank UTF-8 strings of at most 128 bytes. The message
must be nonblank UTF-8, and the encoded application payload is bounded to 1 MiB
(the complete transport response has its own 1 MiB bound). The agent checks its
destination ID before running ADK. The orchestrator validates both echoed IDs
and the selected representation before accepting an answer. Missing fields,
wrong JSON types, malformed Protobuf and mismatched responses are errors, never
reasons to resend on another transport.

**A2A still owns the envelope, RPC methods and task lifecycle.** We do not copy
its protocol types or add an unrelated RPC service:

| | gRPC | HTTP/JSON-RPC |
|---|---|---|
| Application definition | `internal\contract\contract.proto`, versioned `lab.contract.v1` package | `Request` / `Response` Go structs with `json` tags in `internal\contract` |
| Shared resources | Generated `internal\contract\contractpb` messages, used by both client and agent through the shared codec | The same tagged Go objects and runtime validation on both sides |
| Actual A2A payload | One raw-byte part, `application/x-protobuf`; binary `proto.Marshal` / `proto.Unmarshal`, **not JSON inside gRPC** | One structured-data part, `application/json`, nested in the official JSON-RPC request / task artifact |
| Benefits | Generated typed accessors and numbered wire fields; binary payload avoids JSON field names and escaping | Readable payloads, ordinary HTTP tooling, no application code-generation step |
| Costs | Compiler/plugin and regeneration required; binary payload needs schema-aware inspection; HTTP/2-capable infrastructure | Field names and escaping add wire overhead; JSON tags are not a schema shared with other languages; shape/type errors are detected at runtime |
| Evolution | Add fields with new numbers; never reuse deleted numbers or change existing wire types; regenerate consumers | Keep existing tag names and types stable; additive unknown fields are ignored by these decoders |

Generated types do **not** make a proto3 field required: both transports still
need application validation. Binary wire compatibility, JSON compatibility,
generated Go source compatibility and semantic compatibility are separate
concerns. Unknown additive fields are accepted, but missing existing fields
and changed meanings are not automatically compatible. Neither binding alone
guarantees lower end-to-end latency: this demo also includes workflow execution, task
storage and polling.

Sample Agent Cards now advertise these application media types rather than
`text/plain`; a text-only external agent is not compatible with this contract.
The ADK converters unwrap the input message into text and wrap the curated
answer back into the response contract. Discovery, deadline propagation,
bounded polling and the no-replay policy are unchanged.

Generated Go is checked in, so normal builds need no Protobuf tools. To
regenerate from the repository root in PowerShell, install
[protoc 33.2](https://github.com/protocolbuffers/protobuf/releases/tag/v33.2)
(which reports `libprotoc 33.2`) on PATH, then use the pinned Go plugin:

```powershell
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
$env:PATH = "$(go env GOPATH)\bin;$env:PATH"
protoc --go_out=. --go_opt=module=github.com/ddtmachado/agent-routing-lab `
  .\internal\contract\contract.proto
```

The generated header records the compiler as `v6.33.2`. Client/server service
stubs remain supplied by the official A2A SDK; this proto deliberately defines
only the lab's application messages.

## Configuration and trust

Viper loads **defaults < YAML < explicitly bound `LAB_*` environment variables**.
`-config` selects a file, not a mutable global Viper instance. No hot reload:
restart after editing prompts, criteria, endpoints or environment variables.
Prompt/TLS file paths are relative to the YAML file.

Edit `configs\offline.yaml` or `configs\azure.yaml`:

| Settings | Purpose / accepted bounds |
|---|---|
| `orchestration.runtime` | Workflow scheduler: `go` (default), `adk`, or `maf`; independent of classifier |
| `server.listen`, `tls_cert`, `tls_key` | Listener and optional certificate/key; TLS required outside explicit numeric-loopback development |
| `server.timeout` | Whole REST workflow, 1s..1m; default 15s |
| `server.max_body` | JSON request bytes, 128..65,536; default 16,384; leaves room for A2A framing/escaping under the 1 MiB transport bound |
| `server.max_in_flight` | Concurrent workflows, 1..256; default 32 |
| `routing.backend` | Explicit `mock` or `azure`, never automatic substitution |
| `routing.prompt_file` | Required nonempty instruction file, maximum 32 KiB |
| `routing.fallback`, `threshold` | Configured fallback ID and top-probability threshold 0..1; example 0.65 **is not calibrated** |
| `routing.endpoint`, `deployment` | Azure HTTPS resource origin and deployment name |
| `routing.timeout` | Inference deadline, 1ms..1m, bounded by the request deadline |
| `agents` | 3..16 unique roles, including the fallback; ID and description required |
| `agents[].card` | Exact trusted Agent Card URL; no user-supplied discovery URLs |
| `agents[].destinations` | 1..8 exact allowed advertised URLs |
| `agents[].timeout` | Total send/poll deadline, 1ms..1m |
| `agents[].poll_interval`, `max_polls` | 1ms..1s, 1..100 polls |
| `agents[].bearer_env` | Optional name of a set environment variable containing an outbound bearer token; TLS required for card and all destinations |

Scalar env keys include `LAB_ORCHESTRATION_RUNTIME`, `LAB_DEVELOPMENT`, `LAB_SERVER_LISTEN`,
`LAB_SERVER_TIMEOUT`, `LAB_SERVER_MAX_BODY`, `LAB_SERVER_MAX_IN_FLIGHT`,
`LAB_SERVER_TLS_CERT`, `LAB_SERVER_TLS_KEY`, and `LAB_ROUTING_BACKEND`,
`LAB_ROUTING_PROMPT_FILE`, `LAB_ROUTING_FALLBACK`, `LAB_ROUTING_THRESHOLD`,
`LAB_ROUTING_ENDPOINT`, `LAB_ROUTING_DEPLOYMENT`, `LAB_ROUTING_TIMEOUT`.
Keep agent arrays in YAML. Unknown YAML fields, invalid IDs, inconsistent TLS,
missing fallback, unsafe endpoints and invalid numeric bounds fail startup.
The mock's fixed keyword vocabulary is for the demo `go` and `architecture`
roles, not arbitrary renamed role classification.

Cards must advertise compatible application media types and A2A 1.0; required unknown extensions
are rejected. Every advertised target is checked against the exact allowlist,
including interfaces not chosen. Redirects are disabled for discovery and
execution. gRPC URLs in configuration/cards use `grpc://host:port` or
`grpcs://host:port`; these are normalized to official SDK gRPC targets after
validation. Normal TLS certificate verification remains enabled.

Bearer authentication is supported only when the card's requirement can be
satisfied by an HTTP Bearer scheme without OAuth scopes. Unsupported schemes
are rejected, not ignored. The demo servers are unauthenticated. Custom CAs
must be trusted by the OS; insecure certificate bypass is intentionally absent.
Outbound bearer tokens are startup snapshots: rotate and restart. Azure Entra
credentials handle their own token reuse/refresh separately.

**A2A is a protocol, not a synonym for gRPC.** Its official Go SDK supplies
messages, task lifecycle, JSON encoding, Protobuf conversion and both bindings.
We register one selected interface; no failed execution is replayed over another
transport. SDK execution retries are absent; gRPC configured retries and remote
service-config retries are disabled. Transport-transparent attempts known not
to have reached server application logic may still occur below that boundary.
An ambiguous send error has unknown remote outcome and is never resent.
Known nonterminal tasks are polled within the same request; on deadline/poll
exhaustion cancellation is attempted with a separate 500ms cleanup budget.
Acknowledgement is **not proof** that remote execution stopped. When no task ID
was received, cancellation is impossible.

These are conservative learning limits, not capacity guarantees. The default
agent polling budget is about 4 seconds within an 8-second total agent deadline,
also bounded by the remaining REST deadline. Discovery occurs once at startup.
HTTP/gRPC responses are bounded to 1 MiB. Zerolog writes timestamped JSON logs
to stdout at info level and above. Structured logs contain generated
request IDs, selected role/binding, phase durations and safe error codes, never
request bodies, routing prompts or secrets. Full OpenTelemetry is deferred.

Routing and delegation expose package-owned sentinel errors for `errors.Is`.
Wrapped underlying causes remain available to `errors.Is` and `errors.As`.
The REST boundary maps known errors to stable public codes and HTTP statuses;
unknown errors return `internal_error` (500), never underlying error details.

## Azure Microsoft Decision (explicit opt-in)

Follow the current [official Microsoft Decision documentation](https://learn.microsoft.com/en-us/azure/foundry/foundry-models/how-to/use-foundry-models-microsoft-decision).
An existing accessible Microsoft-Decision-1.1 deployment and appropriate Entra
permissions are required. No subscription/resources are created here.

```powershell
az login
$env:LAB_ROUTING_ENDPOINT = "https://YOUR-RESOURCE.services.ai.azure.com"
$env:LAB_ROUTING_DEPLOYMENT = "YOUR-DEPLOYMENT-NAME"
.\scripts\demo.ps1 -Config configs\azure.yaml
```

The official Azure Identity `DefaultAzureCredential` uses supported developer,
workload or managed identity credentials. The app's Microsoft Office account
connection is unrelated. Scope: `https://cognitiveservices.azure.com/.default`.
The reusable credential caches tokens. No token or key is stored in YAML.

The direct REST adapter sends one `choice` question named `route` with
configurable instructions/criteria, plus `out_of_scope`, to
`/providers/microsoft/v1/systemone`. `model` is the deployment name.
It validates `answers.route.type`, `choice` and finite known-label
`probabilities`, their approximate total, and the selected maximum.
It returns only actual model metadata/scores. This is not ADK's text-generation
model interface. There is no inference retry or offline substitution.

**Azure calls can incur usage charges.** No paid calls run in default tests or CI.
To explicitly run one live contract smoke:

```powershell
$env:LAB_AZURE_SMOKE = "1"
go test .\internal\routing -run TestAzureLiveOptIn -v -count=1
Remove-Item Env:\LAB_AZURE_SMOKE
```

The wire contract is covered offline against an HTTP fixture aligned with
current Microsoft documentation and its referenced Jev/TypeSafe answer schema.
Live Azure availability, deployment access and model quality still require
your own opt-in run and representative labeled evaluation.

## Verification and learning measurements

Linting uses [golangci-lint](https://golangci-lint.run/docs/welcome/install/local/)
**v2.16.0**, pinned in CI. Install the matching release binary for your OS and
add it to `PATH`. The v2 `.golangci.yml` uses the standard defaults
(errcheck, govet, ineffassign, staticcheck, and unused), plus ireturn, modernize,
noctx, tagalign, testpackage, wsl_v5, whitespace, iface, and canonicalheader.
Tests use external packages except focused white-box cases in
`*_internal_test.go`, following testpackage's default convention. Narrow
`ireturn` exceptions retain the SDK-required method signatures and the
backend-selection factory. The enabled `gofmt` formatter checks Go formatting; run
`golangci-lint run --fix` to apply formatting and supported lint fixes.

```powershell
golangci-lint run
go test ./... -count=1
go vet ./...
go build ./cmd/...
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
gofmt -l cmd internal
.\scripts\demo.ps1 -Smoke
go test .\internal\routing -run TestOfflineFixtureEvaluation -v -count=1
go test .\internal\workflow -run '^$' -bench '^BenchmarkRuntimes$' -benchmem -count=5
go test .\internal\orchestrator -run '^$' -bench BenchmarkBothTransports -benchtime=10x
```

On Linux, `bash scripts/verify.sh` checks formatting, shell syntax, lint, vet,
tests, builds, and the offline four-process smoke. To additionally run the race
detector, use `go test -race ./... -count=1` with cgo and a compatible C compiler.

Tests use actual local gRPC/JSON-RPC servers for preference, JSON-only
selection and ambiguous-failure non-replay; they exercise REST -> each selected
runtime -> decision -> A2A -> ADK specialist, fallback policy, classifier contracts, task
lifecycle, deadlines, cancellation, input validation and configuration.
Shared conformance tests assert classification/dispatch counts, failure identity,
fallback behavior, per-request state isolation, and offline Azure classification
across Go, ADK, and MAF. Runtime identity is logged separately; REST routing
metadata continues to describe the classifier.
The small labeled fixture measures mock routing accuracy, non-fallback coverage
and elapsed time; it does not demonstrate real model accuracy.
`BenchmarkRuntimes` compares `go`, `adk`, and `maf` with the same keyword
classifier, policy, request, and in-memory echo dispatcher. It reports time and
allocations per operation, including per-request SDK setup and cleanup, with
phase logging disabled. It excludes configuration loading, REST, network/A2A
transport, specialist execution, and paid inference, so it measures local
workflow overhead rather than end-to-end latency.
`BenchmarkBothTransports` runs identical curated work on both bindings; timings are host-specific and
include polling/scheduling effects. No gRPC speedup is promised.

GitHub Actions runs pinned govulncheck and golangci-lint, Windows/native and Linux shell smoke for all
three runtimes, plus
Linux tests with `-race`.
Local `go test -race ./...` requires cgo and a compatible C compiler; stock
Windows installations may lack them. A skipped local race check is not a pass.
See [baseline](baseline.md) for pinned framework evidence.

## Limitations and troubleshooting

This is **not Internet-ready**: no inbound API authentication, durable execution,
task recovery, UI, automatic cloud deployment or public-service hardening.
REST requests have independent workflow state (ephemeral sessions for ADK). A2A demo task records are
in-memory for polling and disappear at process restart; the SDK's demo task
store has no retention eviction, so restart long-running demos rather than use
them as an unbounded production service. No cross-request conversation history
is used by the orchestrator. Retrying REST manually can start a new execution;
the public endpoint makes no idempotency guarantee.

If startup fails, check YAML fields, prompt paths, agent readiness and exact
card URLs/destinations. A card advertising gRPC without actually serving it
causes an execution error, not JSON-RPC failover. If Azure returns 401/403,
check Entra credentials and deployment permissions; 404 usually means wrong
resource/path, 422 a deployment/contract mismatch, and 429 quota. Resolve the
upstream issue or explicitly select mock; the program never hides it.
Check request-correlated logs without enabling sensitive body logging.

The repository remains private. MIT is the intended license, but no license has
been granted and public release is not approved. Review attribution, sample-data
provenance and relevant ownership requirements before sharing. Required pre-code guidance references are in
[repository instructions](../.github/copilot-instructions.md).

## Later roadmap (not implemented)

OpenTelemetry first -> fixed sequential steps -> bounded conditional steps ->
independent fanout/aggregation -> generative and heterogeneous agents ->
sanitized replay/evaluation -> durability and deployment only when needed.
