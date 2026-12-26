# Velo Browser

A lightweight desktop browser built in Go using GTK 3 and WebKit2GTK (4.1) on Linux, with a native Windows build target.

## Releases & Installation

### Linux (Debian / Ubuntu / Linux Mint — `amd64`)

You can install the `.deb` package attached to the release either via the graphical package installer (double-click) or via terminal:

```
sudo dpkg -i velo-browser_0.1.0_amd64.deb
sudo apt-get install -f
velo-browser

```

Or extract and run the portable archive:

```
tar -xzf velo-browser-linux-amd64.tar.gz
./velo-browser-linux-amd64/velo-browser

```

Runtime dependencies: `libgtk-3-0` and `libwebkit2gtk-4.1-0`.

### Windows (`amd64`)

1. Download `velo-browser-windows-amd64.zip` from the release page.

2. Extract the archive.

3. Run `velo-browser.exe`.

## Building from Source

### Linux

```
sudo apt-get update
sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev
CGO_ENABLED=1 GOAMD64=v1 go build -ldflags="-s -w" -o velo-browser .

```

### Windows

```
go build -ldflags="-s -w -H windowsgui" -o velo-browser.exe .

```

## Architecture & CI Notes

* Windows release archives are built via GitHub Actions (`.github/workflows/build.yml`).

* On `x86-64-v2` processors without AVX2/BMI (such as the Intel Celeron N4100), binaries built on hosted `ubuntu-latest` runners can hit `SIGILL` (VEX-encoded instructions such as `vmovq`) or `CPU ISA level is lower than required`, even after stripping `.note.gnu.property`. For `x86-64-v2` Linux releases, build, smoke-test, and package the `.deb` and `.tar.gz` on compatible hardware before uploading them to the GitHub Release.

## Uninstall (Linux)

```
sudo dpkg -r velo-browser

```