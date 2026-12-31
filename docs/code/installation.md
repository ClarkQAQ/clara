# Install Clara Code

Clara Code ships as a single executable. Pick a [release archive](#github-releases-and-forgejo-packages), use the [Linux and macOS installer](#linux-and-macos-installer) from a checkout, or [build with Go](#build-from-source). You can run the CLI without deploying Cloud.

## GitHub releases and Forgejo packages

Download the archive and `SHA256SUMS` from the same [GitHub release](https://github.com/ClarkQAQ/clara/releases/latest) or [Forgejo package](https://forgejo.gulugulu.moe/gulugulu/-/packages/generic/clara-code). On macOS or Linux, `uname -m` reports `x86_64` for AMD64 and `arm64` or `aarch64` for ARM64.

| System | AMD64 | ARM64 |
| --- | --- | --- |
| Linux | `clara-code-linux-amd64.tar.gz` | `clara-code-linux-arm64.tar.gz` |
| macOS | `clara-code-darwin-amd64.tar.gz` | `clara-code-darwin-arm64.tar.gz` |
| Windows 11 | `clara-code-windows-amd64.zip` | `clara-code-windows-arm64.zip` |

### Linux and macOS

In the download directory, set `archive` to the file you chose. This example uses Linux on AMD64. On macOS, use `shasum -a 256 "$archive"` for the checksum.

```sh
archive=clara-code-linux-amd64.tar.gz
sha256sum "$archive"
```

Compare the hash with the line for your archive in `SHA256SUMS`. Once they match, install the binary for your user.

```sh
mkdir -p "$HOME/.local/bin"
tar -xzf "$archive" -C "$HOME/.local/bin" clara-code
export PATH="$HOME/.local/bin:$PATH"
clara-code --version
```

Add the `export` line to your shell profile if needed in new terminals. Use `command -v clara-code` to see which installation your shell finds first.

### Windows

To [connect this computer to Cloud](../device-agent/README.md) without a terminal, extract the ZIP and double-click `clara-code.exe` in File Explorer. The connector runs in the system tray. On Windows 11 version 24H2 and later, the embedded [console allocation policy](https://learn.microsoft.com/en-us/windows/console/console-allocation-policy) suppresses the console window. Earlier versions may briefly show one.

To install from the command line, start PowerShell in Windows Terminal. From the download folder, choose the file for your architecture and check the printed hash against `SHA256SUMS`.

```powershell
$archive = "clara-code-windows-amd64.zip"
Get-FileHash $archive -Algorithm SHA256
```

Extract the matching archive and check the executable.

```powershell
Expand-Archive $archive -DestinationPath .\clara-code-bin
.\clara-code-bin\clara-code.exe --version
```

Add the extracted directory to your user `PATH` to call `clara-code` from other projects. In a terminal, `clara-code` opens the terminal UI and `clara-code device` starts the connector in the foreground.

## Linux and macOS installer

Run [the installer](../../scripts/install-clara-code.sh) from the repository root to install or update `~/.local/bin/clara-code` for the current user.

```sh
./scripts/install-clara-code.sh
```

The script detects the system and CPU architecture (AMD64 or ARM64) and downloads the latest matching Forgejo package. On Apple Silicon it selects ARM64 even under Rosetta. It checks the SHA-256 checksum (`sha256sum` on Linux, `shasum` on macOS) and the executable version before replacing an existing installation.

If needed, add `export PATH="$HOME/.local/bin:$PATH"` to your shell profile after any Homebrew setup.

## Build from source

Install Go at or above the version specified by [go.mod](../../go.mod). Run these commands at the repository root on Linux or macOS.

```sh
go build -o clara-code ./cmd/clara-code
./clara-code --version
```

On Windows use `go build -o clara-code.exe ./cmd/clara-code` and `.\clara-code.exe --version`. Put the executable on your `PATH` or run it by its full path.

Continue with [your first session](README.md#quick-start). See [configuration locations](configuration.md#configuration-files-and-precedence) to keep your settings and session history when updating.
