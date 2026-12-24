# 0019. Let each worker measure how full it is

## Context

A worker of nginx uses one CPU and handles its events in turn. When it is full, requests wait, while the load of the machine, an average of all its CPUs, may look low. Neither the portal nor the metrics showed it: they only had the number of workers and of connections.

## Decision

- Each worker measures its own CPU time and its lag. It asks to be woken up about ten times per second, and the lag is how late it wakes: any other event waits as long. The path of a request does nothing more.
- The pauses between two measures are irregular. Linux gives its CPU time to a limited container every 100 ms: a worker that always woke up at that moment never saw the wait. This was seen in a test, with a limit of 0.3 CPU.
- The figures cover the last minute. A worker is saturated after a whole minute at 90% of a CPU, or with an average lag of 10 ms. A peak or one long event is not a saturation, but the longest lag stays visible.
- A worker that is stuck cannot say it. The others see that it published nothing for 10 seconds, and report it.
- The gateway decides, with the same thresholds for the portal and for Prometheus. The control plane only relays the status.
- A gateway is also saturated when clients hold 40% of the connections of its workers. Each request on its way to a service takes a second one, so clients are refused before they hold half of them: a threshold of 50% was never reached in a test.

## Consequences

- The warning comes after a minute, and leaves up to a minute after the peak.
- A worker in a container limited to a part of a CPU never reaches 90%. The lag shows it when the limit is about half a CPU for each worker, or less. Between that and 90%, such as 0.8 CPU for one worker, the portal shows the figures but does not warn.
- The number of connections is the one of the whole gateway: nginx does not give it by worker.
- The engine of the plugin `waf` is another process. Its CPU does not count here.
