# Remote desktop

Portrait's remote desktop is a browser-native stream over the mesh overlay.
It does not need a native client or an inbound port on the target machine.

## Capabilities

- Live display video with a hardware encoder on every desktop platform.
- Multiple displays with in-place switching.
- Absolute pointer movement, drags, wheel, full HID keyboard down/up events,
  modifier state, and gamepads.
- Desktop audio, negotiated only when the viewer enables it.
- UTF-8 clipboard sharing in both directions.
- Automatic keyframe recovery, reconnect with backoff, and explicit errors
  when the browser or host cannot use a hardware codec.

## Platform backends

| Platform | Capture | Video encode | Input | Audio |
|---|---|---|---|---|
| macOS | ScreenCaptureKit | VideoToolbox H.264 | CoreGraphics HID | Core Audio process tap / ScreenCaptureKit |
| Windows | DXGI Desktop Duplication | NVENC, AMD AMF, Intel oneVPL, or Media Foundation H.264 software fallback | SendInput, ViGEmBus pads | WASAPI loopback |
| Linux | X11 MIT-SHM or PipeWire portal | NVENC or VA-API (HEVC/AV1) | uinput/XTest, evdev pads | PulseAudio/PipeWire monitor |

Windows and Linux encoders are the same Apache-2.0 components used by
Planck. macOS keeps Portrait's direct ScreenCaptureKit/VideoToolbox path
because it gives the browser a universally decodable H.264 stream.
Virtual gamepads are available where ViGEmBus or uinput is available
(Windows and Linux); macOS uses the same limitation as Planck there.

The WebUI selects the best codec the browser reports through
`VideoDecoder.isConfigSupported`: H.264, HEVC, or AV1. If none is available,
the session shows a codec error instead of sending still images. Chromium-based
browsers have the widest WebCodecs codec coverage.

## Permissions

- macOS screen capture needs **Screen Recording**.
- macOS input injection needs **Accessibility**.
- Desktop audio needs the audio-capture permission declared in
  `build/package-macos-app.sh`.
- Linux Wayland capture asks the desktop portal for screen sharing.

## macOS fusion windows

Single-window sessions capture with ScreenCaptureKit's desktop-independent
window filter, so another window can cover the target without covering the
stream. Input is posted to the owning process and window rather than the
global desktop. The session does not activate the app or move the physical
pointer; launching an app from the workbench also requests a background launch.
Full-display sessions continue to control the desktop normally.

Keyboard input selects the target document with Accessibility's `AXMain`
attribute, which also works for inactive applications. Each fusion session
has a private event source and its own modifier/button state. Closing or
retargeting a session releases held input; invalid or vanished targets do not
fall back to typing into the foreground application. Switching viewer focus
also releases held keys and buttons.

Compatibility depends on the target app: its window must be capturable and
implement the Accessibility main-window attribute. Minimized/hidden windows,
modal dialogs and apps that activate themselves in response to input are not
guaranteed to work in the background. Keyboard events are withheld if the
target document cannot be selected. The macOS implementation uses AppKit's
undocumented CGEvent window-number field (51) and the dynamically resolved
`_AXUIElementGetWindow` bridge; rerun the live test after macOS upgrades.
Switching keyboard input between documents in one app allows up to 50 ms for
the previous event batch to settle. macOS provides no consumption acknowledgment,
so routing in a stalled application is best-effort.

The isolated live test builds a disposable two-window AppKit app, checks
separate text input, clicks, dragging and scrolling, and verifies that the
foreground app and physical cursor stay unchanged. It needs Accessibility
permission for the test runner, but never edits existing user documents:

```sh
PORTRAIT_LIVE_WINDOW_INPUT=1 go test -run '^TestLiveDarwinBackgroundInput$' -v ./internal/screen
```

## Wire protocol

Control and input travel as typed, length-prefixed frames over the mesh
service named `screen`. The local WebSocket adds one binary tag:

| Tag | Payload |
|---|---|
| `1` | A 9-byte video header followed by an Annex-B access unit |
| `2` | 8-byte timestamp (microseconds) followed by an Opus packet |

The video header is a keyframe flag, then eight bytes of presentation time.
The WebSocket text channel carries `info`, `error`, and `clipboard` events.

## Configuration

`GET /ws/screen` accepts:

- `node`: target node id
- `codec`: `auto`, `h264`, `hevc`, or `av1`
- `accept`: comma-separated viewer codec priority
- `display`: target display id
- `window`: target window id for a single-window fusion session
- `fps`: `30` or `60`
- `maxWidth`: `1280`, `1920`, or `2560`
- `bitrate`: `0` (auto), `8000`, `16000`, or `32000` kbps
- `audio=1`

`maxWidth` downscales capture or encode input where the platform supports it.
Auto bitrate picks an 8, 16, or 32 Mbps starting target from the requested
resolution and frame rate, then adapts downward if the stream cannot keep up.

While connected, the viewer can send
`{"kind":"config","display":"...","bitrate":12000,"keyframe":true,"audio":true}`,
`{"kind":"input",...}`, or `{"kind":"clipboard","text":"..."}`.

## Live check

The hardware path has an opt-in test:

```sh
PORTRAIT_LIVE_SCREEN=1 go test -run TestLiveScreenCapture -v ./internal/screen
```

It writes an Annex-B file to the test's temporary directory for `ffprobe` or
browser inspection.
