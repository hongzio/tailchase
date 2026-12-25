# Tailchase for Android

Tailchase is the Android version of the desktop connection manager. It embeds
Tailcat v0.8.0 and uses the desktop configuration validation and bundle format.
It requires Android 8.0 (API 26) or later on an arm64 or x86-64 device.

## Tabs and actions

| Tab | Actions |
| --- | --- |
| **Services** | Add and delete forwarding and serve profiles, enable or disable them, change server access lists, inspect runtime state, and copy a running server's TC address. |
| **Alias** | Manage TC addresses, public nodekeys, and OpenSSH public keys. Open an interactive SSH session from a TC alias. |
| **Keys** | Generate Tailcat and Ed25519 SSH keys, choose or change a server key's relay region, import Tailcat private-key JSON, view public details, and save an SSH public key as an alias. |
| **Menu** | Check daemon status, name this device, sync aliases with a computer by QR code, import or preview an encrypted alias bundle, export one, link a Tailcat key folder, and open help. |

Tap **Enable** on a service and then **Start daemon**. Running services stay
active when the app goes to the background. Stopping the daemon closes them
and preserves the enabled selections for its next start.

To remove a profile, tap it in **Services**, tap **Delete**, and confirm.
Deleting a profile stops that service if it is running and keeps its aliases,
keys, and any files in its served folder.

Forwarding supports multiple comma-separated mappings and defaults to IPv4
loopback. A serve profile accepts individual TCP ports, ranges, `all`,
`exit-node`, `ssh`, and `files`. An empty Tailcat allowlist denies access.
Use **Add file to served folder** on a `files` service to populate its
read-only SFTP directory.

The SSH client offers an interactive text console, Tailcat client key
selection, SSH passwords, and saved SSH keys or keys from the file picker. Verify
the server's first fingerprint before trusting it. Android shell commands
run with the app's permissions, and Android system utilities are available by
their full path under `/system/bin`.

Use **Keys → Generate SSH key** to create an Ed25519 key. Open the key and
tap **Save public key as alias** to include it in an encrypted alias bundle.
When creating a serve profile with `ssh` or `files`, select saved SSH keys
or SSH public aliases to authorize them. Open the existing profile's
**SSH authorized keys** action to edit its selection.

To sync with a computer, run `tailchase sync` there and open **Menu → Sync
with QR** on the phone. The Google code scanner needs no camera permission;
on first use Google Play services may download it. The scanner ignores
taps while another app draws over the screen, such as an edge-gesture app;
close it with Back in that case. **Enter sync code**
accepts the text printed under the QR code instead. The phone lists the
changes for both devices and asks you to resolve each conflict, then waits
for the computer to accept before applying its own changes. Server keys are
shared as their TC address and client keys as their nodekey, named after
this device. Set its name from the device name item in **Menu**. See
[Sync with Android by QR code](../README.md#sync-with-android-by-qr-code)
for the merge rules.

Use **Link Tailcat key folder** to discover read-only Tailcat keys from a
folder provided by the Android picker. Use individual import if the folder
is unavailable to the picker. Encrypted alias bundles are interoperable
with the desktop app and contain the address book, including SSH public aliases.
An upgrade from the single-forward preview preserves its client key and
saved forward profile.

## Set up with mise

Run these commands from the repository root. The Android mise config selects
Temurin 21, Go 1.27.4, Gradle 9.6.1, and Android command-line tools. The SDK task
installs API 36, build tools 36.0.0, NDK r28c, and ADB. Gradle builds the Go
binding from the `mobile/` module and packages it into the APK.

```sh
cd android
mise trust
mise install
mise run sdk
mise run build
```

The debug APK is at `app/build/outputs/apk/debug/app-debug.apk`.

`mise run release` builds `app/build/outputs/apk/release/app-release.apk`
for direct installation and `app/build/outputs/bundle/release/app-release.aab`
for Google Play, and verifies both signatures. It signs with the Google Play upload key: the
PKCS12 keystore at `~/.android/keystores/com.hongzio.tailchase-upload.p12`,
alias `tailchase-upload`, whose password is the
`com.hongzio.tailchase.play-upload` item in the macOS keychain. Play rejects
bundles signed with any other key. Set `TAILCHASE_RELEASE_KEYSTORE`,
`TAILCHASE_RELEASE_STORE_PASSWORD`, and `TAILCHASE_RELEASE_KEY_ALIAS` to
use another key. Updates install only over an APK signed with the same key,
so back up the keystore and its password.

## Run on a physical device

For USB, enable **USB debugging**, connect the unlocked device, and approve the
debugging prompt. Then run these commands from `android/`:

```sh
mise run devices
mise run dev
```

For wireless debugging, open **Pair device with pairing code** on the phone.
Run the following commands with the two endpoints shown by Android. Use the
pairing dialog port for `adb pair` and the main wireless debugging port for
`adb connect` and `ANDROID_SERIAL`.

```sh
pairing_endpoint=192.168.1.123:37567
debugging_endpoint=192.168.1.123:39483
mise exec -- adb pair "$pairing_endpoint"
mise exec -- adb connect "$debugging_endpoint"
mise run devices
ANDROID_SERIAL="$debugging_endpoint" mise run dev
```

The device should show as `device` in the ADB list. If it shows as
`unauthorized`, unlock it and approve the prompt. You can also set
`ANDROID_SERIAL` to a USB serial to select one of several devices.

The Google Play release uses application ID `com.hongzio.tailchase`.
The debug build uses application ID `io.github.hongzio.tailchase.debug`.
