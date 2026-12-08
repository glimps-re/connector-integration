# Changelog

## [v0.10.0]

### Breaking changes

* The SDK uses echo v5 (`github.com/labstack/echo/v5`): `BindAndValidate` and `StrictJSONSerializer.Serialize`/`Deserialize` take a `*echo.Context`, and `ValidationError.Details` is a `[]map[string]any` (was `[]echo.Map`). Migration: move the caller's echo server to v5
* `Start` keeps polling after a refused key: set `OnKeyRefused` and cancel the context of `Start` to stop it (see Changed)

### Added

* HostConnector config: `quarantine.format` (`tar` default, `zip`) selects the container format for newly quarantined files (the `zip` quarantine password must be considered public: do not reuse it elsewhere)
* HostConnector config: `monitoring.disable_fs_watcher`, `monitoring.max_tracked_memory`, `monitoring.max_tracked_dir_percent`
* HostConnector config: `move.mode` (`copy`, `rename`), `move.min_throughput`
* HostConnector config: `work_dir` and `unanalyzable_policy` (`too_big`, `empty`, `encrypted`, `extract_error`: `error` default or `as_file`, a damaged archive is analyzed as a plain file when the extractor proved it hides no encrypted content, otherwise it follows the `encrypted` policy). For all new keys the zero value means the connector default
* HostConnector default configuration: `move.mode: copy`, `move.min_throughput: 10MiB`, `unanalyzable_policy.too_big: error`, `unanalyzable_policy.empty: pass`, `unanalyzable_policy.analysis_error: error`, `quarantine.format: tar`, `monitoring.max_tracked_memory: 256MiB`, `monitoring.max_tracked_dir_percent: 25`, empty `filepath_filter` lists
* HostConnector config: with `unanalyzable_policy.empty: pass` an empty file is delivered as a new empty file. When the key is absent and `move.mode` is `rename`, the host connector uses `skip` and logs a warning. `pass` with `rename` while the move action is on is refused, by the configuration validation and by the host connector
* HostConnector config: `filepath_filter` (`forbidden_paths`, `skipped_paths`: lists of Go regular expressions, at most 256 patterns per list, 1024 bytes each and 32 KiB in all; an empty, invalid or duplicated pattern is refused by the validation) and `unanalyzable_policy.analysis_error` (`error` default, `mitigate`, `pass`), which replace the `filepath_filter` and `error_filter` plugins of the host connector
  * Counted repeats (`{n}`, `{n,m}`) are limited to 100
  * The size of a pattern is estimated from its parse tree, without compiling it: at most 512 instructions per pattern, 4096 in all, and 4096 rune ranges of character classes in all; the validation names the bound that is exceeded
* HostConnector config: `monitoring.reanalyze_period` (analyze again a file left in the monitored paths once its last analysis is older than the period; 0, the default, never does) and `monitoring.state_db` (file where the monitor remembers the files already analyzed across restarts; empty, the default, keeps them in memory only; Linux only). The SDK only refuses a negative period; the host connector checks that it is not shorter than `monitoring.period`
* `ConnectorManagerClientConfig.OnKeyRefused func(refused bool)` (optional; its godoc gives the call contract): called with true when the console refuses the API key (any 401) and with false at the next accepted request, on these changes only; never encoded nor decoded (JSON, YAML, mapstructure)
* Sentinels `ErrRevokedAPIKey` and `ErrInvalidAPIKey`, both matching `ErrUnauthorizedConnector`

### Changed

* `Start` no longer returns after a 401 (revoked or invalid key) or a refused task acknowledgement: it keeps polling until its context ends, waiting after any error for an exponential backoff from 5 s to 60 s with ±20 % jitter instead of polling again at once. Migration: a caller that treated the return of `Start` as "key refused" sets `OnKeyRefused` and cancels the context of `Start` to stop; otherwise `Start` keeps sending the refused key every 5 to 60 s
* The SDK no longer logs each 401 at ERROR (now DEBUG): callers of `Register` and `Notify` log the error they get back. Errors of the console polling, the metrics push and the quota fetch are logged at ERROR only when their kind changes (each HTTP status, GMalware included, is a kind of its own), at INFO when the call works again and at DEBUG in between, instead of at ERROR on every poll; their error text is cut to 1 KiB. Renamed messages: "cannot get tasks" is now "console polling failed, retrying with backoff", "failed to push metrics" is now "metrics push failed, retrying with backoff", "GetAndStoreQuotas error" is now "quotas fetch failed"
* Each task acknowledgement sent by `Start` has 5 s to get through; one that fails is logged at ERROR with its error and left to the console's own timeout. An acknowledgement is still sent when the context of `Start` ends while the task runs

### Fixed

* Every request to the console times out after 90 s: a half-open connection no longer blocks the polling forever
* The `insecure` mode no longer disables TLS verification on `http.DefaultTransport` for the whole process
* Only GET requests are retried (502 or no answer, for up to 3 s), with their body sent again; a POST (event, acknowledgement, metrics) is sent once, so the console never stores it twice. The body of each 502 answer is drained and closed
* An answer of the console is read up to 8 MiB (over that the request fails), and at most 1 KiB of it goes into an `HTTPError`
* At a stop, the tasks already fetched but not run are acknowledged with the error "connector stopped before running the task" within 5 s in all, so the console shows them failed at once instead of after its own timeout
* HostConnector config: `follow_symlinks` is decoded from a YAML configuration (it was ignored)
* An `HTTPError` no longer keeps the read buffer of the answer (up to 8 MiB) alive: its body is a copy of at most 1 KiB
* Two polls of the console start at least 1 s apart, even when it answers at once instead of holding the long poll
* The WARN line of tasks left unacknowledged at a stop gives the cause and its kind (the first failed acknowledgement, or the end of the stop deadline)

### Security

* Dependency updates: echo v5.4.7 (from v4, see Breaking changes), golang.org/x/crypto 0.59.0, x/text 0.44.0, x/sys 0.50.0; golang.org/x/net and the echo v4 dependencies are no longer required. govulncheck reports no vulnerability (GO-2026-6872 and GO-2026-6875 affected echo v4 only)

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
