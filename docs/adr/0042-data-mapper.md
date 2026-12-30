# 0042. Change JSON with filters of jq, in processes that can be lost

## Context

An API rarely gives exactly the document that its clients want. The plugins `request-transformer` and `response-transformer` change headers and the query, not the body. Integration products answer with a language of their own, made for them.

Three choices had to be made: the language, where it runs, and how an answer can be changed as a whole when nginx gives it by parts.

A prototype ran the same engine in two ways: inside nginx, as a library, and in processes beside it. Inside nginx, a filter that loops blocks a worker and all its requests, one that takes too much memory gets the gateway killed, and a filter or a document with many levels crashes the worker. Beside nginx, only the request of the faulty filter failed.

## Decision

- The language is jq. It is public, documented and known, and people can try a filter without Soaig.
- The filters run on [jaq](https://github.com/01mf02/jaq), a version of jq in Rust under the MIT license, whose security was audited twice. Its version is fixed: another one can give other results.
- `soaig-mapper`, in [`plugins/data-mapper/source/`](https://github.com/soaig-org/soaig-marketplace/tree/main/plugins/data-mapper/source), keeps one process for each processor. A process runs one filter at a time. It ends when the filter goes past its deadline or takes more than 256 MiB, and its parent starts another one. There is no other way to stop a filter, and no need for unsafe code.
- As `soaig-waf`, it starts with the first configuration that uses the plugin. The entrypoint and the SDK have one function for both.
- A filter reads its document and nothing else. The functions of jq that read the environment or other documents, or that stop the process, are removed.
- Documents are read and written by serde_json, not by jaq, which accepts and writes texts that are not JSON.
- A filter gives exactly one document. A document that cannot be changed is never sent as it was: the filter may be there to hide a part of it.
- The core gains `soaig.response.hold`. A route that uses it changes location in nginx: the new one calls the service with `ngx.location.capture`, keeps the answer in memory, lets the plugin change it, then answers. The other routes do nothing more than before.
- The control plane has the same program. It checks each filter before it accepts a configuration, with the format `jq` of the JSON Schemas, and `POST /v1/filters/preview` tries one on an example. Each check runs in a process without environment, limited to a second and 64 MiB.

## Consequences

- A route that changes its answers has no streams, no WebSocket and no other service to go to when its own fails. A client waits for the whole answer.
- Changing a body has a cost that grows with its size, and each processor changes one body at a time. The limit is 1 MiB. Filters that are slow delay the ones of the other routes, up to their `timeout`, but not the requests without filter.
- `soaigctl` on a machine without `soaig-mapper` accepts any filter. The control plane, or the gateway when it starts on a file, then refuses the wrong ones.
- A gateway only gives a few error messages to its clients, and the reason to its logs. A log never holds a value of the document.
