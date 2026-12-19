# First boot over USB

PeacockOS starts the same LVGL wizard with or without a computer. On a base
with USB networking, the wizard launches `/sbin/oobed` and displays a desktop
code. Compare the prefix in PeacockGUI with the one on the phone. If they
match, enter only the six digits after the dash, including leading zeros.
When the phone requests internet, select **Share internet over USB**. Keep the
cable attached through application of the settings. If the link drops, pair
again and grant sharing again. An interrupted package download may need a retry.

## Ownership

* The wizard owns the signed configure blueprint and catalog, capability checks,
  conditional fields, defaults, validation, review, stage status and final exit.
  Both input paths use its widgets and capture functions. The phone handles the
  password as an in-memory secret and passes it to the applier on a separate
  file descriptor. It sends no password values back to the desktop.
* The child service exchanges local packets with the wizard over an inherited
  Unix socket. It exits when the wizard closes the socket. It exposes no shell,
  command execution or arbitrary file access.
* The device watcher recognizes the RNDIS gadget and checks for recovery SSH,
  then the setup banner. PeacockGUI renders the current request and keeps
  unsubmitted edits in the form until the phone changes its page revision.
  The desktop has no flavor-specific questionnaire.

## Protocol version 1

The service listens on the phone at `172.16.42.1:4242`. It writes
`Peacock-OOBE/1\n` before TLS so discovery can disconnect without pairing.
The desktop first reads the certificate over a discovery connection without
sending any PIN or setup data. It shows the first twelve hex digits of the
SHA-256 fingerprint for comparison with the phone. For control, the desktop
pins this prefix on a fresh TLS 1.3 connection before sending the PIN. The certificate and code last for the wizard process. Only one control
session can be active.

The phone replies with newline-delimited JSON. Each frame contains the latest
`page` and optional pending tunnel tickets. The first page may be null while
the wizard processes pairing. The desktop responds with a poll or an answer
for the displayed revision. Editable values follow field order and exclude
information rows. An example exchange follows.

```json
{"page":{"revision":7,"title":"Name this device","action":"next","label":"Next","back":true,"progress":-1,"fields":[{"type":"text","label":"HOSTNAME","value":"peacock","required":true}]}}
{"revision":7,"action":"next","values":["my-phone"]}
```

The phone checks actions and revisions again before touching the wizard.
The service supports polls, next, back, retry, internet and finish. The last
action closes a completed wizard and lets PID 1 start the guest.

## Forwarding

When the phone requests internet and the user agrees, the desktop supplies
the time for a phone with an unset clock. The phone brings up loopback if
needed, checks the local route, creates a loopback HTTP proxy and exports proxy variables to the fetch and apply children. Each
connection gets a random single-use ticket. The desktop opens a separate
pinned TLS connection carrying that ticket and serves the existing PRP HTTP
and CONNECT proxy on it. The OOBE adapter limits destinations to public web
ports 80 and 443. Tools that ignore HTTP proxy variables still need independent
connectivity. If proxy startup fails, the phone reports the error on the
current page and keeps the session open for another attempt. Disconnecting stops forwarding and leaves the local wizard open.

## Reproduction

From the Peacock checkout with sibling peacock-ports and PRP repositories,
run the following commands. Set LVGL_DIR to an LVGL 9.6 source tree when the
daisy PRP build cache is unavailable.

```sh
go test -race ./internal/oobe ./internal/prp ./internal/devicewatch ./cmd/peacock-gui
tools/oobe-sim/run.sh
tools/oobe-sim/run.sh --online
```

The simulator uses a headless LVGL display and loopback-only transport. It
mocks installation. Online mode fetches the signed Alpine blueprint and
catalog through the proxy, injects one catalog failure and exercises retry.
Both modes check validation, reconnect, secret redaction and completion.
