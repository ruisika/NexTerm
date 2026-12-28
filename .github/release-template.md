<!-- The changes section is generated at release time by .github/scripts/release-notes.mjs from conventional commits between the previous and current release tags; this template keeps only the hand-written sections below. -->

### Downloads

Updates and installers use [ruisika/NexTerm releases](https://github.com/ruisika/NexTerm/releases). This fork signs its checksum manifest with its own Minisign key. To switch from upstream, download the matching package below.

This release includes six desktop installers for Windows, macOS and Linux. Mobile apps, the server and the device agent are excluded.

| Platform | File |
|---|---|
| Windows 10/11 x64 | `nexterm-desktop_windows_amd64_*.exe` (NSIS installer, double-click to install) |
| Windows 10/11 ARM64 | `nexterm-desktop_windows_arm64_*.exe` (NSIS installer, double-click to install) |
| macOS (Apple Silicon) | `nexterm-desktop_macos_arm64_*.dmg` (drag into Applications) |
| macOS (Intel) | `nexterm-desktop_macos_amd64_*.dmg` (drag into Applications) |
| Linux amd64 | `nexterm-desktop_linux_amd64_*.deb` (`apt install ./nexterm-desktop_linux_amd64_*.deb`; GTK4 / WebKitGTK 6.0 dependencies are installed automatically) |
| Linux ARM64 | `nexterm-desktop_linux_arm64_*.deb` (`apt install ./nexterm-desktop_linux_arm64_*.deb`; GTK4 / WebKitGTK 6.0 dependencies are installed automatically) |

The Windows installers lack an Authenticode signature, so Windows may show an unknown publisher on first run.

If macOS blocks the first launch, see [Install tips in the README](https://github.com/ruisika/NexTerm/blob/master/README_EN.md#install).
