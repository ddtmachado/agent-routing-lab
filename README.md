# Agent routing lab

A local-first **Go learning lab** for routing one request to one agent through
an explicit, bounded workflow. Compare custom Go, Google ADK, and Microsoft
Agent Framework for Go (MAF) without changing the routing policy or A2A contract.

**Educational, not production-ready.** The default classifier is a keyword mock,
and specialist answers are fixed text. No credentials, cloud provisioning, or
paid inference are needed for the offline demo.

## What you can explore

- Separate workflow scheduling, classification, and remote agent execution.
- Keep policy and small application interfaces independent of workflow SDKs.
- Use official A2A types over gRPC and HTTP/JSON-RPC with a shared application contract.
- Handle fallback, deadlines, cancellation, and ambiguous failures without replaying execution.

```mermaid
flowchart LR
    REST["POST /v1/messages"] --> Workflow["Workflow: Go / ADK / MAF"]
    Workflow --> Decision["Classify once: mock / opt-in Azure"]
    Decision --> Policy["Validate decision and apply fallback policy"]
    Policy --> A2A["Dispatch at most once: A2A gRPC / JSON-RPC"]
    A2A --> Specialist["Selected ADK sample service"]
    Specialist --> Answer["Fixed educational answer"]
```

These are three separate choices, not three competing implementations of an LLM:

| Layer | Choices | Default |
|---|---|---|
| Workflow runtime | Custom Go, Google ADK, Microsoft Agent Framework | Go |
| Classifier | Keyword mock, opt-in Azure Microsoft Decision | Mock |
| Specialist execution | Three curated services using ADK and official A2A | Fixed responses |

MAF uses the official **public-preview** Go SDK. All runtimes share the same
policy and delegation code. Selecting Go does not remove SDK dependencies:
this is one Go module, the orchestrator includes all runtime adapters, and
the sample services still use ADK.

## Quick start

Install **Go 1.26.12 or newer** and Git. Go 1.27.5 is the tested local toolchain.
Prefer the latest security-patched supported Go release. First builds download
the pinned dependencies. Ports **8080-8083 and 9081** must be free.

Clone the repository, then choose your platform:

```text
git clone https://github.com/ddtmachado/agent-routing-lab.git
cd agent-routing-lab
```

**Windows PowerShell**

```powershell
go mod download
.\scripts\demo.ps1
```

**Linux** additionally requires Bash, curl, and Python 3:

```bash
go mod download
bash scripts/demo.sh
```

The script builds and starts four local processes and streams their logs.
**Ctrl+C** stops only the children it owns. If PowerShell execution is blocked
by organizational policy, use the [manual commands](docs/reference.md#windows-powershell-quick-start);
do not bypass the policy.

In another terminal, send a request:

```powershell
$body = @{ message = "Go error handling" } | ConvertTo-Json
Invoke-RestMethod http://127.0.0.1:8080/v1/messages -Method Post `
  -ContentType application/json -Body $body | ConvertTo-Json -Depth 8
```

Or on Linux:

```bash
curl --fail-with-body http://127.0.0.1:8080/v1/messages \
  -H 'Content-Type: application/json' -d '{"message":"Go error handling"}'
```

The response includes the following fields (abridged; the request ID varies):

```json
{
  "request_id": "...",
  "agent_id": "go",
  "transport": "GRPC",
  "answer": "Curated Go help: pass context.Context explicitly, check errors, keep interfaces small, and use gofmt and table-driven tests. This demo does not generate an answer to arbitrary Go questions."
}
```

The full response also includes `routing` metadata. Try `"Explain architecture"`
for JSON-RPC, `"Tell me a recipe"` for out-of-scope fallback, and
`"ambiguous Go request"` for low-confidence fallback. These are deterministic
fixtures, not evidence of model accuracy.

## Compare workflow runtimes

Set `LAB_ORCHESTRATION_RUNTIME` to `go`, `adk`, or `maf`. Classification remains
offline unless you explicitly select and configure Azure.

```powershell
$env:LAB_ORCHESTRATION_RUNTIME = "adk"
.\scripts\demo.ps1 -Smoke
Remove-Item Env:\LAB_ORCHESTRATION_RUNTIME
```

```bash
LAB_ORCHESTRATION_RUNTIME=maf bash scripts/demo.sh --smoke
```

Smoke mode exits after checking both transports and both fallback cases. It
requires the offline profile and mock backend and makes no paid calls.

## Read the code

| Path | Responsibility |
|---|---|
| `cmd` | Orchestrator and sample-agent entry points |
| `internal/workflow` | Shared operations and Go/ADK/MAF scheduling adapters |
| `internal/routing` | Classifier contracts, policy, mock and Azure adapters |
| `internal/delegation` | Validated discovery and bounded official A2A execution |
| `internal/contract` | JSON/Protobuf application payloads and correlation |
| `internal/demo` | Fixed-response ADK specialist services |
| `configs`, `prompts`, `scripts` | Local profiles, routing instructions, demo helpers |

## Boundaries that matter

This is **not an Internet-ready service**: no inbound authentication, durable
tasks, recovery, idempotency guarantee, or production hardening. Demo task
storage is in memory without retention eviction. Keep it local and restart
long-running demos. TLS alone does not make it safe to expose publicly.

Only valid out-of-scope or low-confidence decisions select fallback. Classifier
and specialist failures are errors, never silent mock substitution or a second
dispatch. An ambiguously sent execution is not retried on another transport.
Cancellation acknowledgement does not prove remote execution stopped.

Azure routing is an [explicit opt-in](docs/reference.md#azure-microsoft-decision-explicit-opt-in)
that requires an existing deployment and permissions and **can incur charges**.
It classifies requests; it does not turn the sample specialists into generative agents.

## Reference and contribution

- [Usage, configuration, REST/A2A contracts, Azure setup, and troubleshooting](docs/reference.md)
- [Compatibility baseline](docs/baseline.md) and [verification record](docs/validation.md)
- [Contributing and verification commands](CONTRIBUTING.md)
- [Security limitations and reporting](SECURITY.md)

The repository remains private pending ownership and publication clearance.
MIT is the intended license, but **no license has been granted yet**. Confirm
rights, attribution, and approval before redistributing.
