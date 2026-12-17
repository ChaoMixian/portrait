# Mesh path selection and flow recovery

Portrait uses heartbeats and received flow data or acknowledgements to track
liveness. A responsive session remains usable for pinned streams during a loss
penalty. Silence beyond the heartbeat deadline triggers standby preparation
even when no new RTT sample arrives. Recovery resets the RTT history.

## Probing and selection

The control reader tracks median-filtered RTT, an exponential moving average
and absolute deviation. Degradation triggers probing. The regular heartbeat
runs every second. Extra flow probes use a 500 ms minimum interval during loss
or sustained degradation, 1 s normally and 3 s after five healthy samples.

When both sessions are available, unpinned streams prefer a loss-free path.
Automatic selection favors UDP. TCP must beat UDP by both 15 ms and 20% to
be selected on latency. Keeping TCP requires a 5 ms and 10% advantage.

## Existing flows

The opener checks unpinned flows every 300 ms. Detached flows, closed carriers
and heartbeat timeouts bypass the five-second migration cooldown. An explicit
protocol preference can also bypass it once the target is two seconds old.

For quality-driven changes, the target must be at least three seconds old.
Moving off a lossy path to a loss-free one needs no RTT gain. Latency-based
moves require three consecutive healthy target samples. Both the filtered RTT
and the moving average must show a gain above 60 ms or 25%. Returning to UDP
in automatic mode uses the smaller TCP exit margins for both measurements.

## Verification

Run `go test -race -tags purego ./internal/transport`. The tests cover transient
spikes, sustained delay, heartbeat loss, recovery during cooldown and resuming
an active flow when TCP reconnects before UDP recovers.
