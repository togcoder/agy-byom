# agy-byom

Local loopback gateway and Antigravity control plane that routes Antigravity requests to user-configured external and local model providers while preserving native Google OAuth passthrough.

## Language

### Cost & Telemetry

**Reference API Equivalent**:
An illustrative benchmark valuation of routed token volume priced against standard Anthropic Claude rates, used to show relative savings.
_Avoid_: Estimated API value, actual bill, invoice

**Configured Estimated Cost**:
An approximate spend calculated from user-configured or provider-advertised per-million-token rates covering uncached input, output, cache reads, and cache creation; missing pricing means unpriced rather than free.
_Avoid_: Invoice, actual cost, reference value

### Context & Routing

**Compaction**:
A session-summarization turn issued by Antigravity to condense a long conversation into a continuation summary, kept on the active model with configurable reasoning effort and prompt-cache writes skipped.
_Avoid_: Context trimming, background utility

**Background Utility Request**:
A small, tool-free, one-shot helper request (such as title generation or quick side questions) eligible to be routed to a fast background model with minimal effort and prompt-cache writes skipped.
_Avoid_: Compaction, interactive turn

**Context Trimming**:
An opt-in gateway safeguard that drops older atomic conversation turns before dispatch so a request fits within a target model's context window.
_Avoid_: Compaction, summarization

### Fallback & Provider Pools

**Hidden Model**:
A configured model that stays routable as a fallback, tier or subagent target but is left out of the Antigravity model picker and discovery lists.
_Avoid_: Disabled model, private model

**Fallback Policy**:
The operator-controlled rule for which failed upstream outcomes move a request onto the next target; transient and capacity failures always qualify, and extra statuses can be added on top.
_Avoid_: Retry policy, failover list

**Fallback Pool**:
A named set of provider/model refs (`routing.fallbackPools`) that fail over only among themselves unless the pool is not isolated.

**Payload Error**:
An upstream rejection caused by the request itself rather than the target, so every target on the same endpoint would reject it identically.
_Avoid_: Client error, bad key

**Fallback Storm**:
A cascade where one **Payload Error** is retried across every key and model in a fallback list, burning quota and breaker health without ever succeeding.
_Avoid_: Retry loop

**Outbound Proxy**:
An operator-configured proxy that carries the gateway's provider and account sign-in traffic to upstreams, and never loopback targets.
_Avoid_: System proxy, gateway proxy

### Antigravity Integration

**Env Hook**:
A generated shell snippet that exposes the gateway endpoint to Antigravity processes only while they resolve their launch environment, and scrubs it from ordinary child shells.
_Avoid_: Global environment variables, shell wrapper

### Reasoning & Replay

**Replay Cache**:
A bounded, in-memory, server-side store that retains provider reasoning artifacts (such as cryptographic signatures or scoped reasoning text) and small per-endpoint capability facts across turns, without emitting synthetic signatures onto the Antigravity wire.
_Avoid_: Prompt cache, conversation history

**Preserve Reasoning**:
An opt-in per-model behavior on OpenAI-compatible endpoints that forwards prior assistant reasoning back across multi-turn conversations, covering both tool-calling turns and plain assistant replies.
_Avoid_: Forced thinking, thought signature

### Credentials & Transfer

**Same-Origin Credential Binding**:
The rule that masked or omitted provider secrets are restored from saved configuration only when the target provider endpoint remains on the exact same canonical scheme, host, and effective port.
_Avoid_: Key reuse, wildcard secret restore
