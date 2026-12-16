# Portrait architecture constraints

Read docs/plugins.md before changing the plugin subsystem.

Portrait is a decentralized network. Plugins are network applications, and
node processes are their executors. Preserve these boundaries:

- Publish signed deployment intent; reconcile independently on participating
  nodes. Do not introduce a fixed coordinator or browser-owned background job.
- User-facing install, update, enable, disable and uninstall are network-wide.
  Unsupported platforms retain the package and page but do not execute it.
- Expose resources and task IDs through the host SDK. Plugin pages must not
  enumerate peer endpoints or implement their own mesh routing.
- Keep durable desired state separate from timestamped observed state. Never
  mark cached/offline observations live or blindly replay side effects.
- Built-in plugins under plugins/ use the public protocol and SDK. Core must
  not import their implementation. Only the app composition root bundles assets.
- Preserve explicit disabled deployments and pinned versions across upgrades.
- On network change, fence old executors and discard old-network observations.
- Test local, remote, partition/recovery, restart and lifecycle behavior. A
  cross-compile is not a substitute for platform runtime validation.

## Scope and documentation

- Avoid overengineering. Make the smallest change that fulfills the request.
  Do not invent requirements or add unrequested restrictions, automation or
  workflow gates.
- Keep both READMEs concise product overviews. During development and releases,
  make only necessary factual corrections in place, preserving the style and
  approximate length. Put technical details in docs/ and release notes on GitHub.
