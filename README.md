# cineio

A single-binary Go port of [Cinemana Stremio](https://github.com/nem64/Cinemana-Stremio)
by [nem64](https://github.com/nem64). It resolves IMDb movie and episode IDs,
returns direct Cinemana video URLs, and serves Arabic and English subtitles as
UTF-8 WebVTT. Video traffic goes directly to Cinemana.

## Run

Run `./cineio` on Linux or macOS, or `cineio.exe` on Windows. The executable
uses the system's trusted HTTPS certificates. No Go installation is needed to
run it.

In Stremio Desktop, open **Addons → Install from URL** and enter:

```text
http://127.0.0.1:5069/manifest.json
```

The server listens on **all interfaces** by default, like the original. For a
different device, replace `127.0.0.1` with the server's LAN address. Restrict
access to trusted clients. The server needs network access to IMDb and
Cinemana; anime lookups can also use ARM and AniList. The player needs access
to Cinemana's video hosts.

| Environment variable | Default | Purpose |
| --- | --- | --- |
| `PORT` | `5069` | HTTP listening port. |
| `PUBLIC_URL` | unset | Complete public base URL for subtitle links, including any path prefix. Overrides the request host, forwarded headers and config prefix. |

Example behind a reverse proxy:

```sh
PORT=8080 PUBLIC_URL=https://example.org/cinemana ./cineio
```

Without `PUBLIC_URL`, the server uses the request URL and honors
`X-Forwarded-Proto`, `X-Forwarded-Host` and `X-Forwarded-Prefix`.

## Build

Use Go 1.22 or newer. The server uses only the Go standard library.

```sh
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o cineio .
go test ./...
```

To build for another platform, set `GOOS` and `GOARCH`. For example, from a
Unix shell:

```sh
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o cineio.exe .
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o cineio-macos .
```

With Nix, use `nix run` or `nix develop`. With Docker:

```sh
docker build -t cineio .
docker run --rm -p 127.0.0.1:5069:5069 cineio
```

## HTTP API

All routes accept an optional single config segment before the path, such as
`/abc/manifest.json`.

| Example | Result |
| --- | --- |
| `/manifest.json` | Cinemana Stremio manifest |
| `/stream/movie/tt0010323.json` | Direct streams with any available subtitle tracks |
| `/stream/series/tt0903747:1:2.json` | Season 1, episode 2; omitted season and episode default to 1 |
| `/subtitles/series/tt0903747:1:2.json` | Subtitle tracks; `videoID` can override the path ID |
| `/subtitle-files/123/ar.vtt` | Subtitle by Cinemana video ID and language (`ar` or `en`); `/subtitles/123/ar.vtt` also works |

Successful ID lookups are cached in memory for up to six hours. Subtitle files
are converted on demand without saving or caching them. Unavailable results
return empty arrays or an empty WebVTT document.

## Resource use

The in-memory caches hold at most 512 resolved videos, 1,024 anime ID mappings
and 256 sets of alternative titles. Each upstream metadata response is limited
to 4 MiB. A request can spend up to 110 seconds on upstream work.

Subtitle conversion reads one line at a time, with a 1 MiB scanner limit per
line. If a line exceeds the limit or the source disconnects mid-transfer, the
response can end early. There is no limit on the number of subtitle lines.

For a memory-constrained host, you can set the Go runtime's soft memory limit,
for example `GOMEMLIMIT=16MiB ./cineio`. Lower values can increase CPU use for
garbage collection. This setting does not cap total process memory.

## Credits

Original add-on and inspiration: [Cinemana-Stremio](https://github.com/nem64/Cinemana-Stremio)
by [nem64](https://github.com/nem64).
