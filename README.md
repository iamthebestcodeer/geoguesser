<img src="assets/icon.svg" width="64" height="64" alt="">

# Geoguesser

Work out where a sound was heard from the aircraft in it. A propeller's hum
falls in pitch as it passes, and exactly how depends on where you stand. With
the flights of the last six hours, that is enough to find the spot. The idea is
from [colsto's video](https://www.youtube.com/watch?v=UytYrhYLOKI).

It covers New Jersey, New York City, the lower Hudson Valley and Long Island.

## Run

Needs Go 1.27.3 or later. The window is native, made with
[MyGo](https://github.com/egoist/mygo).

```sh
go run .            # the app; it collects flights while open
go run . collect    # collect without a window, to fill the six hours
go run . bench      # measure the solver on simulated recordings
go test ./...
```

The app and `collect` can run together: one polls the feed and the other reads
its files. Flights, terrain and map tiles are kept in
`~/.local/share/geoguesser` (or `$GEOGUESSER_DATA`).

- **New round** hides a spot and simulates what it heard of real flights from
  the last six hours. The solver races you.
- **Record here** listens through the microphone for up to 20 minutes, then
  looks for you. Choose the microphone beside it. Wait for two propeller aircraft
  if you can. A recording ends if the computer goes to sleep. Only
  recordings made in the app are accepted: with live flights, taking any file
  would let people be located from their calls and videos.

  Once you mark where you were, it lists what passed you and whether the
  recording picked it up.

The latest recording is kept in `last-recording` in the data folder, on this
computer only, until the next one replaces it. Where it was made is not kept.
Delete the folder to be rid of it. Within six hours,
`go run . last -lat LAT -lon LON` checks it against where you were.

## How it works

- `internal/flights` polls adsb.fi every 3 seconds and keeps 6 hours.
- `internal/weather` gets the temperature, wind and humidity aloft from Open-Meteo, for
  points spread over the region and never for where you are. Without it the
  usual air of the season is assumed, and answers are less exact.
- `internal/sound` models the Doppler curve a spot hears, simulates recordings,
  and measures spectrograms.
- `internal/solver` tries about 600,000 spots on a 200 m grid around every
  propeller aircraft and a 300 m grid around every low jet, then refines the best
  against all flights at once. Propellers are found by a low hum with harmonics,
  jets by a lone note between 220 and 640 Hz, which only some of them make.
- `internal/game` makes rounds.

## Limits

- Real recordings are harder than simulated ones; see below. It has not been
  tried with this app's own microphone recording outdoors.
- How many jets make a note that can be followed is not known: one has been found
  in a real recording.
- An answer no better than chance is not shown.
- It needs to know when a recording was made. A second off cost up to 180 m
  below.
- One straight flight sounds the same from both sides of its path, so the answer
  may be kilometres off on the other side. The app says so when another spot fits
  nearly as well.
- A 20 minute recording takes about 4 minutes to search on 4 cores.

## On simulated recordings

`go run . bench` gives the solver worse flight data than the recordings are made
from, a clock that is off by some tenths of a second, and a forecast that is off
by about 1 °C and 2 m/s. Of 48 rounds, one of which
showed faults that were then fixed, 46 were
placed within 100 m. The other two were 82 and 129 km off, each with a runner-up
that fit nearly as well, which the app says. A quarter of the jets whine in these
rounds, which is a guess.

## On a real recording

`go run . real` checks the solver against
[an hour from a harbor camera](https://youtu.be/4CxVxuMVkMc) whose place
colsto's video gives away, with that day's flights from
[adsb.lol](https://github.com/adsblol/globe_history_2026) (ODbL). The solver was
not told the place. It was told the time, which the video gives only roughly:
that was worked out from the known place, where three aircraft agree on it to
half a second.

| Part | Best answer | Runner-up |
|---|---|---|
| Both propeller flyovers, 18 minutes | 84 m off, score 81 | 5.4 km off, score 55 |
| Third alone (King Air) | 80 m off, score 25 | 126 km off, score 24 |
| Second alone (PC-12) | 5.4 km off, score 51.2: the mirrored side | 50 m off, score 50.9 |
| First alone (a CRJ-900 jet, 90 seconds) | 285 m off, score 15 | 64 km off, score 10 |

The jet was turning as it passed, so it has no mirrored side. It cannot be heard
by ear.

With the clock a second off either way, measured before humidity was added, both
flyovers together come out 61 and 162 m off, and the third alone 158 and 162 m.
The jet alone comes out 210 and 439 m off.
Humidity itself made no clear difference here.

It is one recording, and the solver was improved while working with it, so this
is encouraging rather than a measure of accuracy.

The recording and flights are not in the repository. The command wants them in
`-data DIR` as `colsto/clip.wav` and `colsto/flights.jsonl` (see `real.go`), and
`-start 1788898649.75`.

## Data

Flights from [adsb.fi](https://adsb.fi), for personal, non-commercial use. Map
© [OpenStreetMap](https://www.openstreetmap.org/copyright) contributors.
Weather from [Open-Meteo](https://open-meteo.com) (CC BY 4.0). Elevation from [Terrain Tiles](https://registry.opendata.aws/terrain-tiles/).
Aircraft types from [Mictronics](https://github.com/Mictronics/readsb-protobuf).
