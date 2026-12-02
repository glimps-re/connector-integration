# Changelog

## [v0.10.0]

### Added

* HostConnector config: `quarantine.format` (`tar` default, `zip`) selects the container format for newly quarantined files
* HostConnector config: `monitoring.disable_fs_watcher`, `monitoring.max_tracked_memory`, `monitoring.max_tracked_dir_percent`
* HostConnector config: `move.mode` (`copy`, `rename`), `move.min_throughput`
* HostConnector config: `work_dir` and `unanalyzable_policy` (`too_big`, `empty`, `encrypted`, `extract_error`). For all new keys the zero value means the connector default. Default configuration sets `move.mode: copy`, `unanalyzable_policy.too_big: error` and `unanalyzable_policy.empty: pass` (an empty file is delivered as a new empty file; the host connector uses `skip`, with a warning, when the key is absent and `move.mode` is `rename`, and refuses `pass` with `rename` while the move action is on; the configuration validation refuses that combination too)

* HostConnector config: `filepath_filter` (`forbidden_paths`, `skipped_paths`: lists of Go regular expressions, at most 256 patterns per list, 1024 bytes each and 32 KiB in all; an empty, invalid or duplicated pattern is refused by the validation) and `unanalyzable_policy.analysis_error` (`error` default, `mitigate`, `pass`), which replace the `filepath_filter` and `error_filter` plugins of the host connector
  * Counted repeats (`{n}`, `{n,m}`) are limited to 100.
  * The size of a pattern is estimated from its parse tree, without compiling it: at most 512 instructions per pattern, 4096 in all, and 4096 rune ranges of character classes in all; the validation names the bound that is exceeded.
* `ConnectorManagerClientConfig.OnKeyRefused func(refused bool)`: called with true when the console refuses the API key (any 401) and with false at the next accepted request, on these changes only
* Sentinels `ErrRevokedAPIKey` and `ErrInvalidAPIKey`, both matching `ErrUnauthorizedConnector`

### Changed

* `Start` no longer returns after a 401 (revoked or invalid key) or a refused task acknowledgement: it keeps polling until its context ends, waiting after any error for an exponential backoff from 5 s to 60 s with ±20 % jitter instead of polling again at once. Migration: a caller that treated the return of `Start` as "key refused" uses `OnKeyRefused` instead
* The SDK no longer logs each 401 at ERROR (now DEBUG): callers of `Register` and `Notify` log the error they get back. Polling errors are logged at ERROR only when their kind changes, and at INFO when the console answers again

### Fixed

* Every request to the console times out after 90 s: a half-open connection no longer blocks the polling forever
* The `insecure` mode no longer disables TLS verification on `http.DefaultTransport` for the whole process
* Only GET requests are retried (502 or no answer, for up to 3 s), with their body sent again; a POST (event, acknowledgement, metrics) is sent once, so the console never stores it twice. The body of each 502 answer is drained and closed
* An answer of the console is read up to 8 MiB (over that the request fails), and at most 1 KiB of it goes into an `HTTPError`

### Security

* Dependency updates: echo 4.16.1, golang.org/x/crypto 0.59.0, x/net 0.62.0, x/text 0.44.0, x/sys 0.50.0. GO-2026-6875 and GO-2026-6872 (echo proxy and rate limiter middlewares) have no upstream fix and are not reachable: the SDK uses neither middleware

## [v0.9.1]

### Changed

* ODSP Configuration : make Timeouts configurable
* SharePoint: `drives_search_frequency` and `graph_client_timeout` are `Duration` strings (e.g. "5m") with bounds

## [v0.9.0]

### Added

* HostConnector config : if size at or below `extract_min_size` (default to 8KB) file is directly send to analyse without extraction 

### Changed

* /metrics now return new quota

## [v0.8.3]

### Added

* custom enum validators

## [v0.8.2]

### Changed

* docs(host): clarify extract_workers field

## [v0.8.1]

### Fixed

* metrics:
  * add noop collecter
  * guard against nil detect client

## [v0.8.0]

### Added

* field AdditionalInfo in mitigation

## [v0.7.0]

### Added

* Connector metrics:
  * number of items processed
  * total size processed
  * number of mitigated items
  * number of items in error
  * daily quota
  * available daily quota
  * running since

## [v0.6.7]

### Fixed

* Correct host config fields descriptions

## [v0.6.6]

### Changed

* Update sharepoint config

## [v0.6.5]

### Added

* Cancelled status for archived pending task after a cancel

## [v0.6.4] 

### Added

* Console logger handle log attributes and groups

## [v0.6.3]

## Fixes

* fix host connector config

## [v0.6.2]

### Added

* Analysis error in mitigation

## [v0.6.1]

### Added

* host-connector: recursive extraction fields in config

## [v0.6.0]

### Added

* GMalware Expert URL in expert config

## [v0.5.1]

### Added

* SHA256 in mitigation info

## [v0.5.0] - 12-01-2026

### Added

* ICAP sampling configuration parameters (threshold, head size, tail size)

## [v0.4.1] - 12-01-2026

### Fixed

* fix get config

## [v0.4.0] - 09/01/2026

### Changed

* Need connector-manager > v0.4.0
* UpdateConfig task do not contains config anymore. Client will fetch config from console when task is received.

## [v0.3.1] - 23/12/2025

### Fixed

* Field "file" in mitigation renamed to be displayed by front

## [v0.3.0] - 12/12/2025

### Added

* Array object type in connectors config fields

## [v0.2.0] - 12/12/2025

### Added

* Filepath mitigation reason

## [v0.1.2] - 26/11/2025

### Fixed

* password config field

## [v0.1.1] - 19/11/2025

### Fixed

* log message when connector is already started

## [v0.1.0] - 19/11/2025

### Added

* Init with ICAP, SharePoint, Host, M365 (dev only)
