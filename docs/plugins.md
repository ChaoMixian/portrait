# Network-native plugins

Portrait is a decentralized mesh. A plugin is a network application; node
processes are its executors, not independent applications joined by a UI.

## Architecture invariants

- Signed deployment declarations converge through the existing CRDT. Every
  node reconciles its eligibility; there is no central management server.
- Declarations pin immutable package digests. Packages can be obtained from
  peers holding them. Installation alone never executes a package.
- Install, update, enable, disable and uninstall are network-wide operations.
  Unsupported platforms retain code and pages while skipping execution.
- Resources have namespaced IDs and an explicit owning executor. The host
  routes queries and operations; plugin pages never maintain peer lists.
- Observations include timestamps and freshness. Samples and streams are
  not persisted in the topology CRDT. Offline owners are not silently replaced.
- Operations use caller-supplied task IDs. An interrupted task is indeterminate,
  not safe to repeat. No exactly-once or automatic failover claim is made.
- Built-ins and external plugins use the same manifest, SDK and lifecycle.
  Only the composition root knows the bundled package catalog.
- Bun runs trusted code with the node account's OS permissions. Plugin API
  credentials are instance-scoped, not mesh identity credentials.
- Plugin shutdown owns its resources and child processes. Web page lifetime
  is independent from executor lifetime.

## Delivery sequence

1. Package validation, immutable storage, signed deployment declarations.
2. Bun supervision, local resource and operation protocol, public SDK.
3. Mesh package exchange and network resource queries/subscriptions.
4. Generic plugin administration, iframe host and monitor built-in.
5. Replication, partition, restart, failure and boundary tests.

The first resource owner is fixed to its node. Automatic failover, VM migration,
file synchronization conflict resolution and marketplace trust require their
own domain semantics; they must not be simulated by retrying operations.

## Compatibility

Deployment CRDT entries require plugin-capable peers. Upgrade every member
before publishing deployments; older peers reject unknown entry kinds.
Built-in packages are bundled into every Portrait artifact and exposed in the
plugin catalog. Neither the network creator nor a joining member creates
deployment intent for them. A user explicitly installs a built-in before any
node executes it. Explicit deployments, including disabled ones and pinned
older package versions, always take precedence.

Bun is pinned to 1.4.5. Desktop bundles carry the official compressed archive
instead of an inflated executable. On the first backend-plugin start, Portrait
verifies the archive digest and extracts Bun into the node data directory.
Development may set PORTRAIT_BUN. A bare binary without Bun keeps serving the
mesh and reports plugin execution as unavailable.

## Current protocol (v1)

### Packages and deployment

A ZIP contains portrait.plugin.json and all runtime assets/dependencies. The
manifest identifies id, name, version, build, api (1), an optional Bun entry, an
optional self-contained HTML page, os/arch selectors, resourceTypes,
permissions, local Requires dependencies and an optional configSchema.
Manifest field names use lower camel case; the dependency field is requires.
Build is a required positive integer no greater than 2147483647. Version is the
human-readable semantic label; build is the only value used to order releases.

Import validates paths, duplicate/case-colliding entries, special files, API
compatibility, the required build and size limits before atomic installation.
Both compressed and expanded packages are limited to 32 MiB and 2,048 entries.
Runtime installation never runs npm lifecycle scripts. Dependencies must be bundled or vendored.
Executable mode bits in uploaded archives are preserved for native helpers.

Release identity has three separate parts. Version describes the release to
people, build provides monotonic upgrade ordering, and digest identifies exact
bytes. A built-in candidate is offered as an update only when its build is
greater than the installed package's build. Equal builds never trigger an
update, even when their digests differ. A package without a build is invalid
and cannot be installed, loaded or transferred. External packages are updated
by explicitly importing and deploying another package; cached package order
never creates an update candidate.

A deployment pins a digest, enabled/removed state and configuration object.
Installing, updating, enabling, disabling and uninstalling are network-wide.
Every member caches the application, including offline, paused and unsupported
members, so any member can later serve its code and page.
Uninstall publishes removed intent; every matching executor stops on convergence.
Package caches and user data are retained for reinstalls and rollback.
Configuration is replicated to network members and is not a secret store.

Platform and architecture declarations never prevent a member from caching or
hosting an application. A matching member executes it; an unsupported member
reports `unsupported`, skips Bun startup, and remains a valid management,
package-serving and page-viewing entry point. Missing Bun is reported
separately as `unavailable`.

A single signed LWW register holds each plugin's deployment. Concurrent edits
converge by HLC and author ID using the existing topology rules; fields are not
independently merged. No member seeds built-ins implicitly. Any member can
publish deployment intent after the package is available.

Executors fetch missing packages from reachable peers and verify the exact
SHA-256 digest before installation. The importer need not remain online once
another peer has the package. If no holder is reachable, intent remains pending.
Automatic data replication is not inferred from code deployment.

### Lifecycle

States are pending, starting, active, backoff, failed, unavailable, unsupported
disabled and uninstalled. Unsupported OS/architecture or a missing/incompatible Bun never
stops Mesh. Backend-free pages do not start Bun. Local dependency consumers are
stopped before providers and remain pending until their providers are active.
Remote outages do not become local process dependencies.

Readiness has a 10-second deadline. Health is checked every 5 seconds. Failed
executors use bounded exponential restart backoff. Stop requests graceful
shutdown on Unix and then kills the process group after a bounded grace period;
Windows uses suspended startup, Job Object assignment and kill-on-close so
helpers cannot start outside the managed process tree.

After a successful health check the executor records its last healthy package
and configuration. An early activation failure restores that version locally
when available. DesiredDigest and actual Digest remain distinct, and rolledBack
is reported. This never rewrites network intent. A later deployment revision
or disable/enable cycle retries activation. Plugins must not perform destructive
or irreversible data migrations during activation: code rollback is not data
rollback. A node without a previous healthy version reports the failure.

### Resources, tasks and binary streams

The backend SDK exports startPlugin. Its context includes nodeId, dataDir,
config, publish, remove, query, invoke, onDispose and log. publish registers a
resource, its named action handlers and optional named binary channel handlers.
A resource ID is plugin/node/key; ownership is fixed in this implementation.
Migration with a stable identity across owners requires a future fenced
ownership protocol, not an address rewrite.

Queries aggregate at the viewing entry node with bounded concurrency and a
shared short-lived cache. A failed peer retains its last observation with
stale=true and an error. Removing the viewer stops its polling; independently
running samplers and resource owners keep working. Resource snapshots are
capped and contain timestamps; historical samples are plugin-owned data.

An action request includes resourceId, action, input and a stable taskId. The
owner durably records it before dispatch. Reusing an ID for a different request
is rejected. Reusing it for the same request returns the recorded outcome.
In-flight records after restart are indeterminate and are not replayed. Actions
currently have a 30-second execution deadline; long-running workflows should
start a plugin-owned job resource and return its identity. GET task retrieves
the known result even when the initiating connection was lost.

Named channels carry ordered binary bytes through the existing mesh service
transport. Session failure closes the channel; no bytes are automatically
replayed. Applications define their own resumable file/chunk protocol. Browser
channels use a MessagePort bridge, bounded chunks and WebSocket backpressure.

### Web API

All endpoints use Portrait's existing authenticated session/owner transport.

| Endpoint | Behavior |
| --- | --- |
| GET /api/plugins | Cached packages, bundled builtins, network deployments and protocol version |
| POST /api/plugins/install | Import ZIP bytes or a known digest, then publish network-wide installation |
| POST /api/plugins/packages | Import ZIP bytes without publishing or executing them |
| PUT /api/plugins/deployments | Publish signed desired state |
| GET /api/plugins/resources | Network resource and executor observations |
| GET /api/plugins/events | SSE snapshots; cancelled when the viewer disconnects |
| POST /api/plugins/invoke | Invoke by resource ID and task ID |
| GET /api/plugins/task?node=…&id=… | Read the owner's durable task result |
| GET /api/plugins/page?digest=… | Retrieve an enabled plugin's HTML and bridge |
| GET /api/plugins/page/resources?digest=… | Permission-checked view without executor logs |
| POST /api/plugins/page/invoke?digest=… | Permission-checked action |
| GET /ws/plugins/stream?resource=…&channel=… | Authenticated binary channel |

Plugin pages are self-contained HTML documents. The supplied HeroUI page SDK
and build entry point allow plugin UIs to use HeroUI and Tailwind utilities.
Generated pages inline scripts and receive theme styles from the Portrait host.
The sandboxed iframe has no host DOM, cookies, fetch or storage access. The supplied bridge
exposes portrait.ready, context, resources.query/subscribe/invoke/openStream.
The host checks frame identity and manifest permissions. Page failure is local
to that page; theme/language changes do not recreate its executor. This browser
boundary is not an OS sandbox for the trusted Bun backend.

### Internationalization

Plugin-visible names and descriptions are localized in the manifest through
`titles`/`descriptions`; configuration fields use the same `titles` and
`descriptions` maps. Plugin pages must keep their UI catalog beside the page
code, as `plugins/monitor/web/i18n.ts` does, and translate through the public
`packages/plugin-ui/i18n.ts` helper using `context.locale`.

Locale matching tries the exact locale, its base language, then `en-US`.
Missing keys are logged and fall back to English. Plugins must re-render when
the page context locale changes. Device names, file names and sampled data are
content and should remain unchanged; UI labels, status descriptions and empty
states belong in the plugin catalog. The bundled monitor supports `zh-CN` and
`en-US` and is the reference implementation.

### Monitor

The built-in monitor uses only the public SDK. It publishes system-metrics
resources, samples CPU deltas, OS free/total memory and uptime, and retains ten
minutes in memory. intervalMs is configurable from 1000 to 10000 (default 2000).
CPU starts unknown until a second sample is available. Memory use is calculated
from OS total minus free; this includes reclaimable caches on some systems.
The page displays network observations and their freshness, not direct peer URLs.
Monitor version 1.0.0 build 3 is bundled with Portrait but is not deployed on a
new network. Users install it from the Available tab; that action publishes
network-wide deployment intent in the same way as any other plugin package.

## Development and verification

Use task dev with Bun 1.4.5 installed, or set PORTRAIT_BUN to an explicit binary.
Development watches plugins/ and packages/ as well as Go sources. A source
change creates a new package digest; it does not silently override a deployed
version. Increase build before packing a release. Import/select the new digest
to deploy it.

Build a standalone package:

    go run ./cmd/pluginpack -src plugins/monitor -out /tmp/monitor.zip

The packer rejects a manifest without a positive build and prints
`id version build digest` for the release.

Run the backend and browser checks:

    TMPDIR=/tmp go test ./...
    go test -race ./internal/plugin ./internal/topology ./internal/app
    pnpm --dir web typecheck
    pnpm --dir web build

Bun-dependent integration tests skip if the exact runtime is not installed;
release validation must run them with Bun 1.4.5. Tests cover real Bun execution,
peer package acquisition, both query entry points, stale observations,
deployment scope/disable, replicated intent, network switching, task replay
prevention, binary channel round trips, graceful disposal and failed activation
rollback. Cross-compilation does not establish Windows/Linux runtime behavior.
Run `bun test packages/plugin-ui/i18n.test.ts` for locale resolution and
fallback coverage.

## Deliberate limits

There is no marketplace, distributed leader election, automatic owner failover,
transparent live resource migration, secret distribution, durable monitoring
history, or package garbage collector. Queries currently refresh observations
rather than maintaining an always-on full-mesh subscription network. The node
account owns trusted plugin data, and uninstall/disable preserves it. These
limits are explicit; no fallback duplicates side effects to conceal an outage.
