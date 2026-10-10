# Native automatic display scaling

In **real greeter mode only**, Waylight uses `zwlr_output_manager_v1` (versions 1–4)
to choose per-output scales. This uses the maintained Smithay `wayland-client` and
`wayland-protocols-wlr` crates, not an external output tool. Qt still owns rendering
scale; QML sizes are not multiplied. There is still one spanning greeter window,
not an independent login panel per monitor.

The worker opens a fresh Unix socket using `WAYLAND_DISPLAY` (an absolute path or
a name relative to the absolute `XDG_RUNTIME_DIR`; default name `wayland-0`). It
never consumes, closes, or changes `WAYLAND_SOCKET`, and never shares Qt's
connection. If only an inherited Wayland FD is available, output management may
be unavailable; Qt remains free to use that FD. Preview never starts this worker
or reads display configuration. The configuration GUI and daemon do not manage
this file.

## Optional `display.json`

Search order, matching the other greeter configuration:

1. `${XDG_CONFIG_HOME:-$HOME/.config}/waylight/display.json`
2. `/etc/waylight/display.json`

`WAYLIGHT_SKIP_SYSTEM_CONFIG=1` omits the system candidate for isolated tests.
The first readable regular file wins. Reads are bounded to **64 KiB**; oversized,
malformed, or invalid content uses the defaults, not a lower-priority file.
Nonregular files are skipped, with nonblocking opens so a FIFO cannot stall login.
No file is written. Configuration is read once, not hot-reloaded.

All defaults are shown in [`examples/display.json`](examples/display.json):

| Key | Default | Meaning |
|---|---:|---|
| `enabled` | `true` | Enable native output management in real mode |
| `reference_ppi` | `110` | Physical pixels per inch corresponding to scale 1 |
| `min_scale`, `max_scale` | `1`, `3` | Automatic/override scale bounds |
| `increment` | `0.01` | Automatic scale step, before wire quantization |
| `fallback` | `1` | Scale used when density and current nondefault scale are unavailable |
| `min_mm`, `max_mm` | `50`, `3000` | Plausible physical size, independently for each axis |
| `min_ppi`, `max_ppi` | `50`, `500` | Plausible density, independently for each axis |
| `overrides` | `[]` | Ordered exact-match rules (up to 128) |

Use `{"enabled":false}` to disable management. Unknown fields or wrong types
invalidate the entire file. Numeric values must be finite and positive; minimums
must not exceed maximums. Scale bounds must be within 1/256–128, `increment`
within 1/256–`max_scale`, and `fallback` and override scales within the configured
scale bounds. These limits keep requests representable and useful on the wire.

Overrides use **either** a complete exact `make`/`model`/`serial` tuple **or** a
connector name, never partial tuples or a mixture:

```json
{
  "overrides": [
    {"make":"Example","model":"Panel","serial":"12345","scale":1.5},
    {"connector":"HDMI-A-1","scale":1.25}
  ]
}
```

A matching tuple always takes precedence over a connector rule, irrespective of
list order. Within each selector type the first match wins. Selector strings
must be nonempty, at most 256 bytes, with no control characters. No wildcards are
interpreted. Tuples require protocol v2 metadata; connector overrides also work
when the compositor cannot identify the panel.

## Policy and layout

Overrides precede automatic calculation. Otherwise, validate both physical axes
and their individual PPIs, calculate diagonal PPI from pixel and millimeter
dimensions, divide by `reference_ppi`, round to `increment`, then clamp to scale
bounds. Use the **current mode**, or a preferred mode only for density estimation.
Never select another mode to get metadata. Invalid metadata preserves any valid
positive nondefault current scale (even outside the automatic bounds); otherwise
use `fallback`.

Requests are quantized to Wayland's 24.8 fixed-point representation and compared
as integers. For example, decimal 1.48 becomes 1.48046875 on the wire. A compositor
may round it again; Waylight reads back and logs the effective scale and does not
repeatedly fight the compositor.

Coordinates are preserved by default, including negative origins and mirrors.
Only an unambiguous contiguous row or column of all enabled outputs is reflowed
to keep it contiguous after a size change. Ordering and the first output's anchor
are retained. Logical dimensions account for transform and wlroots' integer
truncation of pixel dimensions divided by scale. All coordinate arithmetic is
checked. If an ambiguous arrangement would introduce overlap between previously
disjoint outputs, or current dimensions are unknown, the whole proposal is
skipped. Preferred dimensions are not substituted for unknown current layout.
Disabled outputs stay disabled. Mode, transform, refresh, and adaptive-sync
settings are not changed.

## Protocol lifecycle and failure behavior

- Only manager `done` publishes a coherent snapshot; intervening events invalidate
  tested state immediately. Head/mode lifetime identities are distinct from
  reusable protocol object numbers. Serials are opaque tokens, never ordered.
- Every configuration includes every head exactly once. Test and apply use
  **different** configuration objects carrying identical proposals. Changed or
  finished objects force a fresh test; only one transaction is active at a time.
- Successful apply is followed by a display sync/readback barrier. Suppression
  records the effective state only when differences can be explained by our
  scale/position requests. Hotplug, modes, metadata, transforms, or other external
  changes during settlement remain actionable. Rejections and rounded results
  are suppressed until relevant external state changes, not retried endlessly.
  Cancellation instead waits for another coherent snapshot/token and retests,
  even if properties are identical; missing follow-up state hits the deadline.
- Startup has one **1500 ms** budget, including configuration, connection,
  discovery, test, apply and readback, before Qt initialization. Apply is not sent
  after expiry. Later changes debounce for **150 ms**, with a **1500 ms** budget
  covering a transaction and any retesting. Incomplete event batches also expire.
- Unsupported protocol, manager removal, lost transport, or unresolved timeout
  disables management for the process lifetime; login continues. There is no
  reconnection loop. Shutdown waits at most **250 ms**, never restores outputs,
  and disables a worker even if a filesystem operation cannot be preempted.

Diagnostics include bounded connector names, pixel/physical dimensions, PPI,
decision source, requested/effective scale and errors. Serial numbers, model and
make strings are not logged. Each decision logs at most 32 enabled heads.

## Verification and limits

`cargo test --locked --lib display` covers pure policy/configuration/layout plus
private `wayland-server` socket-pair fixtures: snapshot boundaries, distinct full
test/apply proposals, serial wrapping, invalidation, failure/cancellation/rounding,
hotplug during settlement, debounce, deadlines, transport loss and shutdown. A
child with a cleared environment proves a separate named connection is opened
while a different inherited `WAYLAND_SOCKET` remains unread and open.

`python tests/executable.py` strips host display and accessibility handles, then
uses only private headless Cage and fake greetd. Preview is checked against a
private output listener. The acknowledged-session case uses fractional fallback
1.01 and verifies effective wire scale 1.0117 in Cage diagnostics. It never
executes a received session command or calls real authentication or power.
`sh tests/check.sh` includes these tests plus the existing full suite.

Verified locally with Cage 0.3.1 (output-management v4). Headless outputs do not
provide real EDID or physical panel dimensions: physical multi-monitor placement,
EDID quality, hardware hotplug, compositor rounding on real monitors and Qt's
mixed-DPI rendering still require later user hardware testing. No service,
installed configuration, host output or authentication behavior was changed.

API/protocol references used for implementation:

- [Smithay Connection API](https://docs.rs/wayland-client/0.31.15/wayland_client/struct.Connection.html)
- [EventQueue API](https://docs.rs/wayland-client/0.31.15/wayland_client/struct.EventQueue.html)
- [Official generated WLR protocol API](https://docs.rs/wayland-protocols-wlr/0.3.12/wayland_protocols_wlr/output_management/v1/index.html)
- The pinned crate's bundled `wlr-output-management-unstable-v1.xml` defines
  versioned events, object lifetimes and single-use configurations.
- [wlroots configuration implementation](https://github.com/swaywm/wlroots/blob/master/types/wlr_output_management_v1.c)
  seeds enabled configuration heads from current state; unspecified properties
  are preserved. [Effective resolution](https://github.com/swaywm/wlroots/blob/master/types/output/output.c)
  supplies the layout rounding convention. These archived sources document the
  wlroots behavior also exercised through the private current Cage test.

All newly added direct Wayland crates declare MIT; see [DEPENDENCIES.md](DEPENDENCIES.md).
