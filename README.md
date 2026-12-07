# btcc

[![CI](https://github.com/mattn/btcc/actions/workflows/ci.yml/badge.svg)](https://github.com/mattn/btcc/actions/workflows/ci.yml)

Bitcoin price chart in your terminal, rendered with Sixel graphics.

![screenshot](screenshot.png)

## Features

- Draws a BTC price chart directly in a Sixel-capable terminal
- Any quote currency available on Binance (`USD`, `JPY`, `EUR`, ...)
- Any period, from minutes to the whole history (`-d all`, since August 2010)
- Logarithmic scale (`-log`) and zero-based scale (`-z`)
- Single static binary for Linux, macOS, Windows and FreeBSD

## Usage

```
$ btcc                      # BTC/USD, last 7 days
$ btcc -c jpy               # BTC/JPY
$ btcc -d 6h                # last 6 hours
$ btcc -c jpy -d 3mo -z     # last 3 months, y-axis starts at 0
$ btcc -d all -log          # whole history, log scale
```

### Options

| Flag   | Default | Description                                                         |
|--------|---------|---------------------------------------------------------------------|
| `-c`   | `USD`   | Quote currency (`USD`, `JPY`, `EUR`, ...)                           |
| `-d`   | `7d`    | Period: `30m`, `6h`, `1d`, `2w`, `3mo`, `1y`, `all`                 |
| `-z`   | `false` | Start the y-axis at 0                                               |
| `-log` | `false` | Use a logarithmic y-axis (cannot be combined with `-z`)             |
| `-v`   | `false` | Show version                                                        |

Period units: `m` (minutes), `h` (hours), `d` (days), `w` (weeks), `mo` (months = 30 days), `y` (years = 365 days). Fractions such as `1.5d` are accepted.

## Data sources

- [Binance](https://www.binance.com/) klines API for recent data. The candle interval is picked automatically so that the period fits in 1000 candles (1m for a few hours, 15m for a week, 1d for a few years, ...). `USD` is served by the `BTCUSDT` pair.
- [blockchain.com](https://www.blockchain.com/explorer/charts/market-price) Charts API (daily, USD) for `-d all` and for periods older than what Binance has for the pair (for example BTC/JPY before March 2024).
- [Frankfurter](https://frankfurter.dev/) (European Central Bank reference rates) to convert the daily USD history into other currencies.

No API key is required.

## Requirements

A terminal that supports [Sixel](https://en.wikipedia.org/wiki/Sixel) graphics, e.g. WezTerm, Windows Terminal (1.22+), foot, mlterm, xterm (`-ti vt340`), iTerm2, Konsole, mintty.

## Installation

Download a binary from [Releases](https://github.com/mattn/btcc/releases), or

```
$ go install github.com/mattn/btcc@latest
```

## License

MIT

## Author

Yasuhiro Matsumoto (a.k.a. mattn)
