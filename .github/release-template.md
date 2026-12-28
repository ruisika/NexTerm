<!-- The changes section is generated at release time by .github/scripts/release-notes.mjs from conventional commits between the previous and current release tags; this template keeps only the hand-written sections below. -->

### Downloads

Updates and installers use [ruisika/NexTerm releases](https://github.com/ruisika/NexTerm/releases). This fork signs its checksum manifest with its own Minisign key. To switch from upstream, download the matching package below.

**Desktop client**

| Platform | File |
|---|---|
| Windows 10/11 x64 | `nexterm-desktop_windows_amd64_*.exe` (NSIS installer, double-click to install) |
| Windows 10/11 ARM64 | `nexterm-desktop_windows_arm64_*.exe` (NSIS installer, double-click to install) |
| macOS (Apple Silicon) | `nexterm-desktop_macos_arm64_*.dmg` (drag into Applications) |
| macOS (Intel) | `nexterm-desktop_macos_amd64_*.dmg` (drag into Applications) |
| Linux amd64 | `nexterm-desktop_linux_amd64_*.deb` (`apt install ./nexterm-desktop_linux_amd64_*.deb`; GTK4 / WebKitGTK 6.0 dependencies are installed automatically) |
| Linux ARM64 | `nexterm-desktop_linux_arm64_*.deb` (`apt install ./nexterm-desktop_linux_arm64_*.deb`; GTK4 / WebKitGTK 6.0 dependencies are installed automatically) |

The Windows installers lack an Authenticode signature, so Windows may show an unknown publisher on first run.

**Mobile**

| Platform | How to get it |
|---|---|
| Android | `nexterm-desktop_android_arm64_*.apk` (install directly on arm64 devices with Android 8.0 or later) |
| iOS / iPadOS | This fork has no App Store, TestFlight or IPA distribution. |

The Android APK shares the upstream application ID and uses a different signing certificate. It cannot replace an upstream installation in place. Back up your data before switching builds.

**Server (browser access)**

| Use | File |
|---|---|
| Linux server (self-hosted machine or intranet VPS, full browser UI) | `nexterm-server_linux_amd64_*.tar.gz` / `nexterm-server_linux_arm64_*.tar.gz` |

Each server archive contains the Go server binary, the frontend, a systemd unit, an example environment file and `install.sh`. Use the archive for your architecture on a glibc-based Linux system. Alpine Linux with musl is unsupported. See the [server installation guide](https://github.com/ruisika/NexTerm/blob/master/deploy/systemd/README.md).

**Device agent (nexterm-agent)**

| Platform | File |
|---|---|
| Linux amd64 / ARM64 | `nexterm-agent_linux_amd64_*.tar.gz` / `nexterm-agent_linux_arm64_*.tar.gz` |
| macOS (Apple Silicon / Intel) | `nexterm-agent_macos_arm64_*.tar.gz` / `nexterm-agent_macos_amd64_*.tar.gz` |
| Windows 10/11 x64 | `nexterm-agent_windows_amd64_*.zip` |
| Windows 10/11 ARM64 | `nexterm-agent_windows_arm64_*.zip` |

Each tar.gz contains `nexterm-agent` and each zip contains `nexterm-agent.exe`. Use the enrollment script served by your fork installation to install a matching agent. Run `nexterm-agent update --check` to check for updates.

The server requires login by default and listens on loopback only. Keep authentication enabled on any public deployment.

If macOS blocks the first launch, see [Install tips in the README](https://github.com/ruisika/NexTerm/blob/master/README_EN.md#install).
