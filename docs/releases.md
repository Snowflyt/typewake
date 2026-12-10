# Package a release

Install `tar`, then run `npm run build -- --release <target>` for each platform.

| Platform  | Targets                      |
| --------- | ---------------------------- |
| macOS 13+ | `darwin-arm64`, `darwin-x64` |
| Linux     | `linux-arm64`, `linux-x64`   |
| Windows   | `win32-arm64`, `win32-x64`   |

Each target produces a `.tar.gz` and a SHA-256 checksum in `dist/`. Linux builds are statically linked, so they do not need a glibc-specific or musl-specific package. Archives include license texts and upstream notices.

After building all six, run `npm run pack:npm`. It verifies the archive checksums and writes a CLI tarball plus six platform tarballs to `dist/npm/`. npm installs the binary for its current platform as an optional dependency. To release on npm, publish the six `@typewake/<target>` packages before `typewake`.

## Record the README demo

Install [VHS](https://github.com/charmbracelet/vhs), build Typewake, then run `vhs docs/route.tape` from the root of this repository. It writes `docs/route.gif`.
