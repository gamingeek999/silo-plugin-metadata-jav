# JAV metadata for Silo

Finds the product code in a file name (`MIDA-533.mp4`, `MOODYZ #MIDA-533 - MIDA-533 [1080p].mp4`)
and fills in title, plot, cast with photos, director, studio, genres, release date, poster and backdrop.
No account, API key or extra server is needed.

## Two plugins

Silo accepts a title without a TMDB, TVDB or IMDb ID only when two providers agree on it, so this
builds as two plugins. Install both.

| File | Plugin | Answers when the code is on |
| --- | --- | --- |
| `silo-plugin-metadata-jav-linux-<arch>` | JAV Metadata | AVBase or Jav321 |
| `silo-plugin-metadata-jav-javbus-linux-<arch>` | JAV Metadata - JavBus | JavBus (also reads AVBase, for the same release year) |

## Install

1. In Silo's admin plugin page, add this repository:
   `https://raw.githubusercontent.com/gamingeek999/silo-plugin-metadata-jav/main/index.json`
2. Install **JAV Metadata** and **JAV Metadata - JavBus** from the catalog. Silo then updates them from here.
   Copies installed by uploading a file have to be uninstalled first; Silo does not update those.
3. In the JAV library's movie provider chain, turn both on and turn **every other remote provider off**.
   If TMDB or TVDB returns anything at all for a file, Silo ignores these results.
4. Refresh the library's unmatched items.

Both are off by default in other libraries.

## Not matched automatically

- A code that two films share (`ABF-068`), or that only one plugin finds (`476MLA-276`): use Identify.
- FC2 articles that were withdrawn from the shop, and files with no code.

Titles and plots are in Japanese; genres are in English and cast names are romanized where known.

## Develop

`go test ./...` runs offline. `JAV_LIVE_NAMES=names.txt go test -run TestLive -v .` asks the real sites.
`sh build.sh` builds `dist/` and writes `index.json`, the catalog Silo reads.

To release, raise `version` in both manifests, commit, and run `sh release.sh`.
