# Kobalt highlights for BookOrbit

A small Kobo mod that sends the highlights and notes you make in [Kobalt](https://github.com/nicoverbruggen/kobalt) to your [BookOrbit](https://github.com/bookorbit/bookorbit) server over Wi-Fi.

Kobalt keeps its highlights to itself, so Kobo sync never sends them to BookOrbit. This mod fills that gap. It is an independent project, not affiliated with Kobalt, BookOrbit or Rakuten Kobo.

> [!IMPORTANT]
> **Not ready for Kobo OS 6.** This works on Kobo software 4.x only. OS 6 installs and starts mods differently, and BookOrbit does not fully support OS 6 yet. OS 6 support here will wait until it does.

## What it does

- Sends new highlights when the Kobo's Wi-Fi turns on, with their note, color, chapter and date.
- Places each highlight at the exact passage when it can be found in the Kobo's copy of the book, even if the same words appear more than once.
- Skips highlights BookOrbit already has.

It works in one direction and only adds highlights. Later edits and deletions in Kobalt are not carried over, and nothing is sent from BookOrbit to Kobalt. Bookmarks are not sent. Dotted underlines become plain underlines.

## Requirements

- A Kobo on software 4.x with Kobalt installed (newer than 1.0 beta 10, which kept its data in another folder)
- BookOrbit 3.14.0 or later, reachable over `https` (older versions are untested)
- Optional: [NickelMenu](https://pgaskin.net/NickelMenu), for a button that sends right away

It has been used on one Kobo so far. Reports from other models are welcome.

## Install

1. In BookOrbit, open **Settings > Account > API keys** and create a key with **Read and write** access. It needs no extra permissions and no administrator access.
2. Download `KoboRoot.tgz` and `kobalt-highlights.ini` from the [latest release](../../releases/latest).
3. Open `kobalt-highlights.ini` in a text editor. Fill in your BookOrbit address and the key.
4. Connect the Kobo to your computer. Copy `kobalt-highlights.ini` to the Kobo's main folder, and `KoboRoot.tgz` into its hidden `.kobo` folder. Don't unpack it.
5. Eject the Kobo. It installs the mod and restarts.

To update, repeat steps 2, 4 and 5 with only the new `KoboRoot.tgz`. Your settings stay.

## Use

Highlights go out when Wi-Fi turns on. Whether waking from sleep triggers that depends on how your model handles Wi-Fi. If it doesn't, turn Wi-Fi off and on.

With NickelMenu you also get two menu items: **Send highlights** and **Highlights - last result**. Without it, the last result is in `.adds/kobalt-highlights/last-result.log`.

### If something doesn't arrive

| Last result says | What to do |
| --- | --- |
| No single match in BookOrbit | Two books fit, or none does. Add a line such as `book The Title On The Kobo = 123` to `.adds/kobalt-highlights/kobalt-highlights.ini`. The number is at the end of the book's address in BookOrbit. |
| BookOrbit refused the key | The key has expired or was revoked. Put a new `kobalt-highlights.ini` in the main folder. |
| BookOrbit refused: the key needs read and write access | Create a new key with **Read and write** access. |
| Added without a place in the book | The words were not found in BookOrbit's copy, or were found more than once and the Kobo's copy could not settle which one. The highlight is still saved. |

To send everything again, delete `.adds/kobalt-highlights/sent.json`. BookOrbit skips what it already has.

## Privacy and safety

- It talks only to the BookOrbit address you set, and only over `https`.
- The API key is stored as plain text on the Kobo. If you lose the Kobo, revoke the key in BookOrbit.
- It never writes to Kobalt's data. It copies the database and reads the copy.

## Uninstall

Put an empty file named `uninstall` (no extension) in `.adds/kobalt-highlights`, eject, and turn Wi-Fi on. Then revoke the key in BookOrbit.

## How it works

A udev rule runs a script when the Wi-Fi interface appears, the same method as [KoboCloud](https://github.com/fsantini/KoboCloud). The script starts a Go program, which:

1. reads Kobalt's saved highlights from a copy of `kobalt.sqlite`;
2. looks up each passage in the Kobo's own copy of the book and turns its position into an EPUB CFI for the original book;
3. sends them through the same import that BookOrbit's **Import highlights** window uses. BookOrbit checks each position against the words before it trusts it.

A Kobalt update that changes how highlights are stored can break this until the mod is updated.

## Build

With Go and GNU tar:

```sh
go test .
./build.sh
```

The package is written to `dist/KoboRoot.tgz`.

## License

[MIT](LICENSE). The program includes other open source software, listed in [THIRD-PARTY-LICENSES.md](THIRD-PARTY-LICENSES.md).
