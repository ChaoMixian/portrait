# Built-in plugins

Each directory is a complete network application using the external plugin
protocol. Backends publish resources; pages subscribe through the SDK without
enumerating peers or constructing mesh addresses. Native helpers belong here.

The composition root bundles these files with the public SDK. Installed code,
configuration, tasks and user data live under the node data directory.

Every manifest must set a positive `build`. `version` is the human-readable
release label, while `build` is the monotonic integer used for upgrade
ordering. Built-in packages are bundled into Portrait but do not create
deployment intent until a user installs them.
